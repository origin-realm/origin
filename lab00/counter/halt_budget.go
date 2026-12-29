package counter

import (
	"encoding/json"
	"math/bits"
	"strconv"
	"strings"
)

// Experimental limits, deliberately separate from the registered contracts.
const (
	haltBudgetBytes       = 256 << 10
	haltBudgetTokens      = 64 << 10
	haltBudgetNodes       = 4096
	haltBudgetSplitDepth  = 4
	haltBudgetActions     = 16 << 10
	haltBudgetLeafActions = 64
	haltBudgetCalls       = 8 << 10
	haltBudgetEntry       = 2048
	haltBudgetCheckWork   = 64 << 20
	haltBudgetRefusalWork = 256 << 20
	haltBudgetValueBits   = 1536
)

type haltBudget struct {
	Tokens, Nodes, Actions, Calls, EntryActions uint64
	CheckWork, RefusalWork, ValueBits           uint64
}

// meterBudgetedHalt reads and meters a complete certificate without running
// the checker. A successful meter result does not imply a valid certificate.
func meterBudgetedHalt(problem, body []byte) (budget haltBudget, err error) {
	defer func() {
		var ignored []byte
		residentReply(recover(), "", &ignored, &err)
	}()
	_, budget = budgetedHaltDocument(problemMachine(problem), body)
	return budget, nil
}

// checkBudgetedHalt is local and unregistered. The original decoded tree,
// without amendment or normalization, is the only evidence checked.
func checkBudgetedHalt(problem, body []byte) (result []byte, err error) {
	stage := "problem"
	defer func() { residentReply(recover(), stage, &result, &err) }()
	machine := problemMachine(problem)
	stage = "proof"
	document, _ := budgetedHaltDocument(machine, body)
	checked := checkCertificate(document, nil, false)
	if checked.verdict != "halts" {
		panic(decision{Code: "problem_expected_halt"})
	}
	return json.Marshal(decision{Accepted: true, Verdict: checked.verdict})
}

type haltBudgetFamily struct {
	width               uint64
	startBits, stepBits uint64
	foldedCharged       bool
}

type haltBudgetMacro struct {
	arity, family int
	proof         any
}

type haltMeter struct {
	haltBudget
	registers uint64
	families  []haltBudgetFamily
	macros    []haltBudgetMacro
}

func budgetedHaltDocument(machine string, body []byte) (any, haltBudget) {
	if len(body) > haltBudgetBytes {
		panic(residentLimit("input_bytes"))
	}
	doc := readDocumentDepth(body, residentDepth)
	meter := haltMeter{}
	meter.tokens(doc)
	root := object(doc, optional(doc, "families", "machine", "macros", "shapes", "entry")...)
	if asString(root["machine"]) != machine {
		panic(decision{Code: "problem_machine", At: "machine"})
	}
	asArray(root["shapes"], 0)
	m, err := Parse(machine)
	if err != nil {
		panic(decision{Code: "machine"})
	}
	meter.registers = uint64(m.size)
	if raw, present := root["families"]; present {
		meter.readFamilies(raw)
	}
	for _, raw := range haltBudgetList(root["macros"], 256, "definitions") {
		meter.readMacro(raw, m)
	}
	for i, macro := range meter.macros {
		arity := uint64(macro.arity)
		meter.checkWork((5*meter.registers+4*arity+1)*(arity+1)*(arity+1), meter.macroBits(macro, 0), true)
		depth, calls := meter.proof(macro.proof, i, 0)
		meter.refusal(macro, depth, calls)
	}
	haltSpend(&meter.Nodes, haltBudgetNodes, 1, "proof_nodes")
	entry := object(root["entry"], "steps", "target")
	if asString(entry["target"]) != "halt" {
		panic(decision{Code: "problem_expected_halt", At: "entry"})
	}
	meter.leaf(entry, -1, 0, 86)
	return doc, meter.haltBudget
}

func haltSpend(total *uint64, cap, amount uint64, limit residentLimit) {
	if *total > cap || amount > cap-*total {
		panic(limit)
	}
	*total += amount
}

func (b *haltMeter) tokens(v any) {
	// A container is one value and each object key is a separate token.
	haltSpend(&b.Tokens, haltBudgetTokens, 1, "budget_tokens")
	switch v := v.(type) {
	case map[string]any:
		haltSpend(&b.Tokens, haltBudgetTokens, uint64(len(v)), "budget_tokens")
		for _, child := range v {
			b.tokens(child)
		}
	case []any:
		for _, child := range v {
			b.tokens(child)
		}
	}
}

func haltBudgetList(value any, maximum int, limit residentLimit) []any {
	list, ok := value.([]any)
	if !ok {
		format()
	}
	if len(list) > maximum {
		panic(limit)
	}
	return list
}

func haltUnsigned(text string, maximum uint64, limit residentLimit) uint64 {
	if text == "" || len(text) > 1 && text[0] == '0' {
		format()
	}
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			format()
		}
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil || value > maximum {
		panic(limit)
	}
	return value
}

