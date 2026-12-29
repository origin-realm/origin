package cloud

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	FalloutRecipeV3      = "old-cloud-sundqvist-F1one-dryratio-aone-BEday-ice-RdTg-dyadic/v1"
	falloutDaySeconds    = 86400.0
	falloutLiquidC0      = 1.67e-4 // s^-1, IFS Cy48r1 option 1, not its operational option 2
	falloutSeaQcrit      = 0.25e-3 // kg/kg
	falloutLandQcrit     = 0.55e-3
	falloutIceSpeedMPerS = 0.13
	falloutDryGasJPerKgK = 287.05
	falloutFractionBits  = 1074 // exact common binary denominator for any float64 fraction
)

// DyadicFractionV3 is a numerical sub-kg carry, not physical extra water or an
// unpaid integer debt. Positive numerator is canonical lowercase odd hex and
// 0 < numerator < 2^Shift, Shift <= 1074. Zero is empty at Shift=0. Persist it
// with each phase. Normalizing trailing zeros changes no fraction or inventory.
type DyadicFractionV3 struct {
	NumeratorHex string
	Shift        uint16
}
type FalloutCarryV3 struct{ Liquid, Ice DyadicFractionV3 }

// FalloutRequestV3 is copied from the fixed daily request ledger BEFORE any
// cloud credit. It must be the remaining request for this particular physical
// site and phase, not inferred backwards from actual payments. Dew/frost and E
// are intentionally absent: neither can be credited with already-cloud water.
type FalloutRequestV3 struct {
	SiteID         string
	RainKg, SnowKg int64
}

type FalloutOpeningV3 struct {
	OpeningCut string
	Geometry   ColumnGeometry
	DryMassKg  float64 // the same immutable B dry mass; never rederived from V
	LandAreaM2 int64
	// Old cloud pools are from the opening cut. H/V come from the falling
	// contrast's declared real seam before its remaining vapor-funded P.
	// Do not rewind a fully paid B day or bring later new condensate here.
	Old      ColumnState
	Carry    FalloutCarryV3
	Requests []FalloutRequestV3
}

// FalloutScheduleV3 is a rate-limited offer, still NOT a material transfer.
// This optional contrast is a single-column terminal assumption: unresolved
// virga/cloud base, subcloud wet layers, freezing and accretion are not claimed.
// An endpoint without real permission/phase/thermal support accepts zero.
type FalloutScheduleV3 struct {
	OpeningCut, ID                                               string
	Enabled, Available, LiquidRateAvailable                      bool
	Reason                                                       string
	TemperatureK, LiquidFraction, IceFraction, EffectiveIcePathM float64
	LiquidKg, IceKg                                              int64
}

type FalloutPlanV3 struct {
	opening   FalloutOpeningV3
	schedule  FalloutScheduleV3
	nextCarry FalloutCarryV3
	valid     bool
}

func (p FalloutPlanV3) Schedule() FalloutScheduleV3 { return p.schedule }

