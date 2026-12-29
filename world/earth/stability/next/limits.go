package nextgate

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
)

// LimitDay mirrors only the bounded production V3FalloutLimitsDay. The host
// converts that true after-ACK result; this observer never rescans Trace.Cells
// or reruns the capacity/phase/physics kernels to manufacture another cause.
type LimitDay struct {
	Day                                  int
	StateSHA256                          string
	Anchor                               chronos.PrefixAnchor
	Cells                                int
	Excess, ReEvap, NoCapacity, NoWindow LimitCategory
}
type LimitCategory struct {
	Count       int
	First, Peak *LimitPoint
}
type LimitPhase struct {
	CondensedLiquidKg, DepositedIceKg, ReEvaporatedLiquidKg, SublimatedIceKg int64
	SensibleDelta                                                            model.Energy
}
type LimitPoint struct {
	Cell                                 int
	AreaM2                               int64
	UnresolvedKg, VaporKg                int64
	CapacityKg                           *int64
	Cause, WindowWitnessReason           string
	RemainingWarmingJ, RemainingCoolingJ string
	BeforeAir, FinalAir                  model.Energy
	ActualPhase                          LimitPhase
	WindowAvailable                      bool
	LowerAirH, UpperAirH                 *model.Energy
}
type LimitEvent struct {
	Day         int
	StateSHA256 string
	Anchor      chronos.PrefixAnchor
	Point       LimitPoint
}
type LimitSummary struct {
	Class                                                  string
	ObservedDays, CellDays, AffectedDays, AffectedCellDays int64
	First, Maximum                                         *LimitEvent
	Note                                                   string
}

func limitCategories(d *LimitDay) []struct {
	name  string
	value LimitCategory
} {
	return []struct {
		name  string
		value LimitCategory
	}{{"supersaturated", d.Excess}, {"reevaporation-limited", d.ReEvap}, {"capacity-unavailable", d.NoCapacity}, {"heat-window-unavailable", d.NoWindow}}
}

func (o *Observer) validateLimitDay(day Day) error {
	d := day.Limits
	if d == nil {
		return nil
	}
	if d.Day != day.Receipt.Day || d.StateSHA256 != day.Receipt.StateSHA256 || d.Anchor != day.Anchor || d.Cells != len(o.plan.Grid.Cells) {
		return fmt.Errorf("next gate: compact atmospheric constraints name another true ACK/state/cell scope")
	}
	for _, category := range limitCategories(d) {
		c := category.value
		if c.Count < 0 || c.Count > d.Cells || c.Count == 0 && (c.First != nil || c.Peak != nil) || c.Count > 0 && c.Peak == nil {
			return fmt.Errorf("next gate: incomplete compact constraint count/peak")
		}
		for _, p := range []*LimitPoint{c.First, c.Peak} {
			if p == nil {
				continue
			}
			if p.Cell < 0 || p.Cell >= d.Cells || p.AreaM2 != o.plan.Grid.Cells[p.Cell].AreaM2 || p.UnresolvedKg < 0 || p.VaporKg < 0 || p.CapacityKg != nil && *p.CapacityKg < 0 {
				return fmt.Errorf("next gate: malformed compact source point")
			}
			h, err := WholeEnergy(p.FinalAir, p.AreaM2)
			if err != nil {
				return err
			}
			actual, known := o.roleRaw(day.After, "air-sensible", p.Cell)
			if known && actual.Cmp(rawInteger(h)) != 0 {
				return fmt.Errorf("next gate: compact point used pre-C/visual H instead of final native H")
			}
			if p.WindowAvailable && (p.LowerAirH == nil || p.UpperAirH == nil) {
				return fmt.Errorf("next gate: available source window lacks original H endpoints")
			}
		}
	}
	return nil
}

func (o *Observer) observeLimits(day Day) {
	d := day.Limits
	if d == nil {
		o.missing("constraint.day-source", "bounded same-ACK production reducer missing; no zero counts inferred")
		return
	}
	if o.limits == nil {
		o.limits = map[string]*LimitSummary{}
	}
	for _, category := range limitCategories(d) {
		s := o.limits[category.name]
		if s == nil {
			s = &LimitSummary{Class: category.name, Note: "Conditional source diagnostic, not a new fitted threshold. Capacity/window absence and unproven phase cause remain unavailable. No full-cell history retained."}
			o.limits[category.name] = s
		}
		s.ObservedDays++
		s.CellDays += int64(d.Cells)
		c := category.value
		if c.Count == 0 {
			continue
		}
		s.AffectedDays++
		s.AffectedCellDays += int64(c.Count)
		if c.First != nil && s.First == nil {
			s.First = &LimitEvent{Day: d.Day, StateSHA256: d.StateSHA256, Anchor: d.Anchor, Point: *cloneLimitPoint(c.First)}
		} else if c.First == nil {
			o.missing("constraint.first."+category.name, "source exports only daily peak; original first cell cannot be inferred")
		}
		if c.Peak != nil && (s.Maximum == nil || c.Peak.UnresolvedKg > s.Maximum.Point.UnresolvedKg) {
			s.Maximum = &LimitEvent{Day: d.Day, StateSHA256: d.StateSHA256, Anchor: d.Anchor, Point: *cloneLimitPoint(c.Peak)}
		}
		if category.name == "capacity-unavailable" || category.name == "heat-window-unavailable" {
			o.missing("constraint."+category.name, "true source reports unavailable; raw H/window/phase kept, never replaced by zero or guessed cause")
		}
	}
}

func cloneLimitPoint(p *LimitPoint) *LimitPoint {
	if p == nil {
		return nil
	}
	copy := *p
	if p.CapacityKg != nil {
		v := *p.CapacityKg
		copy.CapacityKg = &v
	}
	if p.LowerAirH != nil {
		v := *p.LowerAirH
		copy.LowerAirH = &v
	}
	if p.UpperAirH != nil {
		v := *p.UpperAirH
		copy.UpperAirH = &v
	}
	return &copy
}
func cloneLimitDay(d *LimitDay) *LimitDay {
	if d == nil {
		return nil
	}
	copy := *d
	clone := func(c LimitCategory) LimitCategory {
		c.First = cloneLimitPoint(c.First)
		c.Peak = cloneLimitPoint(c.Peak)
		return c
	}
	copy.Excess = clone(d.Excess)
	copy.ReEvap = clone(d.ReEvap)
	copy.NoCapacity = clone(d.NoCapacity)
	copy.NoWindow = clone(d.NoWindow)
	return &copy
}
func (o *Observer) limitSummaries() []LimitSummary {
	var result []LimitSummary
	for _, name := range []string{"supersaturated", "reevaporation-limited", "capacity-unavailable", "heat-window-unavailable"} {
		if p := o.limits[name]; p != nil {
			copy := *p
			if p.First != nil {
				e := *p.First
				e.Point = *cloneLimitPoint(&p.First.Point)
				copy.First = &e
			}
			if p.Maximum != nil {
				e := *p.Maximum
				e.Point = *cloneLimitPoint(&p.Maximum.Point)
				copy.Maximum = &e
			}
			result = append(result, copy)
		}
	}
	return result
}