func haltForm(value any, arity int, exact, concrete bool) uint64 {
	parts := strings.SplitN(asString(value), ",", arity+2)
	if len(parts) > arity+1 || exact && len(parts) != arity+1 {
		format()
	}
	if concrete {
		// The entry has arity zero and therefore exactly one component.
		return haltUnsigned(parts[0], ^uint64(0), "witness_bits")
	}
	var sum uint64
	for _, part := range parts {
		sum += haltUnsigned(part, 65535, "coefficients")
	}
	return sum
}

func (b *haltMeter) readFamilies(raw any) {
	list := haltBudgetList(raw, 64, "families")
	if len(list) == 0 {
		format()
	}
	for _, value := range list {
		record := object(value, "start", "step")
		starts := asArray(record["start"], 8)
		steps := asArray(record["step"], len(starts))
		if len(starts) == 0 || len(starts) != len(steps) {
			format()
		}
		var start, step uint64 = 1, 1
		for i, raw := range starts {
			number, ok := raw.(json.Number)
			if !ok {
				format()
			}
			n := haltUnsigned(string(number), 65535, "coefficients")
			if i == 0 && n != 0 {
				format()
			}
			start = max(start, n)
			step = max(step, haltForm(steps[i], len(starts), true, false))
		}
		b.families = append(b.families, haltBudgetFamily{
			width: uint64(len(starts)), startBits: uint64(bits.Len64(start)), stepBits: uint64(bits.Len64(step - 1)),
		})
	}
}

func (b *haltMeter) readMacro(raw any, machine Machine) {
	record := object(raw, optional(raw, "groups", "pc", "arity", "regs", "end", "proof")...)
	pc, ok := address(asString(record["pc"]), machine.Instructions())
	arity := smallNumber(record["arity"], 24)
	if arity > 8 {
		panic(residentLimit("arity"))
	}
	if !ok || pc == halt || arity == 0 {
		format()
	}
	macro := haltBudgetMacro{arity: arity, family: -1, proof: record["proof"]}
	if raw, present := record["groups"]; present {
		groups := asArray(raw, 1)
		if len(groups) != 1 {
			format()
		}
		block := asArray(groups[0], 2)
		if len(block) != 2 || smallNumber(block[0], arity-1) != 0 {
			format()
		}
		macro.family = smallNumber(block[1], len(b.families)-1)
		if int(b.families[macro.family].width) > arity {
			format()
		}
	}
	for _, field := range []string{"regs", "end"} {
		frame := asArray(record[field], int(b.registers))
		if len(frame) != int(b.registers) {
			format()
		}
		for _, v := range frame {
			haltForm(v, arity, true, false)
		}
	}
	b.macros = append(b.macros, macro)
}

func (b *haltMeter) macroBits(m haltBudgetMacro, depth uint64) uint64 {
	// All raw affine forms have at most nine 16-bit components. Induction
	// and each branch can scale the row sum by the largest basis row sum.
	// A local call resets forms from raw coefficients; again can substitute
	// the transformed leading block. The last two bits cover primitive adds.
	basis := uint64(5) // mod 16 has the largest non-family row sum (<32).
	if m.family >= 0 {
		family := b.families[m.family]
		basis = max(basis, family.startBits, family.stepBits)
	}
	return 42 + (depth+1)*basis
}

// proof walks syntax and charges every branch. It does not carry register
// values, branch predicates, or the meaning of any program instruction.
func (b *haltMeter) proof(value any, i int, depth uint64) (maxDepth, maxCalls uint64) {
	haltSpend(&b.Nodes, haltBudgetNodes, 1, "proof_nodes")
	if depth > haltBudgetSplitDepth {
		panic(residentLimit("proof_nodes"))
	}
	node, ok := value.(map[string]any)
	if !ok {
		format()
	}
	macro := b.macros[i]
	if split, splitNode := node["split"]; splitNode {
		object(node, "split", "cases")
		size := haltSplitSize(split, macro)
		cases := asArray(node["cases"], size)
		if len(cases) != size {
			panic(decision{Code: "coverage"})
		}
		arity := uint64(macro.arity)
		b.checkWork(uint64(size)*(2*b.registers+4*arity+1)*(arity+1)*(arity+1), b.macroBits(macro, depth+1), true)
		for _, child := range cases {
			d, calls := b.proof(child, i, depth+1)
			maxDepth, maxCalls = max(maxDepth, d), max(maxCalls, calls)
		}
		return maxDepth, maxCalls
	}
	return depth, b.leaf(object(node, "steps", "target"), i, macro.arity, b.macroBits(macro, depth))
}

