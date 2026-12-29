package v3audit

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// The fifth pool is real retained freshwater solid, not additional ice cover.
// Proved is a SUBSET of detached mass and its footprint is not another pool.
type simpleStock struct {
	core           pools
	detached, cold big.Int
	proved, lo, hi int64
}

type SimpleWetBoundary struct {
	Node               int
	WaterKg, EnthalpyJ string
	MassKg, SensibleJ  [5]string
}
type SimpleWetReport struct {
	Water, Heat        model.Ledger
	Components         []WetComponent
	Boundary           []SimpleWetBoundary
	Accepted, Rejected int
}

func simpleStockOf(n wetstep.NodeStock) simpleStock {
	var x simpleStock
	x.core = stockPools(n)
	x.detached.SetInt64(n.DetachedSnowKg)
	setJoules(&x.cold, n.DetachedSnowSensibleJ)
	x.proved, x.lo, x.hi = n.DetachedProvedKg, n.DetachedPatchLo, n.DetachedPatchHi
	return x
}
func (x *simpleStock) clone() simpleStock {
	var z simpleStock
	z.core = x.core.clone()
	z.detached.Set(&x.detached)
	z.cold.Set(&x.cold)
	z.proved, z.lo, z.hi = x.proved, x.lo, x.hi
	return z
}
func (x *simpleStock) water() *big.Int { return sum(x.core.water(), &x.detached) }
func (x *simpleStock) enthalpy() *big.Int {
	return sum(x.core.enthalpy(), &x.cold, negative(new(big.Int).Mul(&x.detached, number(latentFusion))))
}
func (x *simpleStock) add(y *simpleStock) {
	x.core.add(&y.core)
	x.detached.Add(&x.detached, &y.detached)
	x.cold.Add(&x.cold, &y.cold)
}
func simpleWide(x *big.Int) (model.WideJ, error) {
	if x == nil || !wetSignedHeatFits(x) {
		return model.WideJ{}, auditwhole.ErrRange
	}
	hi, lo := wetBigMagnitude(x)
	if x.Sign() < 0 {
		var borrow uint64
		lo, borrow = bits.Sub64(0, lo, 0)
		hi, _ = bits.Sub64(0, hi, borrow)
	}
	return model.WideJ{High: int64(hi), Low: lo}, nil
}
func simpleShare(x *big.Int, n, d int64) *big.Int {
	if n == 0 {
		return new(big.Int)
	}
	return new(big.Int).Quo(new(big.Int).Mul(x, number(n)), number(d))
}
func simpleDry(s wetstep.Support, x *simpleStock) int64 {
	if x.core.mass[liquidPool].Sign() <= 0 {
		return 0
	}
	switch s.Class {
	case wetstep.CertifiedOpen:
	case wetstep.UnknownClosed:
		if !s.LocalSnowLoad {
			return 0
		}
	default:
		return 0
	}
	// Divide before multiplying: the quotient and remainder terms keep the
	// exact integer capacity without risking kg*108 in a signed word.
	ice := x.core.mass[icePool].Int64()
	return ice/917*108 + (ice%917)*108/917
}
func validateSimple(s wetstep.Support, x *simpleStock) error {
	if s.AreaM2 <= 0 || s.AreaM2 > math.MaxInt64/900 {
		return fmt.Errorf("V3 simple audit: unrepresentable exact wet support")
	}
	if err := validatePools(s, &x.core); err != nil {
		return err
	}
	if !simplePressureMassFits(x) {
		return fmt.Errorf("V3 simple audit: actual floating load overflows pressure kg")
	}
	if err := validatePool(icebergPool, &x.detached, &x.cold); err != nil {
		return fmt.Errorf("detached snow: %w", err)
	}
	if s.Class == wetstep.UnderFixedShelf && x.detached.Sign() != 0 {
		return fmt.Errorf("detached snow: floating material was posted under a fixed shelf")
	}
	if x.core.mass[snowPool].Int64() > simpleDry(s, x) {
		return fmt.Errorf("V3 simple audit: floating snow exceeds exact Archimedes capacity")
	}
	if x.proved < 0 || x.proved > x.detached.Int64() || x.proved == 0 && (x.lo != 0 || x.hi != 0) || x.proved > 0 && (s.Class != wetstep.CertifiedOpen || x.lo < 0 || x.hi <= x.lo || x.hi > s.AreaM2*900) {
		return fmt.Errorf("V3 simple audit: detached proof is not a subset on the actual support")
	}
	return nil
}

func simplePressureMassFits(x *simpleStock) bool {
	if x.detached.Sign() < 0 {
		// The pool itself will be rejected. Preserve whether the original sum
		// reported pressure overflow first, even for a malformed huge debit.
		return sum(&x.core.mass[icePool], &x.core.mass[snowPool], &x.core.mass[icebergPool], &x.detached).IsInt64()
	}
	if !x.detached.IsInt64() {
		return false
	}
	remaining := int64(math.MaxInt64) - x.detached.Int64()
	for i := icePool; i <= icebergPool; i++ {
		mass := x.core.mass[i].Int64()
		if mass > remaining {
			return false
		}
		remaining -= mass
	}
	return true
}

func compareSimple(name string, got, want *simpleStock) error {
	if err := comparePools(name, &got.core, &want.core); err != nil {
		return err
	}
	if got.detached.Cmp(&want.detached) != 0 {
		return same(name+" detached kg", &got.detached, &want.detached)
	}
	if got.cold.Cmp(&want.cold) != 0 {
		return same(name+" detached cold J", &got.cold, &want.cold)
	}
	if got.proved != want.proved || got.lo != want.lo || got.hi != want.hi {
		return fmt.Errorf("%s: detached proof got (%d,%d,%d), want (%d,%d,%d)", name, got.proved, got.lo, got.hi, want.proved, want.lo, want.hi)
	}
	return nil
}
func (a *WetAuditor) checkSimpleState(s wetstep.State) error {
	if s.Scheme != "origin.earth.wetstep/simple-float-1" || s.GraphSHA256 != a.stateSHA || s.RouteSHA256 != a.routeSHA || len(s.Nodes) != len(a.nodes) || len(s.PressureRemainderKg) != len(a.faces) {
		return fmt.Errorf("V3 simple audit: changed scheme, graph, route or shape")
	}
	for i, n := range s.Nodes {
		x := simpleStockOf(n)
		if err := validateSimple(a.nodes[i], &x); err != nil {
			return fmt.Errorf("V3 simple audit node %d: %w", i, err)
		}
	}
	for i, r := range s.PressureRemainderKg {
		if math.IsNaN(r) || math.IsInf(r, 0) || math.Abs(r) >= 1 {
			return fmt.Errorf("V3 simple audit: invalid pressure fraction at face %d", i)
		}
	}
	return nil
}
