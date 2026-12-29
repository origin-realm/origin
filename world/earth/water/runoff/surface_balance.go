package runoff

import (
	"math/big"
	"math/bits"
	"slices"
)

// kg/m² is exactly one millimetre of water under the runoff reference
// density. The opening water surface is (bed*area + mass)/area, unrounded.
type waterColumn struct {
	bed, area, mass int64
}

func (c waterColumn) unsignedHead() (uint64, bool) {
	if c.bed < 0 {
		return 0, false
	}
	hi, lo := bits.Mul64(uint64(c.bed), uint64(c.area))
	n, carry := bits.Add64(lo, uint64(c.mass), 0)
	return n, hi == 0 && carry == 0
}

func (c waterColumn) exactHead() *big.Rat {
	n := new(big.Int).Mul(big.NewInt(c.bed), big.NewInt(c.area))
	n.Add(n, big.NewInt(c.mass))
	return new(big.Rat).SetFrac(n, big.NewInt(c.area))
}

// waterSlope is a positive slope. For the common case its numerator takes
// two uint64 words; the common source area is factored out. A generic signed
// or larger fixture uses the same rational expression at full precision.
type waterSlope struct {
	hi, lo, den uint64
	wide        *big.Rat
}

func (s waterSlope) positive() bool { return s.wide != nil || s.den != 0 }

func positiveWaterSlope(src surfaceCell, srcMass int64, dst surfaceCell, dstMass, distance int64) waterSlope {
	a, b := src.column(srcMass), dst.column(dstMass)
	an, aOK := a.unsignedHead()
	bn, bOK := b.unsignedHead()
	denHi, den := bits.Mul64(uint64(b.area), uint64(distance))
	if aOK && bOK && denHi == 0 {
		hi, lo, positive := positiveDifference(an, uint64(b.area), bn, uint64(a.area))
		if positive {
			return waterSlope{hi: hi, lo: lo, den: den}
		}
		return waterSlope{}
	}
	scale := new(big.Rat).SetFrac64(a.area, distance)
	drop := new(big.Rat).Sub(a.exactHead(), b.exactHead())
	if drop.Sign() <= 0 {
		return waterSlope{}
	}
	return waterSlope{wide: drop.Mul(drop, scale)}
}

func (s waterSlope) compare(t waterSlope) int {
	if !t.positive() {
		if s.positive() {
			return 1
		}
		return 0
	}
	if !s.positive() {
		return -1
	}
	if s.wide != nil || t.wide != nil {
		return s.exact().Cmp(t.exact())
	}
	left := times128(s.hi, s.lo, t.den)
	right := times128(t.hi, t.lo, s.den)
	for i := range left {
		if left[i] < right[i] {
			return -1
		}
		if left[i] > right[i] {
			return 1
		}
	}
	return 0
}

func (s waterSlope) exact() *big.Rat {
	if s.wide != nil {
		return s.wide
	}
	n := new(big.Int).SetUint64(s.hi)
	n.Lsh(n, 64).Add(n, new(big.Int).SetUint64(s.lo))
	return new(big.Rat).SetFrac(n, new(big.Int).SetUint64(s.den))
}

func times128(hi, lo, k uint64) [3]uint64 {
	mid, low := bits.Mul64(lo, k)
	top, cross := bits.Mul64(hi, k)
	mid, carry := bits.Add64(mid, cross, 0)
	return [3]uint64{top + carry, mid, low}
}

func positiveDifference(a, b, c, d uint64) (hi, lo uint64, positive bool) {
	ah, al := bits.Mul64(a, b)
	ch, cl := bits.Mul64(c, d)
	lo, borrow := bits.Sub64(al, cl, 0)
	hi, borrow = bits.Sub64(ah, ch, borrow)
	return hi, lo, borrow == 0 && (hi != 0 || lo != 0)
}

func compareProducts(a, b, c, d uint64) int {
	ah, al := bits.Mul64(a, b)
	ch, cl := bits.Mul64(c, d)
	if ah < ch || ah == ch && al < cl {
		return -1
	}
	if ah > ch || ah == ch && al > cl {
		return 1
	}
	return 0
}

// Each donor has strictly greater opening head than the receiver, and offers
// only to this receiver. Solve for the one hypothetical shared head H:
//
//	A_r (H - z_r) - m_r = sum clamp(A_i (h_i - H), 0, m_i).
//
// The right side is continuous and nonincreasing. Its breaks are the donor's
// bed (all its opening liquid can leave below this level) and opening surface
// (no liquid leaves above it). Pay only floor of each donor's exact amount.
// This leaves the receiver no higher than H and each paying donor no lower
// than H, even with many incoming faces. A simultaneous outgoing parcel
// lowers the receiver, and an incoming one raises the payer; neither can
// reverse a paid head, and neither funds what was already quoted.
func balanceWaterLevel(receiver waterColumn, donors []waterColumn) [4]int64 {
	if amounts, ok := balanceWaterLevelFast(receiver, donors); ok {
		return amounts
	}
	return balanceWaterLevelExact(receiver, donors)
}

