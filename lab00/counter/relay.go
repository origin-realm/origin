package counter

import (
	"encoding/json"
	"strconv"
)

// CheckRelay independently checks a rule receipt and a proof that uses that
// rule, both for the same machine. It returns the proof's ordinary verdict on
// success. A refusal locates the broken premise without deciding whether the
// machine halts. As with Check, the caller is responsible for wall-time limits.
func CheckRelay(input []byte) (result []byte, err error) {
	stage := ""
	defer func() { reportRefusal(recover(), stage, &result, &err) }()
	document := readDocument(input)
	if root, ok := document.(map[string]any); ok && root["rule"] == nil {
		panic(decision{Code: "relay_missing_rule", At: "rule"})
	}
	root := object(document, "rule", "proof")
	return checkRelayDocuments(root["rule"], root["proof"], &stage, false, false)
}

func checkRelayDocuments(rule, proof any, stage *string, resident, feedback bool) ([]byte, error) {
	*stage = "rule"
	prior := checkCertificate(rule, nil, false)
	if prior.verdict != "rule" {
		panic(decision{Code: "relay_expected_rule"})
	}
	*stage = "proof"
	checked := checkCertificate(proof, &relayCheck{prior: prior, slot: -1, resident: resident}, feedback)
	return json.Marshal(decision{Accepted: true, Verdict: checked.verdict})
}

type relayCheck struct {
	prior    checkedCertificate
	slot     int
	edges    [][]int // macros, then shapes, then the entry
	resident bool
}

func (r *relayCheck) importSlot(value any, index int, families []*family) (definition, bool) {
	marker, ok := value.(map[string]any)
	if !ok {
		return definition{}, false
	}
	flag, isSlot := marker["prior_rule"]
	if !isSlot {
		return definition{}, false
	}
	at := "macro/" + strconv.Itoa(index)
	if flag != true || r.slot >= 0 {
		panic(decision{Code: "relay_slot", At: at})
	}
	object(value, optional(value, "families", "prior_rule")...)
	macro := r.prior.rule
	mapping, mapped := marker["families"]
	if mapped != (len(macro.blocks) > 0) {
		panic(decision{Code: "relay_family", At: at})
	}
	if mapped {
		if indices, ok := mapping.([]any); ok && len(indices) == len(macro.blocks) && len(families) > 0 {
			macro.blocks = append([]block(nil), macro.blocks...)
			from, to := map[*family]*family{}, map[*family]*family{}
			for i := range macro.blocks {
				original := macro.blocks[i].family
				target := families[smallNumber(indices[i], len(families)-1)]
				if !sameFamily(original, target) ||
					(from[original] != nil && from[original] != target) ||
					(to[target] != nil && to[target] != original) {
					panic(decision{Code: "relay_family", At: at})
				}
				from[original], to[target] = target, original
				macro.blocks[i].family = target
			}
		} else {
			panic(decision{Code: "relay_family", At: at})
		}
	}
	macro.proof = nil
	r.slot = index
	return macro, true
}

func sameFamily(a, b *family) bool {
	if len(a.start) != len(b.start) {
		return false
	}
	for i, n := range a.start {
		if n.Cmp(b.start[i]) != 0 {
			return false
		}
	}
	return sameAt(a.step, b.step, 0)
}

func sameRule(a, b definition) bool {
	if a.pc != b.pc || a.arity != b.arity || len(a.blocks) != len(b.blocks) ||
		!sameAt(a.regs, b.regs, 0) || !sameAt(a.end, b.end, 0) {
		return false
	}
	for i, block := range a.blocks {
		if block.at != b.blocks[i].at || !sameFamily(block.family, b.blocks[i].family) {
			return false
		}
	}
	return true
}

func (r *relayCheck) link(from, to int) {
	r.edges[from] = append(r.edges[from], to)
}

func (r *relayCheck) usesPrior(entry int) bool {
	seen := make([]bool, len(r.edges))
	var visit func(int) bool
	visit = func(node int) bool {
		if node == r.slot {
			return true
		}
		if seen[node] {
			return false
		}
		seen[node] = true
		for _, dependency := range r.edges[node] {
			if visit(dependency) {
				return true
			}
		}
		return false
	}
	return visit(entry)
}

// canAdvance is a cheap upper bound for the dependency graph. The actual
// witness is checked separately, with concrete parameters from the entry.
func canAdvance(macro definition, actual []form) bool {
	if len(macro.blocks) == 0 || macro.blocks[0].at != 0 {
		return !sameAt(actual[:1], []form{{zero}}, 0)
	}
	base := macro.blocks[0].family.start
	return !sameAt(actual[:len(base)], constants(base, 0), 0)
}