// ForecastFalloutV3 is a separately switchable law; it never changes held C.
// IFS Cy48r1 section 7.3.2 option 1, equations 7.46-49 supplies the liquid
// autoconversion shape/c0/qcrit; 7.3.13 supplies constant ice fall speed.
// https://www.ecmwf.int/sites/default/files/2023-06/Part-IV-Physical-Processes.pdf
// Authored reductions, NOT IFS reproduction: unresolved accretion F1=1, cloud
// fraction a=1, q=L/M_dry (rather than moist in-cloud q), true land-area linear
// qcrit mixture; freeze opening rate and integrate dq/dt=-lambda*q by one-day
// backward Euler f=lambda*dt/(1+lambda*dt). For ice only, H_eff=Rd*T/g is an
// effective isothermal dry-air path, not an observed cloud base. It does not
// replace the existing 8400m/96-layer saturation profile. No coefficient is fit
// to B output, a climate total, or a future-temperature observation.
func ForecastFalloutV3(o FalloutOpeningV3, enabled bool) (FalloutPlanV3, error) {
	bound, err := V3BGeometry(o.Geometry.AreaM2, o.Geometry.SurfacePressurePa, o.DryMassKg)
	if err != nil || bound != o.Geometry || o.OpeningCut == "" || o.LandAreaM2 < 0 || o.LandAreaM2 > o.Geometry.AreaM2 {
		return FalloutPlanV3{}, fmt.Errorf("cloud fallout: wrong B geometry/M/cut or true land area")
	}
	if err := validateInputs(o.Geometry, o.Old, ThermalWindow{}); err != nil {
		return FalloutPlanV3{}, err
	}
	if _, err := dyadicUnitsV3(o.Carry.Liquid); err != nil {
		return FalloutPlanV3{}, err
	}
	if _, err := dyadicUnitsV3(o.Carry.Ice); err != nil {
		return FalloutPlanV3{}, err
	}
	known := make(map[string]bool)
	for _, r := range o.Requests {
		if r.SiteID == "" || known[r.SiteID] || r.RainKg < 0 || r.SnowKg < 0 {
			return FalloutPlanV3{}, fmt.Errorf("cloud fallout: invalid fixed per-site request ledger")
		}
		known[r.SiteID] = true
	}
	o.Requests = append([]FalloutRequestV3(nil), o.Requests...)
	t, err := AirTemperatureK(o.Geometry, o.Old.Sensible)
	if err != nil {
		return FalloutPlanV3{}, err
	}
	p := FalloutPlanV3{opening: o, nextCarry: o.Carry, valid: true, schedule: FalloutScheduleV3{OpeningCut: o.OpeningCut, Enabled: enabled, TemperatureK: t}}
	s := &p.schedule
	switch {
	case !enabled:
		s.Reason = "fallout law disabled; clouds and fractional carry retained"
	case !supportedTemperature(t):
		s.Reason = "unknown supported column temperature; no fallout rate inferred"
	default:
		s.Available = true
		s.LiquidRateAvailable = true
		s.EffectiveIcePathM = falloutDryGasJPerKgK * t / gravityMPerS2
		if !positiveFinite(s.EffectiveIcePathM) {
			return FalloutPlanV3{}, fmt.Errorf("cloud fallout: nonphysical effective ice path")
		}
		qcrit := falloutSeaQcrit + (falloutLandQcrit-falloutSeaQcrit)*(float64(o.LandAreaM2)/float64(o.Geometry.AreaM2))
		ratio := (float64(o.Old.LiquidCloudKg) / o.DryMassKg) / qcrit
		squared := ratio * ratio
		// Expm1 retains the positive micro-rate of a one-kg cloud. A genuine
		// binary64 underflow is reported as unresolved, never clamped upward.
		liquidRate := falloutLiquidC0 * (-math.Expm1(-squared))
		if o.Old.LiquidCloudKg > 0 && liquidRate == 0 {
			s.LiquidRateAvailable = false
			s.Reason = "positive liquid rate below numerical representation; liquid carry retained"
		}
		if s.LiquidRateAvailable {
			x := liquidRate * falloutDaySeconds
			s.LiquidFraction = x / (1 + x)
			s.LiquidKg, p.nextCarry.Liquid, err = advanceFalloutV3(o.Old.LiquidCloudKg, s.LiquidFraction, o.Carry.Liquid)
			if err != nil {
				return FalloutPlanV3{}, err
			}
		}
		x := falloutIceSpeedMPerS / s.EffectiveIcePathM * falloutDaySeconds
		s.IceFraction = x / (1 + x)
		s.IceKg, p.nextCarry.Ice, err = advanceFalloutV3(o.Old.IceCloudKg, s.IceFraction, o.Carry.Ice)
		if err != nil {
			return FalloutPlanV3{}, err
		}
	}
	identity, err := json.Marshal(struct {
		Recipe   string
		Opening  FalloutOpeningV3
		Schedule FalloutScheduleV3
		Next     FalloutCarryV3
	}{FalloutRecipeV3, o, *s, p.nextCarry})
	if err != nil {
		return FalloutPlanV3{}, err
	}
	s.ID = fmt.Sprintf("%x", sha256.Sum256(identity))
	return p, nil
}

// Each endpoint is one final actual receipt, at the same site's two phases.
// Extra material needs its own explicit receiving proof, distinct from the
// requested-phase receipt. Empty bowls/routes, insufficient heat, unknown
// subsurface phase, previews and mere offers provide no accepted kg.
type FalloutEndpointV3 struct {
	SiteID, ReceiptID                       string
	LiquidKg, IceKg                         int64
	ExtraLiquidReceiptID, ExtraIceReceiptID string
}
type ScheduledFalloutReceiptV3 struct {
	OpeningCut, ScheduleID string
	Endpoints              []FalloutEndpointV3
}
type FalloutSitePaymentV3 struct {
	SiteID                                                string
	RainCreditKg, SnowCreditKg, ExtraLiquidKg, ExtraIceKg int64
	VaporRainRemainingKg, VaporSnowRemainingKg            int64
}
type FalloutSettlementV3 struct {
	State                                                 ColumnState
	Carry                                                 FalloutCarryV3
	AcceptedLiquidKg, AcceptedIceKg                       int64
	UnacceptedScheduledLiquidKg, UnacceptedScheduledIceKg int64
	PhaseOutJ                                             model.WideJ // liquid=0, solid=-Lf*accepted; no new condensation heat
	Sites                                                 []FalloutSitePaymentV3
}

