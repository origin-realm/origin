package counter

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

const maxInput = 1 << 20

// ErrRejected prevents a refusal being treated as a valid result by ledger
// replay, while result still carries a deterministic diagnostic for clients.
var ErrRejected = errors.New("counter certificate rejected")

type decision struct {
	Accepted bool       `json:"accepted"`
	Verdict  string     `json:"verdict,omitempty"`
	Code     string     `json:"code,omitempty"`
	At       string     `json:"at,omitempty"`
	Step     int        `json:"step,omitempty"`
	Witness  [][]string `json:"witness,omitempty"`
}

// Check is deterministic. A rejected proof produces diagnostic JSON.
func Check(input []byte) (result []byte, err error) {
	defer func() { reportRefusal(recover(), "", &result, &err) }()
	return json.Marshal(decision{Accepted: true, Verdict: checkCertificate(readDocument(input), nil, false).verdict})
}

func reportRefusal(caught any, stage string, result *[]byte, err *error) {
	if caught == nil {
		return
	}
	if width, ok := caught.(widthFeedback); ok {
		*result, *err = json.Marshal(width)
		if *err == nil {
			*err = ErrRejected
		}
		return
	}
	refusal, ok := caught.(decision)
	if !ok {
		panic(caught)
	}
	if stage != "" {
		if refusal.At == "" {
			refusal.At = stage
		} else {
			refusal.At = stage + "/" + refusal.At
		}
	}
	*result, *err = json.Marshal(refusal)
	if *err == nil {
		*err = ErrRejected
	}
}

func readDocument(input []byte) any { return readDocumentDepth(input, 64) }

func readDocumentDepth(input []byte, maxDepth int) any {
	if len(input) > maxInput || !utf8.Valid(input) {
		format()
	}
	d := json.NewDecoder(bytes.NewReader(input))
	d.UseNumber()
	document := readValueDepth(d, 0, maxDepth)
	if _, err := d.Token(); err != io.EOF {
		format()
	}
	return document
}

type checkedCertificate struct {
	verdict, machine string
	rule             definition
	ruleIndex        int
	macros           []definition
}

func checkCertificate(document any, relay *relayCheck, feedback bool) checkedCertificate {
	root := object(document, optional(document, "families", "machine", "macros", "shapes", "entry")...)
	machine := asString(root["machine"])
	m, err := Parse(machine)
	if err != nil {
		panic(decision{Code: "machine"})
	}
	c := checker{m: m, relay: relay, feedback: feedback}
	if relay != nil && machine != relay.prior.machine {
		panic(decision{Code: "relay_machine", At: "machine"})
	}
	if value, ok := root["families"]; ok {
		c.families = readFamilies(value)
	}
	c.loadMacros(root["macros"])
	for _, v := range asArray(root["shapes"], 256) {
		c.shapes = append(c.shapes, c.definition(v, false))
	}
	entry := len(c.macros) + len(c.shapes)
	if relay != nil {
		if relay.slot < 0 {
			panic(decision{Code: "relay_missing_slot", At: "macros"})
		}
		relay.edges = make([][]int, entry+1)
	}
	c.proveMacros()
	for i, shape := range c.shapes {
		c.proof(shape.proof, proofState{
			pc: shape.pc, regs: instantiate(shape.regs, identity(shape.arity), shape.arity), arity: shape.arity,
			at: "shape/" + strconv.Itoa(i), macro: -1, scope: shape.scope(), blocks: shape.blocks, component: len(c.macros) + i,
		}, 0)
	}
	start := proofState{macro: -1, at: "entry", entry: true, component: entry}
	for i := 0; i < m.size; i++ {
		start.regs = append(start.regs, zeroForm(0))
	}
	c.proof(root["entry"], start, 0)
	checked := checkedCertificate{machine: machine, verdict: "nonhalts"}
	if len(c.shapes) == 0 {
		checked.verdict = "halts"
		if target, ok := root["entry"].(map[string]any)["target"].([]any); ok {
			index, _ := macroIndex(target[1]) // The entry proof has checked the target.
			checked.verdict = "rule"
			checked.rule, checked.ruleIndex, checked.macros = c.macros[index], index, c.macros
			if relay != nil && index == relay.slot {
				panic(decision{Code: "relay_same_rule", At: "entry"})
			}
		}
	}
	if relay != nil {
		if !relay.usesPrior(entry) {
			panic(decision{Code: "relay_unused", At: "entry"})
		}
		if !c.witnessesPrior(root["entry"]) {
			witnessNotFound()
		}
	}
	return checked
}

