package counter

import (
	"encoding/json"
	"math/big"
	"strings"
)

// ResidentVersion identifies the deterministic subset used for local replay.
const ResidentVersion = "counter-resident/v1"

const (
	residentBytes       = 16 << 10
	residentRelayFrame  = len(`{"rule":,"proof":}`)
	residentDepth       = 16
	residentNodes       = 128
	residentActions     = 256
	residentWitnessWork = 256
	residentWitnessBits = 64
)

type residentLimit string

func (r residentLimit) Error() string { return ResidentVersion + ": " + string(r) }
func (r residentLimit) Unwrap() error { return ErrUnfinished }

func residentReply(caught any, stage string, result *[]byte, err *error) {
	if limit, ok := caught.(residentLimit); ok {
		*result, _ = json.Marshal(struct {
			Accepted bool          `json:"accepted"`
			Code     string        `json:"code"`
			At       string        `json:"at,omitempty"`
			Limit    residentLimit `json:"limit"`
		}{Code: "resident_limit", At: stage, Limit: limit})
		*err = limit
		return
	}
	reportRefusal(caught, stage, result, err)
}

// CheckResident checks a certificate in the bounded affine subset. A document
// outside the subset is unfinished (errors.Is(err, ErrUnfinished)), not a
// rejected proof. On completion the result has Check's ordinary wire format.
func CheckResident(input []byte) ([]byte, error) { return checkResident(input, false) }

func checkResident(input []byte, feedback bool) (result []byte, err error) {
	defer func() { residentReply(recover(), "", &result, &err) }()
	if len(input) > residentBytes {
		panic(residentLimit("input_bytes"))
	}
	document := readDocumentDepth(input, residentDepth)
	budget := residentBudget{}
	budget.document(document)
	return json.Marshal(decision{Accepted: true, Verdict: checkCertificate(document, nil, feedback).verdict})
}

// CheckResidentRelay accepts two independent complete JSON values with a
// shared byte and syntax budget. It never splices user fragments into JSON.
func CheckResidentRelay(rule, proof []byte) ([]byte, error) {
	return checkResidentRelay(rule, proof, false)
}

func checkResidentRelay(rule, proof []byte, feedback bool) (result []byte, err error) {
	stage := ""
	defer func() { relayFeedbackReply(recover(), stage, feedback, &result, &err) }()
	// Count the ordinary envelope framing, without actually assembling it.
	available := residentBytes - residentRelayFrame
	if len(rule) > available || len(proof) > available-len(rule) {
		panic(residentLimit("input_bytes"))
	}
	budget := residentBudget{}
	stage = "rule"
	prior := readDocumentDepth(rule, residentDepth)
	budget.document(prior)
	stage = "proof"
	later := readDocumentDepth(proof, residentDepth)
	budget.document(later)
	return checkRelayDocuments(prior, later, &stage, true, feedback)
}

// With no groups there are no family expansions or point-search witnesses.
// A refusal uses at most two points, with coordinates 0 or 1 except for a
// missing split case: prefix can use 0..16 and mod can use 0..15.
// Input coefficients (at most eight parameters) are at most 16 bits. The
// initial induction substitution grows them by at most 9*2, and each of at
// most four splits by at most 9*16.
// A leaf takes at most 64 primitive increments or resets the forms from raw
// macro coefficients and arguments. The final induction substitution is at
// most nine products with raw coefficients. Thus all static arithmetic fits
// below 80 bits. Input size, JSON depth, definitions, proof nodes and actions
// also have independent bounds; concrete witness values are checked separately.
type residentBudget struct {
	nodes, actions int
}

func (b *residentBudget) document(value any) {
	root, ok := value.(map[string]any)
	if !ok {
		format()
	}
	if _, hasFamilies := root["families"]; hasFamilies {
		panic(residentLimit("families"))
	}
	if text, ok := root["machine"].(string); ok {
		if m, err := Parse(text); err == nil && (m.Instructions() > 12 || m.size > 8) {
			panic(residentLimit("machine_size"))
		}
	}
	b.definitions(root["macros"], 8)
	b.definitions(root["shapes"], 4)
	b.proof(root["entry"], 0)
	residentCoefficients(value)
}

func (b *residentBudget) definitions(value any, maxCount int) {
	list, _ := value.([]any)
	if len(list) > maxCount {
		panic(residentLimit("definitions"))
	}
	for _, item := range list {
		d, _ := item.(map[string]any)
		if _, hasGroups := d["groups"]; hasGroups {
			panic(residentLimit("families"))
		}
		if arity, ok := d["arity"].(json.Number); ok && aboveResidentInteger(string(arity), 8) {
			panic(residentLimit("arity"))
		}
		if proof, present := d["proof"]; present {
			b.proof(proof, 0)
		}
	}
}

func (b *residentBudget) proof(value any, depth int) {
	record, ok := value.(map[string]any)
	if !ok {
		return // The judge will report malformed nodes if reached.
	}
	b.nodes++
	if depth > 4 || b.nodes > residentNodes {
		panic(residentLimit("proof_nodes"))
	}
	if steps, ok := record["steps"].([]any); ok {
		b.actions += len(steps)
		if len(steps) > 64 || b.actions > residentActions {
			panic(residentLimit("proof_actions"))
		}
	}
	if split, ok := record["split"].([]any); ok && len(split) > 0 {
		kind, _ := split[0].(string)
		if kind == "level" {
			panic(residentLimit("families"))
		}
		if len(split) == 3 && (kind == "prefix" || kind == "mod") {
			if n, ok := split[2].(json.Number); ok && aboveResidentInteger(string(n), 16) {
				panic(residentLimit("split_width"))
			}
		}
		if cases, ok := record["cases"].([]any); ok {
			if len(cases) > 17 {
				panic(residentLimit("split_width"))
			}
			for _, branch := range cases {
				b.proof(branch, depth+1)
			}
		}
	}
}

func residentCoefficients(value any) {
	switch v := value.(type) {
	case map[string]any:
		// The only possible diagnostic here is "coefficients", so map
		// traversal order cannot affect the result.
		for _, child := range v {
			residentCoefficients(child)
		}
	case []any:
		for _, child := range v {
			residentCoefficients(child)
		}
	case string:
		for _, part := range strings.Split(v, ",") {
			if aboveResidentInteger(part, 65535) {
				panic(residentLimit("coefficients"))
			}
		}
	}
}

func aboveResidentInteger(text string, limit int) bool {
	n := 0
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return false
		}
		if n <= limit {
			n = n*10 + int(digit-'0')
		}
	}
	return n > limit
}

func residentEvaluate(expr form, values []*big.Int) *big.Int {
	sum := new(big.Int).Set(expr[0])
	var product big.Int
	for i, value := range values {
		coefficient := expr[i+1]
		if value.Sign() == 0 || coefficient.Sign() == 0 {
			continue
		}
		// The product has at least width-1 bits. Never allocate a
		// product known to exceed the limit; even a borderline multiply
		// or a carry in addition allocates at most one extra bit.
		if coefficient.BitLen()+value.BitLen() > residentWitnessBits+1 {
			panic(residentLimit("witness_bits"))
		}
		product.Mul(coefficient, value)
		if product.BitLen() > residentWitnessBits {
			panic(residentLimit("witness_bits"))
		}
		sum.Add(sum, &product)
		if sum.BitLen() > residentWitnessBits {
			panic(residentLimit("witness_bits"))
		}
	}
	return sum
}