// SettleFalloutV3 first retires actual old-cloud kg, then the caller may run its
// ordinary vapor-funded remaining P and post-settlement Adjust on what remains.
// Held C's order is unchanged. The separate falling contrast chooses old-cloud
// fall first: no old kg can both evaporate and fall, and today's new condensate
// cannot make an immediate loop. Opposite split ordering is a model uncertainty.
// Rejected whole-kg opportunities remain cloud, NOT an integer next-day debt;
// only the numerical sub-kg carry advances. Material is never manufactured.
func SettleFalloutV3(p FalloutPlanV3, ack ScheduledFalloutReceiptV3) (FalloutSettlementV3, error) {
	if !p.valid || ack.OpeningCut != p.schedule.OpeningCut || ack.ScheduleID != p.schedule.ID {
		return FalloutSettlementV3{}, fmt.Errorf("cloud fallout: stale cut/schedule")
	}
	requests := make(map[string]FalloutRequestV3)
	for _, r := range p.opening.Requests {
		requests[r.SiteID] = r
	}
	accepted := make(map[string]FalloutEndpointV3)
	proofs := make(map[string]string)
	claim := func(proof, site string) error {
		if proof == "" {
			return fmt.Errorf("cloud fallout: accepted material lacks final receipt")
		}
		if _, ok := proofs[proof]; ok {
			return fmt.Errorf("cloud fallout: receipt reused for another site or extra phase")
		}
		proofs[proof] = site
		return nil
	}
	r := FalloutSettlementV3{State: p.opening.Old, Carry: p.nextCarry}
	for _, e := range ack.Endpoints {
		_, known := requests[e.SiteID]
		_, duplicate := accepted[e.SiteID]
		if !known || duplicate || e.LiquidKg < 0 || e.IceKg < 0 || e.LiquidKg > p.schedule.LiquidKg-r.AcceptedLiquidKg || e.IceKg > p.schedule.IceKg-r.AcceptedIceKg {
			return FalloutSettlementV3{}, fmt.Errorf("cloud fallout: wrong site/phase or unbacked actual acceptance")
		}
		if e.LiquidKg > 0 || e.IceKg > 0 {
			if err := claim(e.ReceiptID, e.SiteID); err != nil {
				return FalloutSettlementV3{}, err
			}
		}
		r.AcceptedLiquidKg += e.LiquidKg
		r.AcceptedIceKg += e.IceKg
		accepted[e.SiteID] = e
	}
	for _, request := range p.opening.Requests {
		e := accepted[request.SiteID]
		// Credit the actual same-site SAME-phase quantity first, never the
		// forecast and never a discretionary subset chosen by the payer.
		rain := min(e.LiquidKg, request.RainKg)
		snow := min(e.IceKg, request.SnowKg)
		extraL, extraI := e.LiquidKg-rain, e.IceKg-snow
		for _, extra := range []struct {
			kg    int64
			proof string
		}{{extraL, e.ExtraLiquidReceiptID}, {extraI, e.ExtraIceReceiptID}} {
			if extra.kg > 0 {
				if extra.proof == e.ReceiptID {
					return FalloutSettlementV3{}, fmt.Errorf("cloud fallout: extra material reused requested receipt")
				}
				if err := claim(extra.proof, request.SiteID); err != nil {
					return FalloutSettlementV3{}, err
				}
			}
		}
		r.Sites = append(r.Sites, FalloutSitePaymentV3{SiteID: request.SiteID, RainCreditKg: rain, SnowCreditKg: snow, ExtraLiquidKg: extraL, ExtraIceKg: extraI, VaporRainRemainingKg: request.RainKg - rain, VaporSnowRemainingKg: request.SnowKg - snow})
	}
	r.State.LiquidCloudKg -= r.AcceptedLiquidKg
	r.State.IceCloudKg -= r.AcceptedIceKg
	r.UnacceptedScheduledLiquidKg = p.schedule.LiquidKg - r.AcceptedLiquidKg
	r.UnacceptedScheduledIceKg = p.schedule.IceKg - r.AcceptedIceKg
	phase := new(big.Int).Mul(big.NewInt(-model.FusionJPerKg), big.NewInt(r.AcceptedIceKg))
	var err error
	r.PhaseOutJ, err = model.WideJFromBig(phase)
	if err != nil {
		return FalloutSettlementV3{}, err
	}
	return r, nil
}

