package nextgate

import (
	"math"
	"math/big"
	"math/bits"
)

const yearDays = 365

var months = [12]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

// count192 bounds storage for sums of 365 signed 128-bit source words.
// It prevents a per-cell big.Int heap object in every monthly ring slot.
type count192 struct {
	lo, mid uint64
	hi      int64
}

func (c *count192) add(wHi int64, wLo uint64) {
	var carry uint64
	c.lo, carry = bits.Add64(c.lo, wLo, 0)
	c.mid, carry = bits.Add64(c.mid, uint64(wHi), carry)
	sign := int64(0)
	if wHi < 0 {
		sign = -1
	}
	c.hi += sign + int64(carry)
}
func (c count192) integer() *big.Int {
	z := new(big.Int).Lsh(big.NewInt(c.hi), 128)
	z.Add(z, new(big.Int).Lsh(new(big.Int).SetUint64(c.mid), 64))
	return z.Add(z, new(big.Int).SetUint64(c.lo))
}

func balanced(values []*big.Rat) *big.Rat {
	if len(values) == 0 {
		return new(big.Rat)
	}
	work := make([]big.Rat, len(values))
	for i, v := range values {
		work[i].Set(v)
	}
	for length := len(work); length > 1; {
		n := 0
		for i := 0; i < length; i += 2 {
			if i+1 < length {
				work[n].Add(&work[i], &work[i+1])
			} else if n != i {
				work[n].Set(&work[i])
			}
			n++
		}
		length = n
	}
	return new(big.Rat).Set(&work[0])
}

// fixedSum uses exact floor/ceil enclosure on Q=2^64, including signed
// seasonal quantities. There is no tolerance. Threshold equality/overlap
// falls back to a balanced exact fold, not a serial growing-denominator sum.
type fixedSum struct {
	lower, upper, denominator big.Int
	values                    []*big.Rat
	exact                     *big.Rat
}

func enclose(values []*big.Rat, denominator int64) *fixedSum {
	s := &fixedSum{values: values}
	var shifted, q, r big.Int
	for _, v := range values {
		shifted.Lsh(v.Num(), 64)
		q.QuoRem(&shifted, v.Denom(), &r)
		if r.Sign() < 0 {
			q.Sub(&q, big.NewInt(1))
		}
		s.lower.Add(&s.lower, &q)
		s.upper.Add(&s.upper, &q)
		if r.Sign() != 0 {
			s.upper.Add(&s.upper, big.NewInt(1))
		}
	}
	s.denominator.Lsh(big.NewInt(denominator), 64)
	if s.lower.Cmp(&s.upper) == 0 {
		s.exact = new(big.Rat).SetFrac(&s.lower, &s.denominator)
	}
	return s
}
func (s *fixedSum) materialize() *big.Rat {
	if s.exact == nil {
		s.exact = balanced(s.values)
		// s.denominator already includes Q; exact values do not.
		d := new(big.Int).Rsh(new(big.Int).Set(&s.denominator), 64)
		s.exact.Quo(s.exact, new(big.Rat).SetInt(d))
	}
	return s.exact
}
func (s *fixedSum) atMost(limit *big.Rat) bool {
	var left, right big.Int
	right.Mul(&s.denominator, limit.Num())
	left.Mul(&s.upper, limit.Denom())
	if left.Cmp(&right) < 0 {
		return true
	}
	left.Mul(&s.lower, limit.Denom())
	if left.Cmp(&right) > 0 {
		return false
	}
	return s.materialize().Cmp(limit) <= 0
}
func (s *fixedSum) atLeast(limit *big.Rat) bool {
	var left, right big.Int
	right.Mul(&s.denominator, limit.Num())
	left.Mul(&s.lower, limit.Denom())
	if left.Cmp(&right) > 0 {
		return true
	}
	left.Mul(&s.upper, limit.Denom())
	if left.Cmp(&right) < 0 {
		return false
	}
	return s.materialize().Cmp(limit) >= 0
}
func (s *fixedSum) display(squareRoot bool) float64 {
	lo, _ := new(big.Rat).SetFrac(&s.lower, &s.denominator).Float64()
	hi, _ := new(big.Rat).SetFrac(&s.upper, &s.denominator).Float64()
	if squareRoot {
		lo, hi = math.Sqrt(lo), math.Sqrt(hi)
	}
	if lo == hi {
		return lo
	}
	v, _ := s.materialize().Float64()
	if squareRoot {
		return math.Sqrt(v)
	}
	return v
}
func (s *fixedSum) detail() string {
	return "exact enclosing bounds=[" + s.lower.String() + "/" + s.denominator.String() + "," + s.upper.String() + "/" + s.denominator.String() + "]; closed threshold; no tolerance"
}

