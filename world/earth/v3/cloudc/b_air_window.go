package cloudc

import (
	"crypto/sha256"
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

const (
	// Numerical guards from B's native day check (805a1ce9, v3clock.go).
	// A narrower continuous interval is used, not the native mK rounding bins.
	bAirGuardMinMK = 173_150
	bAirGuardMaxMK = 338_150
	cWindowSource  = "B native air guard intersected with C saturation domain; model limits, not observations or external heat"
)

// CWindowRecipeSHA256 pins the interpretation of the window, separately from
// the source pin for B's actual column mass and pressure.
func CWindowRecipeSHA256() string {
	recipe := fmt.Sprintf("origin-c-post-b-air-window/v1;continuous-B-guard-mK=%d..%d;cloud=%s;fit-K=[%d,%d);Cp=%.17g;absolute-H;inward-whole-J-and-native-T;internal-phase-only",
		bAirGuardMinMK, bAirGuardMaxMK, cloud.ProfileID, cloud.MinSupportedAirK, cloud.MaxSupportedAirK, cloud.V3BDryAirCpJPerKgK)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(recipe)))
}

// NewPostBWindows binds the same B columns used by the heat and transport
// kernels. It quotes only the remaining admissible *change* to the post-B air
// reservoir; C can realize it only by moving existing water and its enthalpy.
func NewPostBWindows(layout model.Grid, columns []BColumn) (func(string, string, v3.State) ([]WindowWitness, error), error) {
	if len(columns) == 0 || len(columns) != len(layout.Cells) {
		return nil, fmt.Errorf("C heat: missing bound B columns")
	}
	recipe := CWindowRecipeSHA256()
	bounds := make([]WindowWitness, len(columns))
	areas := make([]int64, len(columns))
	for i, column := range columns {
		g, err := cloud.V3BGeometry(layout.Cells[i].AreaM2, column.FixedPressurePa, column.DryMassKg)
		if err != nil || g != column.Geometry {
			return nil, fmt.Errorf("C heat cell %d: changed B pressure, dry mass or capacity: %v", i, err)
		}
		low, high, err := cHeatEndpoints(g)
		if err != nil {
			return nil, fmt.Errorf("C heat cell %d: %w", i, err)
		}
		bounds[i] = WindowWitness{Cell: i, Available: true, LowerAirH: low, UpperAirH: high,
			BoundSource: cWindowSource, WindowRecipeSHA256: recipe}
		areas[i] = g.AreaM2
	}
	return func(cut, coreSHA string, postB v3.State) ([]WindowWitness, error) {
		if cut == "" || coreSHA == "" || postB.Day <= 0 || len(postB.Dry) != len(bounds) {
			return nil, fmt.Errorf("C heat: missing settled B state or cut")
		}
		witnesses := make([]WindowWitness, len(bounds))
		for i, w := range bounds {
			h := postB.Dry[i].Heat.Air
			area := areas[i]
			if h.Jm2 < 0 || h.RemJ < 0 || h.RemJ >= area || h == (model.Energy{}) {
				return nil, fmt.Errorf("C heat cell %d: invalid absolute B energy", i)
			}
			w.OpeningCut, w.CoreStateSHA256, w.SettledAir = cut, coreSHA, h
			if cEnergyLess(h, w.LowerAirH) || cEnergyLess(w.UpperAirH, h) {
				w.Available = false
				w.LowerAirH, w.UpperAirH = model.Energy{}, model.Energy{}
				w.UnavailableReason = "settled B heat outside intersection; no authorized C phase exchange"
			}
			witnesses[i] = w
		}
		return witnesses, nil
	}, nil
}

func cEnergyLess(a, b model.Energy) bool {
	return a.Jm2 < b.Jm2 || (a.Jm2 == b.Jm2 && a.RemJ < b.RemJ)
}

func cHeatEndpoints(g cloud.ColumnGeometry) (model.Energy, model.Energy, error) {
	const lowerMK = max(bAirGuardMinMK, 1000*cloud.MinSupportedAirK)
	const upperMK = min(bAirGuardMaxMK, 1000*cloud.MaxSupportedAirK)
	// B's binary64 area-specific capacity is the authoritative coefficient.
	// Use its exact rational representation so endpoint rounding never adds J.
	capacity := new(big.Rat).SetFloat64(g.SensibleCapacityJm2K)
	capacity.Mul(capacity, new(big.Rat).SetInt64(g.AreaM2))
	ceilJ := func(milliK int64) *big.Int {
		h := new(big.Rat).Mul(capacity, big.NewRat(milliK, 1000))
		remainder := new(big.Int)
		whole, _ := new(big.Int).QuoRem(h.Num(), h.Denom(), remainder)
		if remainder.Sign() != 0 {
			whole.Add(whole, big.NewInt(1))
		}
		return whole
	}
	lowJ := ceilJ(lowerMK)
	// Require H strictly below the upper temperature, including exact ties.
	highJ := new(big.Int).Sub(ceilJ(upperMK), big.NewInt(1))
	if lowJ.Cmp(highJ) > 0 {
		return model.Energy{}, model.Energy{}, fmt.Errorf("no whole-joule C heat interval")
	}
	// A safe exact endpoint can still decode outside the fit in binary64.
	// Restrict to the inward representable interval using the actual decoder.
	low, err := cInwardEndpoint(g, lowJ, highJ, float64(lowerMK)/1000, true)
	if err != nil {
		return model.Energy{}, model.Energy{}, err
	}
	high, err := cInwardEndpoint(g, highJ, lowJ, float64(upperMK)/1000, false)
	if err != nil {
		return model.Energy{}, model.Energy{}, err
	}
	if cEnergyLess(high, low) {
		return model.Energy{}, model.Energy{}, fmt.Errorf("no decoded C heat interval")
	}
	return low, high, nil
}

// cInwardEndpoint moves as little as necessary from the inward exact bound toward
// the opposite endpoint. Decoded air temperature is monotone in whole J.
func cInwardEndpoint(g cloud.ColumnGeometry, endpoint, opposite *big.Int, boundK float64, lower bool) (model.Energy, error) {
	check := func(j *big.Int) (model.Energy, bool, error) {
		h, err := energyJ(j, g.AreaM2)
		if err != nil {
			return model.Energy{}, false, err
		}
		t, err := cloud.AirTemperatureK(g, h)
		return h, (lower && t >= boundK) || (!lower && t < boundK), err
	}
	h, ok, err := check(endpoint)
	if ok || err != nil {
		return h, err
	}
	h, ok, err = check(opposite)
	if err != nil {
		return model.Energy{}, err
	}
	if !ok {
		return model.Energy{}, fmt.Errorf("C heat decoder cannot reach the inward bound")
	}
	rejected, accepted := new(big.Int).Set(endpoint), new(big.Int).Set(opposite)
	distance, midpoint := new(big.Int), new(big.Int)
	for distance.Abs(distance.Sub(accepted, rejected)).BitLen() > 1 {
		midpoint.Rsh(midpoint.Add(rejected, accepted), 1)
		candidate, ok, err := check(midpoint)
		if err != nil {
			return model.Energy{}, err
		}
		if ok {
			accepted.Set(midpoint)
			h = candidate
		} else {
			rejected.Set(midpoint)
		}
	}
	return h, nil
}
