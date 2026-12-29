package counter

import (
	"math/big"
	"strconv"
)

type definition struct {
	pc, arity int
	regs, end []form
	proof     any
	blocks    []block
}

func (d definition) scope() scope { return scope{d.arity, d.blocks} }

// counted is how many leading parameters the induction runs on: the whole
// first block when it leads, otherwise the ordinary count n.
func (d definition) counted() int {
	if len(d.blocks) > 0 && d.blocks[0].at == 0 {
		return d.blocks[0].width()
	}
	return 1
}

type checker struct {
	m              Machine
	families       []*family
	macros, shapes []definition
	relay          *relayCheck
	feedback       bool
}

func (c checker) definition(v any, macro bool) definition {
	fields := []string{"pc", "arity", "regs", "proof"}
	if macro {
		fields = append(fields, "end")
	}
	raw := object(v, optional(v, "groups", fields...)...)
	pc, ok := address(asString(raw["pc"]), len(c.m.code))
	arity := smallNumber(raw["arity"], 24)
	if !ok || pc == halt || (macro && arity == 0) {
		format()
	}
	readFrame := func(member string) []form {
		regs := asArray(raw[member], c.m.size)
		if len(regs) != c.m.size {
			format()
		}
		if !c.feedback {
			return arguments(regs, arity)
		}
		forms := make([]form, len(regs))
		for i, value := range regs {
			field := definitionField(macro, len(c.macros), len(c.shapes), member, i)
			forms[i] = parseFormAt(value, arity, field)
		}
		return forms
	}
	result := definition{pc: pc, arity: arity, regs: readFrame("regs"), proof: raw["proof"]}
	if macro {
		result.end = readFrame("end")
	}
	if value, ok := raw["groups"]; ok {
		result.blocks = readBlocks(value, arity, c.families)
	}
	return result
}

type proofState struct {
	pc, arity   int
	regs        []form
	at          string
	entry, base bool
	macro       int
	component   int // dependency node for a relay proof
	left, goal  []form
	blocks      []block // parameters that are still running strings here
	scope       scope   // the definition's range where its proof started
	route       []turn  // branches taken since
}

func (p proofState) requirePC(pc, step int) {
	if p.pc != pc {
		p.refuse("location", step, plain(p.arity, 0), anywhere)
	}
}

func (p proofState) requireRegs(got, want []form, step int) {
	for i, register := range got {
		for j, coefficient := range register {
			if coefficient.Cmp(want[i][j]) != 0 {
				p.refuse("register", step, plain(p.arity, j), func(at point) bool {
					for r := range got {
						if evaluate(got[r], at.values).Cmp(evaluate(want[r], at.values)) != 0 {
							return true
						}
					}
					return false
				})
			}
		}
	}
}

// induct proves a macro: true for zero, and true for one more if true before.
func (c checker) induct(macro definition, p proofState) {
	counted := macro.counted()
	none, more := identity(macro.arity), identity(macro.arity)
	p.left = append(p.left, more[:counted]...)
	if macro.blocks != nil && macro.blocks[0].at == 0 {
		f := macro.blocks[0].family
		copy(none, constants(f.start, macro.arity))
		copy(more, instantiate(f.step, p.left, macro.arity))
	} else {
		none[0] = zeroForm(macro.arity)
		more[0] = plusOne(more[0])
	}
	basis := p
	basis.base = true
	basis.requireRegs(instantiate(macro.regs, none, macro.arity), instantiate(macro.end, none, macro.arity), 1)
	p.regs = instantiate(macro.regs, more, macro.arity)
	p.goal = instantiate(macro.end, more, macro.arity)
	p.blocks = macro.blocks
	c.proof(macro.proof, p, 0)
}

func (c checker) proof(node any, p proofState, depth int) {
	record, ok := node.(map[string]any)
	if !ok || depth > 24 {
		format()
	}
	if _, hasSplit := record["split"]; hasSplit {
		if p.entry {
			format()
		}
		record = object(record, "split", "cases")
		t, size := p.readSplit(record["split"])
		cases := asArray(record["cases"], 257)
		if len(cases) > size {
			format()
		}
		if len(cases) < size {
			missing := witness(p.arity, 0)
			if t.kind != "compare" {
				missing[t.i] = strconv.Itoa(len(cases))
			} else if len(cases) == 1 {
				missing[t.j] = "1"
			}
			p.refuse("coverage", 1, [][]string{missing}, func(at point) bool { return t.side(at) >= len(cases) })
		}
		for branch, child := range cases {
			t.branch = branch
			local := p
			var basis []form
			basis, local.arity = t.basis(p.arity)
			local.at += "/" + strconv.Itoa(branch)
			local.regs = instantiate(p.regs, basis, local.arity)
			local.left = instantiate(p.left, basis, local.arity)
			local.goal = instantiate(p.goal, basis, local.arity)
			local.blocks = t.carry(p.blocks)
			local.route = append(p.route[:len(p.route):len(p.route)], t)
			c.proof(child, local, depth+1)
		}
		return
	}
	record = object(record, "steps", "target")
	c.leaf(record, p)
}

