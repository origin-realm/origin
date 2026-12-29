package counter

// RuleInspection contains counts of literal null steps in unbranched proof
// leaves, not execution lengths. Each macro position corresponds to its
// index in the submitted body. Nil means there is no pure primitive count.
type RuleInspection struct {
	EntryPrimitives *int   `json:"entryPrimitives"`
	MacroPrimitives []*int `json:"macroPrimitives"`
}

// InspectRule projects a raw rule body that the host already verified with
// the same resident checker version. The host must supply those exact
// bytes. Inspection does not replay, prove, or issue a verdict.
func InspectRule(body []byte) (result RuleInspection, err error) {
	defer func() {
		switch caught := recover().(type) {
		case nil:
		case residentLimit:
			result, err = RuleInspection{}, caught
		case decision:
			result, err = RuleInspection{}, ErrRejected
		default:
			panic(caught)
		}
	}()
	if len(body) > residentBytes {
		return RuleInspection{}, residentLimit("input_bytes")
	}
	document := readDocumentDepth(body, residentDepth)
	budget := residentBudget{}
	budget.document(document)
	root := object(document, "machine", "macros", "shapes", "entry")
	machine, parseErr := Parse(asString(root["machine"]))
	if parseErr != nil {
		format()
	}
	asArray(root["shapes"], 0) // A native rule cannot carry terminal shapes.
	definitions := asArray(root["macros"], 8)
	syntax := checker{m: machine}
	macros := make([]definition, len(definitions))
	for index, raw := range definitions {
		macros[index] = syntax.definition(raw, true)
	}

	entry := object(root["entry"], "steps", "target")
	target := asArray(entry["target"], 10)
	if len(target) < 2 || asString(target[0]) != "rule" {
		format()
	}
	index, ok := macroIndex(target[1])
	if !ok || index >= len(macros) || len(target) != macros[index].arity+2 {
		format()
	}

	result.EntryPrimitives = inspectRulePrimitives(entry["steps"])
	result.MacroPrimitives = make([]*int, len(macros))
	for i, macro := range macros {
		result.MacroPrimitives[i] = inspectRuleMacro(macro.proof)
	}
	return result, nil
}

func inspectRuleMacro(node any) *int {
	proof, ok := node.(map[string]any)
	if !ok {
		format()
	}
	if _, split := proof["split"]; split {
		branch := object(proof, "split", "cases")
		asArray(branch["split"], 3)
		asArray(branch["cases"], residentNodes)
		return nil // A split is deliberately not projected or totalled.
	}
	leaf := object(proof, "steps", "target")
	target := asArray(leaf["target"], 8)
	if len(target) == 0 || asString(target[0]) != "again" {
		format()
	}
	return inspectRulePrimitives(leaf["steps"])
}

func inspectRulePrimitives(value any) *int {
	steps := asArray(value, residentActions)
	pure := true
	for _, step := range steps {
		if step != nil {
			asArray(step, 9) // Macro calls are opaque; their work is not counted.
			pure = false
		}
	}
	if !pure {
		return nil
	}
	count := len(steps)
	return &count
}