func limits(f Field) [3]*big.Rat {
	if f.Kind == Temperature {
		return [3]*big.Rat{big.NewRat(1, 10), big.NewRat(1, 4), big.NewRat(1, 1)}
	}
	if f.Role == "vapor" || f.Role == "cloud-liquid" || f.Role == "cloud-ice" {
		return [3]*big.Rat{big.NewRat(1, 10), big.NewRat(1, 2), big.NewRat(2, 1)}
	}
	return [3]*big.Rat{big.NewRat(1, 1), big.NewRat(5, 1), big.NewRat(20, 1)}
}

func unit(f Field) string {
	switch f.Kind {
	case Water:
		return "mm"
	case Carbon:
		return "gC/m2"
	case Temperature:
		return "K"
	}
	return "J"
}

func (o *Observer) aggregate(name string, f Field, values []*big.Rat, year, previous, month, day int) []Check {
	var global []*big.Rat
	var band [36][]*big.Rat
	var area [36]int64
	var total int64
	maxCell := -1
	maximum := new(big.Rat)
	for i, v := range values {
		if f.AreaM2[i] == 0 {
			continue
		}
		if v == nil {
			o.missing("series."+f.ID, "missing applicable same-day/month/window value")
			return nil
		}
		weighted := new(big.Rat).Mul(v, new(big.Rat).SetInt64(f.AreaM2[i]))
		global = append(global, weighted)
		total += f.AreaM2[i]
		row := min(35, max(0, int(o.plan.Grid.Cells[i].LatitudeMilliDeg+90000)/5000))
		band[row] = append(band[row], weighted)
		area[row] += f.AreaM2[i]
		if maxCell < 0 || v.Cmp(maximum) > 0 {
			maximum.Set(v)
			maxCell = i
		}
	}
	if total == 0 {
		o.missing("domain."+f.ID, "no independently supported applicable area")
		return nil
	}
	lim := limits(f)
	base := Check{Name: name + "." + f.ID, Unit: unit(f), Year: year, PreviousYear: previous, Month: month, Day: day}
	makeCheck := func(scope string, sum *fixedSum, limit *big.Rat) Check {
		c := base
		c.Scope = scope
		c.Value = sum.display(false)
		c.Limit, _ = limit.Float64()
		c.Passed = sum.atMost(limit)
		c.Detail = sum.detail()
		return c
	}
	result := []Check{makeCheck("global-area-mean-absolute", enclose(global, total), lim[0])}
	for row, terms := range band {
		if area[row] > 0 {
			c := makeCheck("five-degree-band", enclose(terms, area[row]), lim[1])
			c.Band = row
			result = append(result, c)
		}
	}
	c := base
	c.Scope = "worst-applicable-cell"
	c.Value, _ = maximum.Float64()
	c.Limit, _ = lim[2].Float64()
	c.Passed = maximum.Cmp(lim[2]) <= 0
	c.Row, c.Col = o.plan.Grid.Cells[maxCell].Row, o.plan.Grid.Cells[maxCell].Col
	c.Detail = "exact=" + maximum.RatString()
	return append(result, c)
}
