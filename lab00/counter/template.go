package counter

import (
	"math/big"
	"strings"
)

type template struct {
	pc      int
	base    []*big.Int
	vectors [][]*big.Int
	inverse [][]big.Rat
}

func newTemplate(pc int, base []*big.Int, vectors [][]*big.Int) (template, bool) {
	t := template{pc: pc, base: base, vectors: vectors}
	n, k := len(base), len(vectors)
	if k > n {
		return t, false
	}
	matrix := make([][]big.Rat, n)
	for r := range matrix {
		matrix[r] = make([]big.Rat, k+n)
		matrix[r][k+r].SetInt64(1)
		for col, vector := range vectors {
			matrix[r][col].SetInt(vector[r])
		}
	}
	t.inverse = make([][]big.Rat, k)
	for col := 0; col < k; col++ {
		pivot := col
		for pivot < n && matrix[pivot][col].Sign() == 0 {
			pivot++
		}
		if pivot == n {
			return t, false
		}
		matrix[col], matrix[pivot] = matrix[pivot], matrix[col]
		var scale, product big.Rat
		scale.Set(&matrix[col][col])
		for j := col; j < k+n; j++ {
			matrix[col][j].Quo(&matrix[col][j], &scale)
		}
		for r := 0; r < n; r++ {
			if r == col {
				continue
			}
			scale.Set(&matrix[r][col])
			if scale.Sign() == 0 {
				continue
			}
			for j := col; j < k+n; j++ {
				product.Mul(&matrix[col][j], &scale)
				matrix[r][j].Sub(&matrix[r][j], &product)
			}
		}
	}
	for i := range t.inverse {
		t.inverse[i] = matrix[i][k:]
	}
	return t, true
}

func (t template) frame() []form {
	values := make([]form, len(t.base))
	for r, value := range t.base {
		row := form{value}
		for _, vector := range t.vectors {
			row = append(row, vector[r])
		}
		values[r] = row
	}
	return values
}

func (t template) key() string {
	var key strings.Builder
	key.WriteByte(byte('A' + t.pc))
	for _, row := range t.frame() {
		key.WriteByte('_')
		key.WriteString(formText(row))
	}
	return key.String()
}

// Solves the affine equation t(arguments)==regs and accepts only integral,
// nonnegative coefficients, checking every coordinate after solving.
func (t template) fit(regs []form) ([]form, bool) {
	arity := len(regs[0]) - 1
	args := make([]form, len(t.vectors))
	if len(args) == 0 {
		for r, row := range regs {
			if row[0].Cmp(t.base[r]) != 0 {
				return nil, false
			}
			for _, value := range row[1:] {
				if value.Sign() != 0 {
					return nil, false
				}
			}
		}
		return args, true
	}
	for k := range args {
		args[k] = zeroForm(arity)
	}
	var total, number, product big.Rat
	var diff, value, term big.Int
	for j := 0; j <= arity; j++ {
		for k, weights := range t.inverse {
			total.SetInt64(0)
			for r, weight := range weights {
				if weight.Sign() == 0 {
					continue
				}
				v := regs[r][j]
				if j == 0 {
					v = diff.Sub(v, t.base[r])
				}
				product.Mul(number.SetInt(v), &weight)
				total.Add(&total, &product)
			}
			if total.Sign() < 0 || !total.IsInt() {
				return nil, false
			}
			args[k][j].Set(total.Num())
		}
		for r, row := range regs {
			value.SetInt64(0)
			if j == 0 {
				value.Set(t.base[r])
			}
			for k, vector := range t.vectors {
				term.Mul(args[k][j], vector[r])
				value.Add(&value, &term)
			}
			if value.Cmp(row[j]) != 0 {
				return nil, false
			}
		}
	}
	return args, true
}