type levelChange struct {
	level, numerator, area uint64
	start                  bool
}

func balanceWaterLevelFast(receiver waterColumn, donors []waterColumn) (amounts [4]int64, ok bool) {
	h0, ok := receiver.unsignedHead()
	if !ok {
		return amounts, false
	}
	if len(donors) == 1 {
		// Solve the two-column case directly; clamping retains a dry bed
		// above the potential shared stage. No folds or sort are needed.
		source := donors[0]
		h1, ok := source.unsignedHead()
		if !ok {
			return amounts, false
		}
		d := uint64(receiver.area) + uint64(source.area)
		hi, lo, positive := positiveDifference(h1, uint64(receiver.area), h0, uint64(source.area))
		if positive {
			amounts[0] = cappedWaterQuotient(hi, lo, d, source.mass)
		}
		return amounts, true
	}
	b, d := h0, uint64(receiver.area)
	var sources [4]uint64
	var changes [8]levelChange
	var count int
	for i, source := range donors {
		head, ok := source.unsignedHead()
		if !ok {
			return amounts, false
		}
		sources[i] = head
		a, m := uint64(source.area), uint64(source.mass)
		bed := head - m
		changes[count] = levelChange{level: head, numerator: head, area: a}
		count++
		var c, dc uint64
		if compareProducts(h0, a, bed, uint64(receiver.area)) < 0 {
			changes[count] = levelChange{level: bed, numerator: bed, area: a, start: true}
			count++
			b, c = bits.Add64(b, m, 0) // saturated donor
		} else {
			b, c = bits.Add64(b, head, 0) // partially contributing donor
			d, dc = bits.Add64(d, a, 0)
		}
		if c != 0 || dc != 0 {
			return amounts, false
		}
	}
	slices.SortFunc(changes[:count], func(a, b levelChange) int {
		return compareProducts(a.level, b.area, b.level, a.area)
	})
	for _, change := range changes[:count] {
		if compareProducts(b, change.area, change.level, d) <= 0 {
			break
		}
		if change.start {
			var c, dc uint64
			b, c = bits.Add64(b, change.numerator, 0)
			d, dc = bits.Add64(d, change.area, 0)
			if c != 0 || dc != 0 {
				return amounts, false
			}
		} else {
			b -= change.numerator
			d -= change.area
		}
	}
	for i, source := range donors {
		hi, lo, positive := positiveDifference(sources[i], d, b, uint64(source.area))
		if !positive {
			continue
		}
		amounts[i] = cappedWaterQuotient(hi, lo, d, source.mass)
	}
	return amounts, true
}

func cappedWaterQuotient(hi, lo, den uint64, mass int64) int64 {
	if hi >= den { // a quotient larger than uint64 already exceeds the donor mass
		return mass
	}
	q, _ := bits.Div64(hi, lo, den)
	return int64(min(uint64(mass), q))
}

// Full-precision equivalent for signed terrain heights and the wide overflow
// cases. No guessed bounds on heights, areas, or total mass enter this path.
func balanceWaterLevelExact(receiver waterColumn, donors []waterColumn) (amounts [4]int64) {
	type event struct {
		height *big.Rat
		index  int
		start  bool
	}
	var changes []event
	var heads [4]*big.Rat
	h0 := receiver.exactHead()
	a0 := new(big.Rat).SetInt64(receiver.area)
	b := new(big.Rat).Mul(h0, a0)
	d := new(big.Rat).Set(a0)
	for i, donor := range donors {
		a := new(big.Rat).SetInt64(donor.area)
		head := donor.exactHead()
		bed := new(big.Rat).SetInt64(donor.bed)
		heads[i] = head
		changes = append(changes, event{height: head, index: i})
		if h0.Cmp(bed) < 0 {
			changes = append(changes, event{height: bed, index: i, start: true})
			b.Add(b, new(big.Rat).SetInt64(donor.mass))
		} else {
			b.Add(b, new(big.Rat).Mul(head, a))
			d.Add(d, a)
		}
	}
	slices.SortFunc(changes, func(a, b event) int { return a.height.Cmp(b.height) })
	var h big.Rat
	for _, change := range changes {
		if h.Quo(b, d).Cmp(change.height) <= 0 {
			break
		}
		area := new(big.Rat).SetInt64(donors[change.index].area)
		moment := new(big.Rat).Mul(change.height, area)
		if change.start {
			b.Add(b, moment)
			d.Add(d, area)
		} else {
			b.Sub(b, moment)
			d.Sub(d, area)
		}
	}
	h.Quo(b, d)
	for i, donor := range donors {
		drop := new(big.Rat).Sub(heads[i], &h)
		if drop.Sign() <= 0 {
			continue
		}
		amount := drop.Mul(drop, new(big.Rat).SetInt64(donor.area))
		kg := new(big.Int).Quo(amount.Num(), amount.Denom())
		if kg.Cmp(big.NewInt(donor.mass)) < 0 {
			amounts[i] = kg.Int64()
		} else {
			amounts[i] = donor.mass
		}
	}
	return amounts
}
