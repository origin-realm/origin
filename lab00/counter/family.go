package counter

import (
	"encoding/json"
	"math/big"
)

const maxLayer = 256

// tooBig stands for every number no certificate text can spell (256 digits).
// Folding larger values into it is exact for the nonnegative sums and products
// below, and keeps deep layers cheap.
var tooBig = new(big.Int).Exp(big.NewInt(10), big.NewInt(256), nil)

// A family is a chain of cells: layer 0 is start, each next layer is step.
type family struct {
	start  []*big.Int
	step   []form
	exact  [][]*big.Int // layers, for witnesses
	folded [][]form     // layer t as constants, folded at tooBig
	climbs [][]form     // t steps above a symbolic layer, folded at tooBig
}

// A block is one run of parameters that is always some layer of its family.
// layer is only meaningful inside a concrete point.
type block struct {
	at, layer int
	family    *family
}

func (b block) width() int { return len(b.family.start) }

func (b block) covers(i int) bool { return i >= b.at && i < b.at+b.width() }

func readFamilies(value any) []*family {
	list := asArray(value, 64)
	if len(list) == 0 {
		format()
	}
	families := make([]*family, len(list))
	for i, item := range list {
		raw := object(item, "start", "step")
		start, step := asArray(raw["start"], 8), asArray(raw["step"], 8)
		if len(start) == 0 || len(start) != len(step) {
			format()
		}
		f := &family{step: arguments(step, len(start))}
		for _, value := range start {
			number, ok := value.(json.Number)
			if !ok {
				format()
			}
			f.start = append(f.start, parseForm(string(number), 0)[0])
		}
		if f.start[0].Sign() != 0 {
			format()
		}
		families[i] = f
	}
	return families
}

func readBlocks(value any, arity int, families []*family) []block {
	list := asArray(value, arity)
	if len(list) == 0 {
		format()
	}
	free := 0
	var blocks []block
	for _, item := range list {
		pair := asArray(item, 2)
		if len(pair) != 2 {
			format()
		}
		b := block{at: smallNumber(pair[0], arity-1), family: families[smallNumber(pair[1], len(families)-1)]}
		if b.at < free || b.at+b.width() > arity {
			format()
		}
		free = b.at + b.width()
		blocks = append(blocks, b)
	}
	return blocks
}

func constants(values []*big.Int, arity int) []form {
	forms := make([]form, len(values))
	for i, value := range values {
		forms[i] = zeroForm(arity)
		forms[i][0] = value
	}
	return forms
}

func fold(forms []form) []form {
	for _, expr := range forms {
		for i, value := range expr {
			if value.Cmp(tooBig) > 0 {
				expr[i] = tooBig
			}
		}
	}
	return forms
}

func (f *family) layer(t int) []*big.Int {
	if f.exact == nil {
		f.exact = [][]*big.Int{f.start}
	}
	for len(f.exact) <= t {
		last := f.exact[len(f.exact)-1]
		next := make([]*big.Int, len(last))
		for i, expr := range f.step {
			next[i] = evaluate(expr, last)
		}
		f.exact = append(f.exact, next)
	}
	return f.exact[t]
}

func (f *family) constant(t int) []form {
	if f.folded == nil {
		f.folded = [][]form{fold(constants(f.start, 0))}
	}
	for len(f.folded) <= t {
		f.folded = append(f.folded, fold(instantiate(f.step, f.folded[len(f.folded)-1], 0)))
	}
	return f.folded[t]
}

func (f *family) climb(t int) []form {
	if f.climbs == nil {
		f.climbs = [][]form{identity(len(f.start))}
	}
	for len(f.climbs) <= t {
		f.climbs = append(f.climbs, fold(instantiate(f.step, f.climbs[len(f.climbs)-1], len(f.start))))
	}
	return f.climbs[t]
}

// sameAt reports whether forms equal the pattern once the pattern's parameters
// are placed at parameter position at.
func sameAt(forms, pattern []form, at int) bool {
	for q, expr := range forms {
		for i, value := range expr {
			want := zero
			if i == 0 {
				want = pattern[q][0]
			} else if r := i - at; r >= 1 && r < len(pattern[q]) {
				want = pattern[q][r]
			}
			if value.Cmp(want) != 0 {
				return false
			}
		}
	}
	return true
}

func (p proofState) isLayer(forms []form, f *family) bool {
	for t := 0; t <= maxLayer; t++ {
		if sameAt(forms, f.constant(t), 0) {
			return true
		}
	}
	for _, b := range p.blocks {
		for t := 0; b.family == f && t <= maxLayer; t++ {
			if sameAt(forms, f.climb(t), b.at) {
				return true
			}
		}
	}
	return false
}

// requireLayers is what keeps a running-string definition honest: whatever is
// filled into one of its blocks must be a layer, not merely numbers.
func (p proofState) requireLayers(blocks []block, actual []form, step int) {
	for _, b := range blocks {
		forms := actual[b.at : b.at+b.width()]
		if p.isLayer(forms, b.family) {
			continue
		}
		p.refuse("level", step, nil, func(at point) bool {
			for t := 0; t <= maxLayer; t++ {
				same := true
				for q, value := range b.family.layer(t) {
					same = same && value.Cmp(evaluate(forms[q], at.values)) == 0
				}
				if same {
					return false
				}
			}
			return true
		})
	}
}