func (c *checker) loadMacros(input any) {
	for i, v := range asArray(input, 256) {
		if c.relay != nil {
			if macro, imported := c.relay.importSlot(v, i, c.families); imported {
				c.macros = append(c.macros, macro)
				continue
			}
		}
		macro := c.definition(v, true)
		if c.relay != nil && sameRule(macro, c.relay.prior.rule) {
			panic(decision{Code: "relay_inline", At: "macro/" + strconv.Itoa(i)})
		}
		c.macros = append(c.macros, macro)
	}
}

func (c checker) proveMacros() {
	for i, macro := range c.macros {
		if c.relay != nil && i == c.relay.slot {
			continue // Its full certificate has already been checked.
		}
		p := proofState{pc: macro.pc, arity: macro.arity, at: "macro/" + strconv.Itoa(i), macro: i, scope: macro.scope(), component: i}
		c.induct(macro, p)
	}
}

func format() { panic(decision{Code: "format"}) }

func readValue(d *json.Decoder, depth int) any { return readValueDepth(d, depth, 64) }

func readValueDepth(d *json.Decoder, depth, maxDepth int) any {
	token, err := d.Token()
	if err != nil {
		format()
	}
	if depth > maxDepth {
		if maxDepth != 64 {
			panic(residentLimit("json_depth"))
		}
		format()
	}
	switch token {
	case json.Delim('{'):
		value := map[string]any{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				format()
			}
			name := asString(key)
			if _, exists := value[name]; exists {
				format()
			}
			value[name] = readValueDepth(d, depth+1, maxDepth)
		}
		close, err := d.Token()
		if err != nil || close != json.Delim('}') {
			format()
		}
		return value
	case json.Delim('['):
		value := []any{}
		for d.More() {
			value = append(value, readValueDepth(d, depth+1, maxDepth))
		}
		close, err := d.Token()
		if err != nil || close != json.Delim(']') {
			format()
		}
		return value
	default:
		return token
	}
}

func object(value any, fields ...string) map[string]any {
	m, ok := value.(map[string]any)
	if !ok || len(m) != len(fields) {
		format()
	}
	for _, field := range fields {
		if _, ok := m[field]; !ok {
			format()
		}
	}
	return m
}

// optional adds one more allowed field when the object carries it.
func optional(value any, field string, fields ...string) []string {
	if m, ok := value.(map[string]any); ok {
		if _, present := m[field]; present {
			return append(fields, field)
		}
	}
	return fields
}

func asString(value any) string {
	s, ok := value.(string)
	if !ok {
		format()
	}
	return s
}

func asArray(value any, maxLen int) []any {
	list, ok := value.([]any)
	if !ok || len(list) > maxLen {
		format()
	}
	return list
}

func smallNumber(value any, maxValue int) int {
	text, ok := value.(json.Number)
	if !ok {
		format()
	}
	number, err := strconv.Atoi(string(text))
	if err != nil || number < 0 || number > maxValue || strconv.Itoa(number) != string(text) {
		format()
	}
	return number
}

func macroIndex(value any) (int, bool) {
	text, ok := value.(json.Number)
	if !ok {
		format()
	}
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			format()
		}
	}
	number, err := strconv.Atoi(string(text))
	return number, err == nil
}
