package counter

import "math/big"

const (
	maxPoints = 2000
	maxTotal  = 64
)

var zero = new(big.Int)

func evaluate(expr form, values []*big.Int) *big.Int {
	sum := new(big.Int).Set(expr[0])
	var product big.Int
	for i, value := range values {
		if expr[i+1].Sign() != 0 {
			sum.Add(sum, product.Mul(expr[i+1], value))
		}
	}
	return sum
}

// A turn is one branch taken at a split.
type turn struct {
	kind         string
	i, j, m      int
	branch, last int
	family       *family
}

// basis rewrites the parent's parameters in terms of the branch's own.
func (t turn) basis(arity int) ([]form, int) {
	basis := identity(arity)
	switch {
	case t.kind == "prefix" && t.branch < t.last:
		return pinned(arity, t.i, []*big.Int{big.NewInt(int64(t.branch))}), arity - 1
	case t.kind == "prefix":
		basis[t.i][0] = big.NewInt(int64(t.m))
	case t.kind == "mod":
		basis[t.i][0] = big.NewInt(int64(t.branch))
		basis[t.i][t.i+1] = big.NewInt(int64(t.m))
	case t.kind == "level" && t.branch == 0:
		return pinned(arity, t.i, t.family.start), arity - len(t.family.start)
	case t.kind == "level":
		block := basis[t.i : t.i+len(t.family.start)]
		copy(block, instantiate(t.family.step, block, arity))
	case t.branch == 0:
		basis[t.i][t.j+1] = one
	default:
		basis[t.j][t.i+1] = one
		basis[t.j][0] = one
	}
	return basis, arity
}

// pinned fixes a run of parameters and drops them from the list.
func pinned(arity, at int, values []*big.Int) []form {
	left := arity - len(values)
	free := identity(left)
	basis := append([]form(nil), free[:at]...)
	basis = append(basis, constants(values, left)...)
	return append(basis, free[at:]...)
}

// carry gives the blocks that are still blocks inside the branch. Any split but
// "level" turns the block it rewrites into ordinary numbers for good.
func (t turn) carry(blocks []block) []block {
	rewritten, dropped := t.i, 0
	switch {
	case t.kind == "compare" && t.branch == 1:
		rewritten = t.j
	case t.kind == "prefix" && t.branch < t.last:
		dropped = 1
	case t.kind == "level" && t.branch == 0:
		dropped = len(t.family.start)
	}
	var kept []block
	for _, b := range blocks {
		if b.covers(rewritten) {
			if t.kind != "level" || t.branch == 0 {
				continue
			}
			b.layer--
		} else if b.at > t.i {
			b.at -= dropped
		}
		kept = append(kept, b)
	}
	return kept
}

// A point is one concrete choice of the current parameters. lead is the size of
// the definition's first part, which an induction base must hold at zero.
type point struct {
	values []*big.Int
	blocks []block
	lead   int
}

// side says which branch of the split this point belongs to.
func (t turn) side(at point) int {
	value := at.values[t.i]
	switch t.kind {
	case "prefix":
		if value.Cmp(big.NewInt(int64(t.m))) < 0 {
			return int(value.Int64())
		}
		return t.m
	case "mod":
		return int(new(big.Int).Mod(value, big.NewInt(int64(t.m))).Int64())
	case "level":
		for _, b := range at.blocks {
			if b.at == t.i && b.layer > 0 {
				return 1
			}
		}
		return 0
	}
	if value.Cmp(at.values[t.j]) >= 0 {
		return 0
	}
	return 1
}

func (t turn) follow(at point) point {
	values := append([]*big.Int(nil), at.values...)
	drop := 0
	switch {
	case t.kind == "prefix" && t.branch < t.last:
		drop = 1
	case t.kind == "prefix":
		values[t.i] = new(big.Int).Sub(values[t.i], big.NewInt(int64(t.m)))
	case t.kind == "mod":
		values[t.i] = new(big.Int).Div(values[t.i], big.NewInt(int64(t.m)))
	case t.kind == "level" && t.branch == 0:
		drop = len(t.family.start)
	case t.kind == "level":
		for _, b := range at.blocks {
			if b.at == t.i {
				copy(values[t.i:], b.family.layer(b.layer-1))
			}
		}
	case t.branch == 0:
		values[t.i] = new(big.Int).Sub(values[t.i], values[t.j])
	default:
		values[t.j] = new(big.Int).Sub(values[t.j], plusOne(form{values[t.i]})[0])
	}
	values = append(values[:t.i], values[t.i+drop:]...)
	return point{values: values, blocks: t.carry(at.blocks), lead: at.lead}
}

// scope is the range a definition speaks about, before any split.
type scope struct {
	arity  int
	blocks []block
}

// points visits the scope from small to large until visit says stop.
func (s scope) points(visit func(point) bool) {
	var starts []*block
	for i := 0; i < s.arity; {
		var found *block
		for k := range s.blocks {
			if s.blocks[k].at == i {
				found = &s.blocks[k]
			}
		}
		starts = append(starts, found)
		if found == nil {
			i++
		} else {
			i += found.width()
		}
	}
	seen, stopped := 0, false
	sizes := make([]int, len(starts))
	emit := func() {
		at := point{}
		for k, size := range sizes {
			if k == 0 {
				at.lead = size
			}
			if starts[k] == nil {
				at.values = append(at.values, big.NewInt(int64(size)))
				continue
			}
			b := *starts[k]
			b.layer = size
			at.blocks = append(at.blocks, b)
			at.values = append(at.values, b.family.layer(size)...)
		}
		seen++
		stopped = visit(at) || seen == maxPoints
	}
	if len(starts) == 0 {
		emit()
		return
	}
	var spread func(k, rest int)
	spread = func(k, rest int) {
		if k == len(sizes)-1 {
			sizes[k] = rest
			emit()
			return
		}
		for size := rest; size >= 0 && !stopped; size-- {
			sizes[k] = size
			spread(k+1, rest-size)
		}
	}
	for total := 0; total <= maxTotal && !stopped; total++ {
		spread(0, total)
	}
}

// find returns the first point of the definition's own range that reaches this
// branch and really fails there.
func (p proofState) find(fails func(point) bool) []string {
	var text []string
	p.scope.points(func(at point) bool {
		if p.base && at.lead != 0 {
			return false
		}
		for _, t := range p.route {
			if t.side(at) != t.branch {
				return false
			}
			at = t.follow(at)
		}
		if !fails(at) {
			return false
		}
		text = make([]string, len(at.values))
		for i, value := range at.values {
			text[i] = value.String()
		}
		return true
	})
	return text
}

func anywhere(point) bool { return true }

// refuse stops the check. Definitions without blocks keep the v1 witnesses in
// plain; the others report only points that truly fail, or none at all.
func (p proofState) refuse(code string, step int, plain [][]string, fails ...func(point) bool) {
	out := decision{Code: code, At: p.at, Step: step, Witness: plain}
	if p.entry {
		out.Witness = [][]string{{}}
	} else if len(p.scope.blocks) > 0 || code == "level" {
		out.Witness = nil
		for _, fail := range fails {
			found := p.find(fail)
			if found == nil {
				out.Witness = nil
				break
			}
			out.Witness = append(out.Witness, found)
		}
	}
	panic(out)
}