func haltSplitSize(raw any, macro haltBudgetMacro) int {
	parts := asArray(raw, 3)
	if len(parts) < 2 {
		format()
	}
	kind := asString(parts[0])
	i := smallNumber(parts[1], macro.arity-1)
	if kind == "level" {
		if len(parts) != 2 || macro.family < 0 || i != 0 {
			format()
		}
		return 2
	}
	if len(parts) != 3 {
		format()
	}
	switch kind {
	case "prefix", "mod":
		width := smallNumber(parts[2], 256)
		if width > 16 {
			panic(residentLimit("split_width"))
		}
		if kind == "prefix" {
			return width + 1
		}
		if width >= 2 {
			return width
		}
	case "compare":
		if smallNumber(parts[2], macro.arity-1) != i {
			return 2
		}
	}
	format()
	return 0
}

func (b *haltMeter) leaf(node map[string]any, macro, arity int, valueBits uint64) uint64 {
	maximum, available := haltBudgetLeafActions, macro
	if macro < 0 {
		maximum, available = haltBudgetEntry, len(b.macros)
	}
	steps := haltBudgetList(node["steps"], maximum, "proof_actions")
	haltSpend(&b.Actions, haltBudgetActions, uint64(len(steps)), "proof_actions")
	if macro < 0 {
		b.EntryActions = uint64(len(steps))
	}
	n := uint64(arity + 1)
	var calls uint64
	for _, step := range steps {
		if step == nil {
			b.checkWork(n, valueBits, false)
			continue
		}
		args := asArray(step, 9)
		if len(args) == 0 {
			format()
		}
		i, fits := macroIndex(args[0])
		if !fits || i >= available {
			panic(decision{Code: "dependency"})
		}
		callee := b.macros[i]
		if len(args) != callee.arity+1 || macro >= 0 && callee.family >= 0 {
			format()
		}
		for _, arg := range args[1:] {
			haltForm(arg, arity, macro < 0, macro < 0)
		}
		haltSpend(&b.Calls, haltBudgetCalls, 1, "budget_calls")
		calls++
		b.checkWork((3*b.registers+1)*uint64(callee.arity+1)*n, valueBits, true)
		if callee.family >= 0 {
			b.entryLayers(callee.family)
		}
	}
	if macro < 0 {
		b.checkWork(n, valueBits, false)
		return calls
	}
	m := b.macros[macro]
	counted := 1
	if m.family >= 0 {
		counted = int(b.families[m.family].width)
	}
	target := asArray(node["target"], 9)
	if len(target) != m.arity-counted+1 || asString(target[0]) != "again" {
		format()
	}
	for _, arg := range target[1:] {
		haltForm(arg, arity, false, false)
	}
	b.checkWork((3*b.registers+1)*n*n, valueBits, true)
	return calls
}

func (b *haltMeter) entryLayers(index int) {
	f := &b.families[index]
	// Only entry can test group membership. The old kernel still compares
	// every layer on each call, but builds the folded list once per family.
	width := uint64(tooBig.BitLen()) + f.stepBits + 1
	b.checkWork((maxLayer+1)*f.width, width, false)
	if !f.foldedCharged {
		b.checkWork(maxLayer*f.width*(f.width+1), width, true)
		f.foldedCharged = true
	}
}

func (b *haltMeter) refusal(macro haltBudgetMacro, depth, calls uint64) {
	if macro.family < 0 {
		return // Plain witnesses have no point search.
	}
	f := b.families[macro.family]
	// Exact, not folded, layers supply point values. S*M^t bounds layer t
	// (S: largest start coordinate, M: largest affine row sum, both >=1).
	exactBits := f.startBits + maxTotal*f.stepBits
	pointBits := max(uint64(7), exactBits) + 1
	slots := uint64(macro.arity + 1)
	var cost uint64
	haltWork(&cost, haltBudgetRefusalWork, maxTotal*f.width*(f.width+1), exactBits, true, "budget_refusal")
	// The first refusal stops all checking. Budget for two searches, each
	// visiting up to maxPoints. A predicate can evaluate every leaf call
	// count or both complete register frames; the induction base can also fail.
	haltWork(&cost, haltBudgetRefusalWork, 2*maxPoints*max(2*b.registers, calls)*slots,
		pointBits+b.macroBits(macro, depth), true, "budget_refusal")
	haltWork(&cost, haltBudgetRefusalWork, 2*maxPoints*(depth+1)*4*slots,
		pointBits, false, "budget_refusal")
	b.RefusalWork = max(b.RefusalWork, cost)
	b.ValueBits = max(b.ValueBits, pointBits+b.macroBits(macro, depth))
}

func (b *haltMeter) checkWork(units, valueBits uint64, product bool) {
	haltWork(&b.CheckWork, haltBudgetCheckWork, units, valueBits, product, "budget_work")
	b.ValueBits = max(b.ValueBits, valueBits)
}

func haltWork(total *uint64, cap, units, valueBits uint64, product bool, limit residentLimit) {
	if valueBits > haltBudgetValueBits {
		panic(residentLimit("budget_value_bits"))
	}
	limbs := max(uint64(1), (valueBits+63)/64)
	scale := limbs
	if product {
		scale *= limbs
	}
	if *total > cap || units > (cap-*total)/scale {
		panic(limit)
	}
	*total += units * scale
}
