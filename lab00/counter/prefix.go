package counter

import "encoding/json"

// PrefixVersion identifies the machine-bound, bounded halting certificate format.
const PrefixVersion = "counter-prefix/v1"

const (
	prefixMacroLimit = 8
	prefixEntryLimit = 2048
	prefixStepLimit  = 5_000_000
)

// CheckProblemPrefix checks a complete halting certificate for the exact problem
// machine. Its subset permits literals and simple, unbranched macros; resource
// limits are unfinished, never halting or nonhalting judgments.
func CheckProblemPrefix(problem, body []byte) (result []byte, err error) {
	stage := "problem"
	defer func() { residentReply(recover(), stage, &result, &err) }()
	machine := problemMachine(problem)

	stage = "proof"
	if len(body) > residentBytes {
		panic(residentLimit("input_bytes"))
	}
	root := object(readDocumentDepth(body, residentDepth), "machine", "macros", "shapes", "entry")
	if asString(root["machine"]) != machine {
		panic(decision{Code: "problem_machine", At: "machine"})
	}
	asArray(root["shapes"], 0)
	entry := object(root["entry"], "steps", "target")
	if asString(entry["target"]) != "halt" {
		panic(decision{Code: "problem_expected_halt", At: "entry"})
	}
	actions := prefixList(entry["steps"], prefixEntryLimit, "entry_actions")
	macros := prefixMacros(prefixList(root["macros"], prefixMacroLimit, "definitions"))
	checkPrefixSteps(actions, macros)

	checked := checkCertificate(root, nil, false)
	if checked.verdict != "halts" {
		panic(decision{Code: "problem_expected_halt", At: "entry"})
	}
	return json.Marshal(decision{Accepted: true, Verdict: checked.verdict})
}

func prefixList(value any, maximum int, limit residentLimit) []any {
	list, ok := value.([]any)
	if !ok {
		format()
	}
	if len(list) > maximum {
		panic(limit)
	}
	return list
}

type prefixMacro struct {
	arity int
	steps uint64
}

func prefixMacros(raw []any) []prefixMacro {
	macros := make([]prefixMacro, len(raw))
	var budget residentBudget
	for i, value := range raw {
		macro := object(value, "pc", "arity", "regs", "end", "proof")
		leaf := object(macro["proof"], "steps", "target")
		// Keep the resident bounds for definitions but not its entry budget.
		budget.definitions(raw[i:i+1], 1)
		residentCoefficients(macro)
		arity := smallNumber(macro["arity"], 8)
		steps := asArray(leaf["steps"], 64)
		if arity == 0 || len(steps) == 0 {
			format()
		}
		for _, step := range steps {
			if step != nil {
				format()
			}
		}
		target := asArray(leaf["target"], arity)
		if len(target) != arity || asString(target[0]) != "again" {
			format()
		}
		macros[i] = prefixMacro{arity: arity, steps: uint64(len(steps))}
	}
	return macros
}

func checkPrefixSteps(actions []any, macros []prefixMacro) {
	remaining := uint64(prefixStepLimit)
	for i, action := range actions {
		if action == nil {
			if remaining == 0 {
				panic(residentLimit("original_steps"))
			}
			remaining--
			continue
		}
		args := asArray(action, 9)
		if len(args) < 2 {
			format()
		}
		index, ok := macroIndex(args[0])
		if !ok || index >= len(macros) {
			panic(decision{Code: "dependency", At: "entry", Step: i + 1})
		}
		macro := macros[index]
		if len(args) != macro.arity+1 {
			format()
		}
		var count uint64
		for j, arg := range args[1:] {
			constant := parseForm(arg, 0)[0]
			if constant.BitLen() > residentWitnessBits {
				panic(residentLimit("witness_bits"))
			}
			if j == 0 {
				count = constant.Uint64()
			}
		}
		// The macro's leaf has a known, positive number of primitive steps.
		// Bound the count before multiplying, even when it fits in a uint64.
		if count > remaining/macro.steps {
			panic(residentLimit("original_steps"))
		}
		remaining -= count * macro.steps
	}
}
