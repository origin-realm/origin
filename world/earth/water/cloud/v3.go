package cloud

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

// V3BDryAirCpJPerKgK is the fixed dry-air specific heat used by heat.V3BThermal.
// A different heat recipe must not silently reuse this candidate's identity.
const V3BDryAirCpJPerKgK = 1004.0

// V3BGeometry binds an already-authorized B column. It does not load climate,
// derive a second dry mass, replace PRW, or infer pressure from moving vapor.
// Callers supply the same fixed Jan total-ps and actual dry M used by heat and
// transport. Their original rational source/rounding words remain caller-owned.
// Air H is absolute Kelvin sensible heat: H = 1004 * M_dry * T, NOT H at 0 C.
// Cloud phase enthalpy is separately Lv*V - Lf*I; it is not inside this H.
func V3BGeometry(areaM2 int64, fixedPressurePa, actualDryMassKg float64) (ColumnGeometry, error) {
	if areaM2 <= 0 || !positiveFinite(fixedPressurePa) || !positiveFinite(actualDryMassKg) {
		return ColumnGeometry{}, fmt.Errorf("cloud V3: invalid bound B atmosphere")
	}
	total := fixedPressurePa / gravityMPerS2 * float64(areaM2)
	limit := math.Nextafter(math.Nextafter(total, math.Inf(1)), math.Inf(1))
	if !positiveFinite(total) || actualDryMassKg > limit {
		return ColumnGeometry{}, fmt.Errorf("cloud V3: dry mass exceeds fixed total-pressure reference")
	}
	capacity := V3BDryAirCpJPerKgK * (actualDryMassKg / float64(areaM2))
	if !positiveFinite(capacity) {
		return ColumnGeometry{}, fmt.Errorf("cloud V3: invalid actual dry sensible capacity")
	}
	return ColumnGeometry{AreaM2: areaM2, SurfacePressurePa: fixedPressurePa, SensibleCapacityJm2K: capacity}, nil
}

// CapacityMarginV3 is conditional on ProfileID, not a measured column RH.
// Jan PRW is whole-column opening vapor, not a repeat forcing or huss proxy.
// Real ps and M change the geometry/H-to-T inputs; the 96-layer assumptions,
// q_sat dp/g integral, mixed-phase curve and all coefficients remain unchanged.
// In particular M is NOT multiplied into the pressure integral a second time.
type CapacityMarginV3 struct {
	TemperatureK                           float64
	CapacityKg, SupersaturationKg, SpaceKg int64
	Available                              bool
}

func DiagnoseV3(g ColumnGeometry, air model.Energy, actualVaporKg int64) (CapacityMarginV3, error) {
	if actualVaporKg < 0 {
		return CapacityMarginV3{}, fmt.Errorf("cloud V3: negative actual vapor")
	}
	t, err := AirTemperatureK(g, air)
	if err != nil {
		return CapacityMarginV3{}, err
	}
	m := CapacityMarginV3{TemperatureK: t}
	if !supportedTemperature(t) {
		return m, nil // unknown saturation capacity, not zero or a clipped T
	}
	m.CapacityKg, err = CapacityKg(g, air)
	if err != nil {
		return CapacityMarginV3{}, err
	}
	m.Available = true
	m.SupersaturationKg = max(0, actualVaporKg-m.CapacityKg)
	m.SpaceKg = max(0, m.CapacityKg-actualVaporKg)
	return m, nil
}

// FalloutOfferV3 quotes actual post-adjustment cloud stock, independently of
// the climate P/E request. ALL offered quantities are inventory ceilings, NOT
// physical daily fallout rates or a material transfer. An explicitly declared
// C contrast must separately limit scheduling and obtain real final acceptance;
// do not turn the whole-cloud quote into rain merely because it has a route.
// If native has no explicit rain/ice scheduling and acceptance window, retain
// the nonzero cloud stock: no automatic end-of-day or terminal clear-out.
// Liquid carries zero relative sensible/phase J;
// ice carries -FusionJPerKg per kg and zero additional cold content. No cloud
// sensible heat is reconstructed from near-surface T. A receiver must retain
// exactly those reference enthalpies, or explicitly pay a separate heat pair.
type FalloutOfferV3 struct {
	OpeningCut, ID  string
	LiquidKg, IceKg int64
}

// FalloutReceiptV3 is the aggregate of final, actually accepted receipts for
// exactly one offer/cut. A preview, reserved route, or requested rain is not an
// acceptance. In particular an inventory offer is not itself a daily flow law.
// The enclosing atomic world day owns receipt uniqueness and the
// receiver counterpart. Pure replay here is idempotent, not a second posting.
type FalloutReceiptV3 struct {
	OpeningCut, OfferID string
	LiquidKg, IceKg     int64
}

// PreparedV3 is immutable outside this package. It deliberately has no forcing
// or initial-climate loader: it cannot consume a future stock or reset B's D0.
type PreparedV3 struct {
	adjusted  DiagnosticResult
	remaining ThermalWindow
	offer     FalloutOfferV3
	valid     bool
}

func (p PreparedV3) Adjustment() DiagnosticResult   { return p.adjusted }
func (p PreparedV3) RemainingWindow() ThermalWindow { return p.remaining }
func (p PreparedV3) Offer() FalloutOfferV3          { return p.offer }

