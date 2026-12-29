package nextgate

import (
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

// Offsets into the columns that actually have a consumer. An absent column
// is an internal storage choice, not a change to field applicability.
type windowField struct {
	daily, monthly, monthEnd, extrema, sensible int
}

type windowLayout struct {
	fields                                      []windowField
	daily, monthly, monthEnd, extrema, sensible int
}

func newWindowLayout(fields []Field, cells int) windowLayout {
	l := windowLayout{fields: make([]windowField, len(fields))}
	for i, f := range fields {
		s := windowField{daily: -1, monthly: -1, monthEnd: -1, extrema: -1, sensible: -1}
		if f.Kind == Water || f.Kind == Temperature {
			s.daily = l.daily
			l.daily += cells
		}
		if f.Kind != Heat || f.Role == "live-carbon" || f.Role == "air-temperature" {
			// The annual live-stock and seasonal checks also select by role.
			s.monthly = l.monthly
			l.monthly += cells
		}
		if f.Kind == Water || f.Kind == Carbon {
			s.monthEnd = l.monthEnd
			l.monthEnd += cells
		}
		if f.Kind == Temperature {
			s.extrema = l.extrema
			l.extrema += cells
		}
		if f.Kind == Heat {
			s.sensible = l.sensible
			l.sensible++
		}
		l.fields[i] = s
	}
	return l
}

type sensibleTotal struct {
	stock    count192
	complete bool
}

type windowDay struct {
	raw          []model.WideJ
	known        []uint64
	sensible     []sensibleTotal
	totalHeat    big.Int
	completeHeat bool
}

func (l windowLayout) newDay() *windowDay {
	return &windowDay{
		raw: make([]model.WideJ, l.daily), known: make([]uint64, (l.daily+63)/64),
		sensible: make([]sensibleTotal, l.sensible),
	}
}

func (d *windowDay) reset() {
	clear(d.known)
	d.totalHeat.SetInt64(0)
	d.completeHeat = true
}

func (d *windowDay) cellKnown(slot int) bool {
	return d.known[slot/64]&(uint64(1)<<(slot%64)) != 0
}

func (d *windowDay) setCell(slot int, w model.WideJ, known bool) {
	d.raw[slot] = w
	if known {
		d.known[slot/64] |= uint64(1) << (slot % 64)
	}
}

func (d *windowDay) addHeat(f Field, s windowField, sum count192, complete bool) {
	if f.Kind != Water && f.Kind != Heat {
		return
	}
	if s.sensible >= 0 {
		d.sensible[s.sensible] = sensibleTotal{stock: sum, complete: complete}
	}
	if !complete {
		// The original enthalpy sum required every raw heat/water cell,
		// even if its applicability area or latent coefficient was zero.
		d.completeHeat = false
		return
	}
	value := sum.integer()
	if f.Kind == Water {
		value.Mul(value, big.NewInt(f.LatentJPerKg))
	}
	d.totalHeat.Add(&d.totalHeat, value)
}

func (o *Observer) storeMonthly(s windowField, cell, month int, w model.WideJ) {
	if s.monthly >= 0 {
		slot := month*o.window.monthly + s.monthly + cell
		o.current.sums[slot].add(w.High, w.Low)
		o.current.counts[slot]++
	}
	if s.monthEnd >= 0 {
		slot := month*o.window.monthEnd + s.monthEnd + cell
		o.current.ends[slot] = w
	}
	if s.extrema >= 0 {
		slot := s.extrema + cell
		if !o.current.minSet[slot] || less(w, o.current.min[slot]) {
			o.current.min[slot] = w
		}
		if !o.current.minSet[slot] || less(o.current.max[slot], w) {
			o.current.max[slot] = w
		}
		o.current.minSet[slot] = true
	}
}