// FinalizeFalloutCarryV3 closes the day AFTER real residual-vapor P settlement
// and held post-Adjust. A fractional plan is not water: when the OLD phase has
// actually evaporated/sublimated/fallen to zero it cannot ride into new cloud.
// Positive new condensate does not inherit an exhausted old phase's fraction.
// Keep off/unknown fractions only while some of that old phase still exists.
// Persist only this returned carry, together with post.State and the same cut.
func FinalizeFalloutCarryV3(settled FalloutSettlementV3, post DiagnosticResult) (FalloutCarryV3, error) {
	phase := post.Phase
	if post.FallLiquidKg != 0 || post.FallIceKg != 0 || phase.CondensedLiquidKg < 0 || phase.DepositedIceKg < 0 || phase.ReEvaporatedLiquidKg < 0 || phase.SublimatedIceKg < 0 ||
		phase.ReEvaporatedLiquidKg > settled.State.LiquidCloudKg || phase.SublimatedIceKg > settled.State.IceCloudKg {
		return FalloutCarryV3{}, fmt.Errorf("cloud fallout: post-adjustment reused fallen/new cloud or a second outlet")
	}
	for _, p := range []struct{ old, made, evap, after int64 }{{settled.State.LiquidCloudKg, phase.CondensedLiquidKg, phase.ReEvaporatedLiquidKg, post.State.LiquidCloudKg}, {settled.State.IceCloudKg, phase.DepositedIceKg, phase.SublimatedIceKg, post.State.IceCloudKg}} {
		expect := new(big.Int).Add(big.NewInt(p.old), big.NewInt(p.made))
		expect.Sub(expect, big.NewInt(p.evap))
		if p.old < 0 || p.after < 0 || expect.Cmp(big.NewInt(p.after)) != 0 {
			return FalloutCarryV3{}, fmt.Errorf("cloud fallout: post-adjustment cloud ledger differs from retained old stock")
		}
	}
	carry := settled.Carry
	if settled.State.LiquidCloudKg-phase.ReEvaporatedLiquidKg == 0 {
		carry.Liquid = DyadicFractionV3{}
	}
	if settled.State.IceCloudKg-phase.SublimatedIceKg == 0 {
		carry.Ice = DyadicFractionV3{}
	}
	return carry, nil
}

func dyadicUnitsV3(c DyadicFractionV3) (*big.Int, error) {
	if c.NumeratorHex == "" && c.Shift == 0 {
		return new(big.Int), nil
	}
	n, ok := new(big.Int).SetString(c.NumeratorHex, 16)
	if !ok || n.Sign() <= 0 || c.Shift == 0 || c.Shift > falloutFractionBits || n.Bit(0) != 1 || n.BitLen() > int(c.Shift) || n.Text(16) != c.NumeratorHex || strings.HasPrefix(c.NumeratorHex, "0") {
		return nil, fmt.Errorf("cloud fallout: noncanonical sub-kg dyadic carry")
	}
	return n.Lsh(n, falloutFractionBits-uint(c.Shift)), nil
}

func advanceFalloutV3(stock int64, fraction float64, carry DyadicFractionV3) (int64, DyadicFractionV3, error) {
	old, err := dyadicUnitsV3(carry)
	if err != nil {
		return 0, DyadicFractionV3{}, err
	}
	if stock < 0 || !finite(fraction) || fraction < 0 || fraction >= 1 {
		return 0, DyadicFractionV3{}, fmt.Errorf("cloud fallout: invalid old stock or finite-day fraction")
	}
	if fraction == 0 || stock == 0 {
		return 0, carry, nil
	}
	probability := new(big.Rat).SetFloat64(fraction)
	shift := falloutFractionBits - (probability.Denom().BitLen() - 1)
	if shift < 0 {
		return 0, DyadicFractionV3{}, fmt.Errorf("cloud fallout: fraction exceeds dyadic precision")
	}
	units := new(big.Int).Lsh(new(big.Int).Set(probability.Num()), uint(shift))
	units.Mul(units, big.NewInt(stock)).Add(units, old)
	denom := new(big.Int).Lsh(big.NewInt(1), falloutFractionBits)
	whole, rem := new(big.Int), new(big.Int)
	whole.QuoRem(units, denom, rem)
	if !whole.IsInt64() || whole.Sign() < 0 || whole.Int64() > stock {
		return 0, DyadicFractionV3{}, fmt.Errorf("cloud fallout: fractional integration borrowed unbacked kg")
	}
	if rem.Sign() == 0 {
		return whole.Int64(), DyadicFractionV3{}, nil
	}
	zeros := rem.TrailingZeroBits()
	rem.Rsh(rem, zeros)
	return whole.Int64(), DyadicFractionV3{NumeratorHex: rem.Text(16), Shift: uint16(falloutFractionBits - zeros)}, nil
}