// PrepareV3 runs only after actual opening E, horizontal transfer and existing
// P/snow/dew/frost settlement. Supply its actual post-settlement V/H and only
// remaining real heat headroom, never the P/E window again. It neither pays an
// unmet climate request nor changes its carry. Positive E and cloud evaporation
// cannot share a new copy of the same heat window. No receiver is preaccepted.
func PrepareV3(openingCut string, g ColumnGeometry, actual ColumnState, remaining ThermalWindow) (PreparedV3, error) {
	if openingCut == "" {
		return PreparedV3{}, fmt.Errorf("cloud V3: missing atomic opening cut")
	}
	adjusted, err := Adjust(g, actual, remaining, FalloutAcceptance{})
	if err != nil {
		return PreparedV3{}, err
	}
	left := remaining
	for _, payment := range []struct {
		budget, opposite *model.Energy
		kg, unit         int64
	}{
		{&left.Warming, &left.Cooling, adjusted.Phase.CondensedLiquidKg, model.VaporizationJPerKg},
		{&left.Warming, &left.Cooling, adjusted.Phase.DepositedIceKg, model.VaporizationJPerKg + model.FusionJPerKg},
		{&left.Cooling, &left.Warming, adjusted.Phase.ReEvaporatedLiquidKg, model.VaporizationJPerKg},
		{&left.Cooling, &left.Warming, adjusted.Phase.SublimatedIceKg, model.VaporizationJPerKg + model.FusionJPerKg},
	} {
		if err := spendEnergy(payment.budget, payment.kg, payment.unit, g.AreaM2); err != nil {
			return PreparedV3{}, err
		}
		if payment.budget.Jm2 < 0 {
			return PreparedV3{}, fmt.Errorf("cloud V3: adjustment exceeded its remaining real thermal window")
		}
		// These are distances to fixed sensible bounds, not heat sources.
		// Actual warming moves the cooling bound farther away (and vice versa).
		credit, err := model.EnergyProduct(payment.kg, payment.unit, g.AreaM2)
		if err != nil {
			return PreparedV3{}, err
		}
		*payment.opposite, err = model.AddEnergy(*payment.opposite, credit, g.AreaM2)
		if err != nil {
			return PreparedV3{}, err
		}
	}
	offer := FalloutOfferV3{OpeningCut: openingCut, LiquidKg: adjusted.State.LiquidCloudKg, IceKg: adjusted.State.IceCloudKg}
	offer.ID = offerDigestV3(openingCut, g, actual, remaining, adjusted)
	return PreparedV3{adjusted: adjusted, remaining: left, offer: offer, valid: true}, nil
}

// SettleV3 removes only actual accepted fallout and does not run adjustment a
// second time or credit Lv/Lf again. Rejected portions remain independent clouds
// in the candidate state and must be checkpointed/hashed/audited by the C world.
// On the next day they may re-evaporate/sublimate against that day's real heat.
// There is no end-of-run clear-out, unsupported-temperature drop or next-day loss.
func SettleV3(p PreparedV3, receipt FalloutReceiptV3) (DiagnosticResult, error) {
	if !p.valid || receipt.OpeningCut != p.offer.OpeningCut || receipt.OfferID != p.offer.ID ||
		receipt.LiquidKg < 0 || receipt.IceKg < 0 || receipt.LiquidKg > p.offer.LiquidKg || receipt.IceKg > p.offer.IceKg {
		return DiagnosticResult{}, fmt.Errorf("cloud V3: mismatched cut/offer or unbacked fallout acceptance")
	}
	r := p.adjusted
	r.FallLiquidKg, r.FallIceKg = receipt.LiquidKg, receipt.IceKg
	r.State.LiquidCloudKg -= receipt.LiquidKg
	r.State.IceCloudKg -= receipt.IceKg
	r.FallBlockedLiquidKg, r.FallBlockedIceKg = r.State.LiquidCloudKg, r.State.IceCloudKg
	return r, nil
}

func offerDigestV3(cut string, g ColumnGeometry, actual ColumnState, window ThermalWindow, adjusted DiagnosticResult) string {
	h := sha256.New()
	h.Write([]byte("ORIGIN-CLOUD-V3-PAID-OFFER\x00" + ProfileID + "\x00"))
	var word [8]byte
	put := func(v uint64) { binary.LittleEndian.PutUint64(word[:], v); h.Write(word[:]) }
	put(uint64(len(cut)))
	h.Write([]byte(cut))
	put(uint64(g.AreaM2))
	put(math.Float64bits(g.SurfacePressurePa))
	put(math.Float64bits(g.SensibleCapacityJm2K))
	for _, state := range []ColumnState{actual, adjusted.State} {
		for _, v := range []int64{state.VaporKg, state.LiquidCloudKg, state.IceCloudKg, state.Sensible.Jm2, state.Sensible.RemJ} {
			put(uint64(v))
		}
	}
	for _, e := range []model.Energy{window.Warming, window.Cooling} {
		put(uint64(e.Jm2))
		put(uint64(e.RemJ))
	}
	return hex.EncodeToString(h.Sum(nil))
}
