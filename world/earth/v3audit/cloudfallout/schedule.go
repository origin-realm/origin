package cloudfalloutaudit

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/water/cloud"
)

const falloutRecipe = "old-cloud-sundqvist-F1one-dryratio-aone-BEday-ice-RdTg-dyadic/v1"

type Forecast struct {
	valid    bool
	opening  cloud.FalloutOpeningV3
	schedule cloud.FalloutScheduleV3
	carry    cloud.FalloutCarryV3
}

func fraction(c cloud.DyadicFractionV3) (*big.Rat, error) {
	if c.NumeratorHex == "" && c.Shift == 0 {
		return new(big.Rat), nil
	}
	n, ok := new(big.Int).SetString(c.NumeratorHex, 16)
	if !ok || n.Sign() <= 0 || n.Bit(0) != 1 || c.Shift == 0 || c.Shift > 1074 || n.BitLen() > int(c.Shift) || n.Text(16) != c.NumeratorHex {
		return nil, fmt.Errorf("C fallout audit: noncanonical numerical phase carry")
	}
	return new(big.Rat).SetFrac(n, new(big.Int).Lsh(num(1), uint(c.Shift))), nil
}
func advance(stock int64, f float64, old cloud.DyadicFractionV3) (int64, cloud.DyadicFractionV3, error) {
	carry, err := fraction(old)
	if err != nil {
		return 0, cloud.DyadicFractionV3{}, err
	}
	if stock < 0 || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f >= 1 {
		return 0, cloud.DyadicFractionV3{}, fmt.Errorf("C fallout audit: invalid finite rate/stock")
	}
	if stock == 0 || f == 0 {
		return 0, old, nil
	}
	x := new(big.Rat).Mul(new(big.Rat).SetFloat64(f), new(big.Rat).SetInt64(stock))
	x.Add(x, carry)
	whole, rem := new(big.Int), new(big.Int)
	whole.QuoRem(x.Num(), x.Denom(), rem)
	if !whole.IsInt64() || whole.Sign() < 0 || whole.Int64() > stock {
		return 0, cloud.DyadicFractionV3{}, fmt.Errorf("C fallout audit: rate progress borrowed whole kg")
	}
	if rem.Sign() == 0 {
		return whole.Int64(), cloud.DyadicFractionV3{}, nil
	}
	r := new(big.Rat).SetFrac(rem, x.Denom())
	shift := r.Denom().BitLen() - 1
	if shift > 1074 || new(big.Int).Lsh(num(1), uint(shift)).Cmp(r.Denom()) != 0 {
		return 0, cloud.DyadicFractionV3{}, fmt.Errorf("C fallout audit: carry is not an exact binary sub-kg fraction")
	}
	return whole.Int64(), cloud.DyadicFractionV3{NumeratorHex: r.Num().Text(16), Shift: uint16(shift)}, nil
}

// CheckSchedule independently repeats the pinned rate expression and exact
// binary fractional integration, not ForecastFalloutV3/SettleFalloutV3.
// The rate closure is functional consistency, not observed cloud-base data.
func CheckSchedule(o cloud.FalloutOpeningV3, enabled bool, actual cloud.FalloutScheduleV3) (Forecast, error) {
	g := o.Geometry
	positive := func(x float64) bool { return x > 0 && !math.IsNaN(x) && !math.IsInf(x, 0) }
	h, err := exact(o.Old.Sensible, g.AreaM2)
	if err != nil {
		return Forecast{}, err
	}
	if o.OpeningCut == "" || !positive(g.SurfacePressurePa) || !positive(o.DryMassKg) || !positive(g.SensibleCapacityJm2K) || g.SensibleCapacityJm2K != 1004*(o.DryMassKg/float64(g.AreaM2)) || o.LandAreaM2 < 0 || o.LandAreaM2 > g.AreaM2 || h.Sign() <= 0 || o.Old.VaporKg < 0 || o.Old.LiquidCloudKg < 0 || o.Old.IceCloudKg < 0 {
		return Forecast{}, fmt.Errorf("C fallout audit: wrong same-B actual pre-P source/geometry")
	}
	if _, err := fraction(o.Carry.Liquid); err != nil {
		return Forecast{}, err
	}
	if _, err := fraction(o.Carry.Ice); err != nil {
		return Forecast{}, err
	}
	seen := map[string]bool{}
	for _, r := range o.Requests {
		if r.SiteID == "" || seen[r.SiteID] || r.RainKg < 0 || r.SnowKg < 0 {
			return Forecast{}, fmt.Errorf("C fallout audit: wrong fixed same-site request ledger")
		}
		seen[r.SiteID] = true
	}
	t := (float64(o.Old.Sensible.Jm2) + float64(o.Old.Sensible.RemJ)/float64(g.AreaM2)) / g.SensibleCapacityJm2K
	s := cloud.FalloutScheduleV3{OpeningCut: o.OpeningCut, Enabled: enabled, TemperatureK: t}
	next := o.Carry
	switch {
	case !enabled:
		s.Reason = "fallout law disabled; clouds and fractional carry retained"
	case t < 123 || t >= 332:
		s.Reason = "unknown supported column temperature; no fallout rate inferred"
	default:
		s.Available = true
		s.LiquidRateAvailable = true
		s.EffectiveIcePathM = 287.05 * t / 9.80665
		qcrit := 0.00025 + (0.00055-0.00025)*(float64(o.LandAreaM2)/float64(g.AreaM2))
		ratio := (float64(o.Old.LiquidCloudKg) / o.DryMassKg) / qcrit
		squared := ratio * ratio
		rate := 0.000167 * (-math.Expm1(-squared))
		if o.Old.LiquidCloudKg > 0 && rate == 0 {
			s.LiquidRateAvailable = false
			s.Reason = "positive liquid rate below numerical representation; liquid carry retained"
		}
		if s.LiquidRateAvailable {
			x := rate * 86400
			s.LiquidFraction = x / (1 + x)
			s.LiquidKg, next.Liquid, err = advance(o.Old.LiquidCloudKg, s.LiquidFraction, o.Carry.Liquid)
			if err != nil {
				return Forecast{}, err
			}
		}
		x := 0.13 / s.EffectiveIcePathM * 86400
		s.IceFraction = x / (1 + x)
		s.IceKg, next.Ice, err = advance(o.Old.IceCloudKg, s.IceFraction, o.Carry.Ice)
		if err != nil {
			return Forecast{}, err
		}
	}
	body, err := json.Marshal(struct {
		Recipe   string
		Opening  cloud.FalloutOpeningV3
		Schedule cloud.FalloutScheduleV3
		Next     cloud.FalloutCarryV3
	}{falloutRecipe, o, s, next})
	if err != nil {
		return Forecast{}, err
	}
	s.ID = fmt.Sprintf("%x", sha256.Sum256(body))
	if actual != s {
		return Forecast{}, fmt.Errorf("C fallout audit: finite old-cloud rate/carry/schedule identity differs")
	}
	o.Requests = append([]cloud.FalloutRequestV3(nil), o.Requests...)
	return Forecast{valid: true, opening: o, schedule: s, carry: next}, nil
}