func (p proofState) readSplit(value any) (turn, int) {
	parts := asArray(value, 3)
	if len(parts) < 2 {
		format()
	}
	t := turn{kind: asString(parts[0]), i: smallNumber(parts[1], p.arity-1)}
	if t.kind == "level" {
		for _, b := range p.blocks {
			if b.at == t.i && len(parts) == 2 {
				t.last, t.family = 1, b.family
				return t, 2
			}
		}
		format()
	}
	if len(parts) != 3 {
		format()
	}
	switch t.kind {
	case "prefix":
		t.m = smallNumber(parts[2], 256)
		t.last = t.m
	case "mod":
		t.m = smallNumber(parts[2], 256)
		t.last = t.m - 1
		if t.m < 2 {
			format()
		}
	case "compare":
		t.j = smallNumber(parts[2], p.arity-1)
		t.last = 1
		if t.i == t.j {
			format()
		}
	default:
		format()
	}
	return t, t.last + 1
}

func (c checker) leaf(record map[string]any, p proofState) {
	actions := asArray(record["steps"], 2048)
	progress := false
	var counts []form
	p.regs = append([]form(nil), p.regs...)
	for i, action := range actions {
		step := i + 1
		if action == nil {
			c.primitive(&p, step)
			progress = true
			continue
		}
		args := asArray(action, 25)
		if len(args) == 0 {
			format()
		}
		available := len(c.macros)
		if p.macro >= 0 {
			available = p.macro
		}
		index, fits := macroIndex(args[0])
		if !fits || index >= available {
			p.refuse("dependency", step, plain(p.arity, 0), anywhere)
		}
		macro := c.macros[index]
		if len(args) != macro.arity+1 {
			format()
		}
		actual := arguments(args[1:], p.arity)
		p.requireLayers(macro.blocks, actual, step) // Macro call.
		p.requirePC(macro.pc, step)
		p.requireRegs(p.regs, instantiate(macro.regs, actual, p.arity), step)
		p.regs = instantiate(macro.end, actual, p.arity)
		if c.relay != nil && canAdvance(macro, actual) {
			c.relay.link(p.component, index)
		}
		counts = append(counts, actual[0])
		progress = progress || actual[0][0].Sign() > 0
	}
	step := len(actions) + 1
	if !p.entry && !progress {
		p.refuse("progress", step, plain(p.arity, 0), func(at point) bool {
			for _, count := range counts {
				if evaluate(count, at.values).Sign() != 0 {
					return false
				}
			}
			return true
		})
	}
	target := record["target"]
	if p.entry && len(c.shapes) == 0 {
		if _, rule := target.([]any); rule {
			c.rule(asArray(target, 26), p, step)
			return
		}
		if asString(target) != "halt" {
			format()
		}
		p.requirePC(halt, step)
		return
	}
	args := asArray(target, 25)
	if len(args) == 0 {
		format()
	}
	if p.macro >= 0 {
		macro := c.macros[p.macro]
		counted := macro.counted()
		if asString(args[0]) != "again" || len(args) != 1+macro.arity-counted {
			format()
		}
		actual := append(append([]form(nil), p.left...), arguments(args[1:], p.arity)...)
		others := macro.blocks
		if len(others) > 0 && others[0].at == 0 {
			others = others[1:]
		}
	p.requireLayers(others, actual, step) // Induction step (again).
		p.requirePC(macro.pc, step)
		p.requireRegs(p.regs, instantiate(macro.regs, actual, p.arity), step)
		p.requireRegs(p.goal, instantiate(macro.end, actual, p.arity), step)
		return
	}
	index := smallNumber(args[0], len(c.shapes)-1)
	shape := c.shapes[index]
	if len(args) != shape.arity+1 {
		format()
	}
	actual := arguments(args[1:], p.arity)
	p.requireLayers(shape.blocks, actual, step) // Shape.
	p.requirePC(shape.pc, step)
	p.requireRegs(p.regs, instantiate(shape.regs, actual, p.arity), step)
	if c.relay != nil {
		c.relay.link(p.component, len(c.macros)+index)
	}
}

// rule closes an entry that hands in one macro only: the start configuration
// must really reach its head with at least one turn to make.
func (c checker) rule(args []any, p proofState, step int) {
	if len(args) < 2 || asString(args[0]) != "rule" {
		format()
	}
	index, fits := macroIndex(args[1])
	if !fits || index >= len(c.macros) {
		p.refuse("dependency", step, nil)
	}
	macro := c.macros[index]
	if len(args) != macro.arity+2 {
		format()
	}
	actual := arguments(args[2:], 0)
	if actual[0][0].Sign() == 0 {
		p.refuse("progress", step, nil)
	}
	p.requireLayers(macro.blocks, actual, step) // Standalone rule.
	p.requirePC(macro.pc, step)
	p.requireRegs(p.regs, instantiate(macro.regs, actual, 0), step)
	if c.relay != nil {
		c.relay.link(p.component, index)
	}
}

func (c checker) primitive(p *proofState, step int) {
	if p.pc == halt {
		p.refuse("instruction", step, plain(p.arity, 0), anywhere)
	}
	op := c.m.code[p.pc]
	expr := p.regs[op.register]
	if op.add {
		p.regs[op.register] = plusOne(expr)
		p.pc = op.nonzero
	} else if expr[0].Sign() > 0 {
		value := append(form(nil), expr...)
		value[0] = new(big.Int).Sub(expr[0], one)
		p.regs[op.register] = value
		p.pc = op.nonzero
	} else {
		for i, coefficient := range expr[1:] {
			if coefficient.Sign() > 0 {
				p.refuse("branch", step, plain(p.arity, 0, i+1),
					func(at point) bool { return evaluate(expr, at.values).Sign() == 0 },
					func(at point) bool { return evaluate(expr, at.values).Sign() > 0 })
			}
		}
		p.pc = op.zero
	}
}
