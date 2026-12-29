package drymass

import (
	"math/big"
	"math/bits"
	"strconv"
)

// amount is the signed 128-bit reduction used by the grid stock ledger.
// At most MaxInt cells of at most MaxInt64 kg fit comfortably in it.
type amount struct {
	hi int64
	lo uint64
}

func units(value int64) amount {
	return amount{hi: value >> 63, lo: uint64(value)}
}

func (a amount) add(b amount) amount {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	return amount{hi: a.hi + b.hi + int64(carry), lo: lo}
}

func (a amount) sub(b amount) amount {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	return amount{hi: a.hi - b.hi - int64(borrow), lo: lo}
}

func (a amount) String() string {
	if a == units(int64(a.lo)) {
		return strconv.FormatInt(int64(a.lo), 10)
	}
	var value, low big.Int
	value.SetInt64(a.hi)
	value.Lsh(&value, 64)
	value.Add(&value, low.SetUint64(a.lo))
	return value.String()
}

// There are no external transfers or outstanding amounts in a settled dry
// step. Reduce both inventories rather than assuming face cancellation.
type stockLedger struct {
	opening, closing amount
}

func (s *stockLedger) add(opening, closing int64) {
	s.opening = s.opening.add(units(opening))
	s.closing = s.closing.add(units(closing))
}
