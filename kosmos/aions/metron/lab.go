package metron

// This file owns the exact synthetic instrument: the finite causal family,
// exact rational values, per-researcher sample state and the bounded report
// schema. No floating point is used on any authoritative path.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Case is one hidden member of the declared thirty-member family.
type Case struct {
	Direction string `json:"direction"`
	A         int64  `json:"a"`
	B         int64  `json:"b"`
}

// Direction names the two structural equations.
const (
	XtoY = "X_to_Y"
	YtoX = "Y_to_X"
)

// Valid reports membership in the declared finite family.
func (c Case) Valid() bool {
	if c.Direction != XtoY && c.Direction != YtoX {
		return false
	}
	if c.A < 1 || c.A > 3 {
		return false
	}
	return c.B >= -2 && c.B <= 2
}

// ParseCase reads "X_to_Y,2,-1" or a JSON object.
func ParseCase(text string) (Case, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "{") {
		var c Case
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&c); err != nil {
			return Case{}, fmt.Errorf("metron: case JSON: %w", err)
		}
		if err := requireJSONEOF(decoder); err != nil {
			return Case{}, fmt.Errorf("metron: case JSON: %w", err)
		}
		if !c.Valid() {
			return Case{}, fmt.Errorf("metron: case is outside the declared family")
		}
		return c, nil
	}
	parts := strings.Split(text, ",")
	if len(parts) != 3 {
		return Case{}, fmt.Errorf("metron: case must be DIRECTION,A,B")
	}
	a, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	if err != nil {
		return Case{}, fmt.Errorf("metron: case a: %w", err)
	}
	b, err := strconv.ParseInt(strings.TrimSpace(parts[2]), 10, 64)
	if err != nil {
		return Case{}, fmt.Errorf("metron: case b: %w", err)
	}
	c := Case{Direction: strings.TrimSpace(parts[0]), A: a, B: b}
	if !c.Valid() {
		return Case{}, fmt.Errorf("metron: case is outside the declared family")
	}
	return c, nil
}

// Rat is one exact reduced rational with a positive denominator.
type Rat struct {
	N int64 `json:"n"`
	D int64 `json:"d"`
}

// NewRat normalizes n/d. A zero denominator refuses.
func NewRat(n, d int64) (Rat, error) {
	if d == 0 {
		return Rat{}, fmt.Errorf("metron: zero denominator")
	}
	if d < 0 {
		n, d = -n, -d
	}
	a, b := n, d
	if a < 0 {
		a = -a
	}
	for b != 0 {
		a, b = b, a%b
	}
	if a == 0 {
		a = 1
	}
	return Rat{N: n / a, D: d / a}, nil
}

func mustRat(n, d int64) Rat {
	r, err := NewRat(n, d)
	if err != nil {
		panic(err)
	}
	return r
}

// String renders the one accepted exact form.
func (r Rat) String() string { return fmt.Sprintf("%d/%d", r.N, r.D) }

// ParseRat reads "n/d" and refuses unreduced or negative-denominator forms.
func ParseRat(text string) (Rat, error) {
	parts := strings.Split(text, "/")
	if len(parts) != 2 {
		return Rat{}, fmt.Errorf("metron: %q is not n/d", text)
	}
	n, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return Rat{}, fmt.Errorf("metron: %q numerator: %w", text, err)
	}
	d, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return Rat{}, fmt.Errorf("metron: %q denominator: %w", text, err)
	}
	r, err := NewRat(n, d)
	if err != nil {
		return Rat{}, err
	}
	if r.String() != text {
		return Rat{}, fmt.Errorf("metron: %q is not the reduced exact form", text)
	}
	return r, nil
}

// Calibration is one authored passive record delivered to a researcher.
type Calibration struct {
	SampleID string `json:"sample_id"`
	U        int64  `json:"u"`
	X        string `json:"x"`
	Y        string `json:"y"`
}

// Measurement is one committed assay result.
type Measurement struct {
	SampleID string `json:"sample_id"`
	Variable string `json:"variable"`
	Value    int64  `json:"value"`
	X        string `json:"x"`
	Y        string `json:"y"`
	At       uint64 `json:"at"`
}

// Lab is one researcher's private sample and evidence state.
type Lab struct {
	Calibration  []Calibration   `json:"calibration"`
	Cartridges   int64           `json:"cartridges"`
	Credits      int64           `json:"credits"`
	SampleSerial int64           `json:"sample_serial"`
	Ready        bool            `json:"ready"`
	ActiveSample string          `json:"active_sample"`
	U            int64           `json:"u"`
	Measurements []Measurement   `json:"measurements"`
	Report       json.RawMessage `json:"report"`
	ReportRaw    string          `json:"report_raw,omitempty"`
}

// InitialLab is the authored starting state for one researcher body.
func InitialLab(c Case) Lab {
	return Lab{
		Calibration: []Calibration{
			{SampleID: "baseline-0", U: 0, X: mustRat(0, 1).String(), Y: mustRat(c.B, 1).String()},
			{SampleID: "baseline-1", U: 1, X: mustRat(1, 1).String(), Y: mustRat(c.A+c.B, 1).String()},
		},
		Cartridges:   2,
		Credits:      2,
		SampleSerial: 0,
		Ready:        false,
		ActiveSample: "",
		U:            1,
		Measurements: []Measurement{},
		Report:       nil,
	}
}

// LabJSON renders the exact authored default string.
func LabJSON(c Case) string {
	raw, err := json.Marshal(InitialLab(c))
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// CaseJSON renders the hidden case component.
func CaseJSON(c Case) string {
	raw, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// DecodeLab reads one subject lab value.
func DecodeLab(text string) (Lab, error) {
	var lab Lab
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&lab); err != nil {
		return Lab{}, fmt.Errorf("metron: lab state: %w", err)
	}
	if err := requireJSONEOF(decoder); err != nil {
		return Lab{}, fmt.Errorf("metron: lab state: %w", err)
	}
	if len(lab.Report) == 0 || string(lab.Report) == "null" {
		lab.Report = nil
	}
	return lab, nil
}

// EncodeLab renders one lab value deterministically.
func EncodeLab(lab Lab) (string, error) {
	raw, err := json.Marshal(lab)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// Measure computes the exact pair for one intervention on a prepared U=1
// sample. It replaces only the named equation and preserves the other.
func Measure(c Case, variable string, value int64) (Rat, Rat, error) {
	if !c.Valid() {
		return Rat{}, Rat{}, fmt.Errorf("metron: hidden case is invalid")
	}
	switch variable {
	case "X":
		if value < 0 || value > 2 {
			return Rat{}, Rat{}, fmt.Errorf("metron: X probe outside {0,1,2}")
		}
		if c.Direction == XtoY {
			return mustRat(value, 1), mustRat(c.A*value+c.B, 1), nil
		}
		return mustRat(value, 1), mustRat(c.A+c.B, 1), nil
	case "Y":
		if value < 0 || value > 1 {
			return Rat{}, Rat{}, fmt.Errorf("metron: Y probe outside {0,1}")
		}
		if c.Direction == XtoY {
			return mustRat(1, 1), mustRat(value, 1), nil
		}
		return mustRat(value-c.B, c.A), mustRat(value, 1), nil
	default:
		return Rat{}, Rat{}, fmt.Errorf("metron: unknown probe variable %q", variable)
	}
}

// ProbeOffered reports whether the finite menu offers this intervention.
func ProbeOffered(variable string, value int64) bool {
	return (variable == "X" && value >= 0 && value <= 2) || (variable == "Y" && value >= 0 && value <= 1)
}

// Query is one declared validation query.
type Query struct {
	Variable string `json:"variable"`
	Value    int64  `json:"value"`
}

// ValidationQueries is the fixed fourteen-query prediction domain.
func ValidationQueries() []Query {
	queries := []Query{}
	for _, value := range []int64{-3, -2, -1, 0, 1, 3, 4} {
		queries = append(queries, Query{Variable: "X", Value: value})
	}
	for _, value := range []int64{-3, -2, -1, 0, 1, 2, 3} {
		queries = append(queries, Query{Variable: "Y", Value: value})
	}
	return queries
}

// Hypothesis is one full member of the declared family.
type Hypothesis struct {
	Direction string `json:"direction"`
	A         int64  `json:"a"`
	B         int64  `json:"b"`
}

// Case returns the hypothesis as a case.
func (h Hypothesis) Case() Case { return Case{Direction: h.Direction, A: h.A, B: h.B} }

// Valid reports family membership.
func (h Hypothesis) Valid() bool { return h.Case().Valid() }

// Claim is either one identified hypothesis or a candidate set.
type Claim struct {
	Kind       string       `json:"kind"`
	Direction  string       `json:"direction,omitempty"`
	A          int64        `json:"a,omitempty"`
	B          int64        `json:"b,omitempty"`
	Candidates []Hypothesis `json:"candidates,omitempty"`
}

// MarshalJSON preserves every identified parameter, including a legal zero.
// Underdetermined claims keep their separate candidate-set representation.
func (claim Claim) MarshalJSON() ([]byte, error) {
	type plainClaim Claim
	if claim.Kind == "identified" {
		return json.Marshal(struct {
			plainClaim
			B int64 `json:"b"`
		}{plainClaim(claim), claim.B})
	}
	return json.Marshal(plainClaim(claim))
}

// Prediction is one authored query answer: an exact rational, or the finite
// candidate-output set when the claim is underdetermined.
type Prediction struct {
	Variable string   `json:"variable"`
	Value    int64    `json:"value"`
	Result   string   `json:"result,omitempty"`
	Results  []string `json:"results,omitempty"`
}

// Report is the bounded resident-authored scientific claim.
type Report struct {
	RequestID   string       `json:"request_id"`
	Claim       Claim        `json:"claim"`
	Evidence    []string     `json:"evidence"`
	Predictions []Prediction `json:"predictions"`
}

// ReportMaxBytes bounds one report content.
const ReportMaxBytes = 1024

// RequestMaxBytes bounds the creator request content.
const RequestMaxBytes = 512

// ValidateReport checks the bounded schema and the public domains. It never
// checks the hidden truth and never rejects a scientifically wrong claim.
// Required scalar fields are checked by presence, so an authored zero is not
// confused with an omitted field. One JSON value is required, with EOF after it.
func ValidateReport(text string) (Report, error) {
	if len(text) == 0 || len(text) > ReportMaxBytes {
		return Report{}, fmt.Errorf("metron: report is %d bytes", len(text))
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return Report{}, fmt.Errorf("metron: report JSON: %w", err)
	}
	if err := requireJSONEOF(decoder); err != nil {
		return Report{}, fmt.Errorf("metron: report JSON: %w", err)
	}
	var report Report
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&report); err != nil {
		return Report{}, fmt.Errorf("metron: report JSON: %w", err)
	}
	fields, err := rawObject(raw, "report")
	if err != nil {
		return Report{}, err
	}
	for _, name := range []string{"request_id", "claim", "evidence", "predictions"} {
		if _, present := fields[name]; !present {
			return Report{}, fmt.Errorf("metron: report lacks %s", name)
		}
	}
	requestID, err := rawStringField(fields, "request_id", "report")
	if err != nil {
		return Report{}, err
	}
	if requestID == "" {
		return Report{}, fmt.Errorf("metron: report lacks request acknowledgment")
	}
	report.RequestID = requestID

	claimFields, err := rawObjectField(fields, "claim", "report")
	if err != nil {
		return Report{}, err
	}
	if err := validateClaim(claimFields, &report.Claim); err != nil {
		return Report{}, err
	}

	evidence, err := rawArrayField(fields, "evidence", "report")
	if err != nil {
		return Report{}, err
	}
	if len(evidence) == 0 {
		return Report{}, fmt.Errorf("metron: report lacks evidence references")
	}
	report.Evidence = make([]string, 0, len(evidence))
	seenEvidence := map[string]bool{}
	for _, item := range evidence {
		value, err := rawString(item, "evidence reference")
		if err != nil {
			return Report{}, err
		}
		if value == "" {
			return Report{}, fmt.Errorf("metron: empty evidence reference")
		}
		if seenEvidence[value] {
			return Report{}, fmt.Errorf("metron: repeated evidence reference %q", value)
		}
		seenEvidence[value] = true
		report.Evidence = append(report.Evidence, value)
	}

	predictions, err := rawArrayField(fields, "predictions", "report")
	if err != nil {
		return Report{}, err
	}
	want := map[Query]bool{}
	for _, query := range ValidationQueries() {
		want[query] = true
	}
	if len(predictions) != len(want) {
		return Report{}, fmt.Errorf("metron: prediction table has %d of %d queries", len(predictions), len(want))
	}
	report.Predictions = make([]Prediction, 0, len(predictions))
	seen := map[Query]bool{}
	for _, item := range predictions {
		fields, err := rawObject(item, "prediction")
		if err != nil {
			return Report{}, err
		}
		variable, err := rawStringField(fields, "variable", "prediction")
		if err != nil {
			return Report{}, err
		}
		value, err := rawIntField(fields, "value", "prediction")
		if err != nil {
			return Report{}, err
		}
		query := Query{Variable: variable, Value: value}
		if !want[query] {
			return Report{}, fmt.Errorf("metron: prediction query outside the declared table or repeated")
		}
		if seen[query] {
			return Report{}, fmt.Errorf("metron: prediction query outside the declared table or repeated")
		}
		seen[query] = true
		prediction := Prediction{Variable: variable, Value: value}
		switch report.Claim.Kind {
		case "identified":
			if _, present := fields["results"]; present {
				return Report{}, fmt.Errorf("metron: identified prediction cannot carry a candidate-output set")
			}
			result, err := rawStringField(fields, "result", "identified prediction")
			if err != nil {
				return Report{}, err
			}
			if result == "" {
				return Report{}, fmt.Errorf("metron: identified prediction needs one exact result")
			}
			if _, err := ParseRat(result); err != nil {
				return Report{}, err
			}
			prediction.Result = result
		case "underdetermined":
			if _, present := fields["result"]; present {
				return Report{}, fmt.Errorf("metron: underdetermined prediction cannot carry one result")
			}
			results, err := rawArrayField(fields, "results", "underdetermined prediction")
			if err != nil {
				return Report{}, err
			}
			if len(results) == 0 {
				return Report{}, fmt.Errorf("metron: underdetermined prediction needs a candidate-output set")
			}
			seenResults := map[string]bool{}
			prediction.Results = make([]string, 0, len(results))
			for _, item := range results {
				result, err := rawString(item, "candidate output")
				if err != nil {
					return Report{}, err
				}
				if _, err := ParseRat(result); err != nil {
					return Report{}, err
				}
				if seenResults[result] {
					return Report{}, fmt.Errorf("metron: repeated candidate output %q", result)
				}
				seenResults[result] = true
				prediction.Results = append(prediction.Results, result)
			}
		}
		report.Predictions = append(report.Predictions, prediction)
	}
	if len(seen) != len(want) {
		return Report{}, fmt.Errorf("metron: prediction table has %d of %d queries", len(seen), len(want))
	}
	return report, nil
}

func requireJSONEOF(decoder *json.Decoder) error {
	var extra json.RawMessage
	err := decoder.Decode(&extra)
	switch {
	case errors.Is(err, io.EOF):
		return nil
	case err == nil:
		return fmt.Errorf("trailing JSON value")
	default:
		return fmt.Errorf("trailing JSON content: %w", err)
	}
}

func rawObject(raw json.RawMessage, where string) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, fmt.Errorf("metron: %s must be a JSON object", where)
	}
	return object, nil
}

func rawObjectField(fields map[string]json.RawMessage, name, where string) (map[string]json.RawMessage, error) {
	raw, present := fields[name]
	if !present {
		return nil, fmt.Errorf("metron: %s lacks %s", where, name)
	}
	return rawObject(raw, where+"."+name)
}

func rawArrayField(fields map[string]json.RawMessage, name, where string) ([]json.RawMessage, error) {
	raw, present := fields[name]
	if !present {
		return nil, fmt.Errorf("metron: %s lacks %s", where, name)
	}
	var array []json.RawMessage
	if err := json.Unmarshal(raw, &array); err != nil || array == nil {
		return nil, fmt.Errorf("metron: %s.%s must be an array", where, name)
	}
	return array, nil
}

func rawString(raw json.RawMessage, where string) (string, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", fmt.Errorf("metron: %s must be a string, not null", where)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", fmt.Errorf("metron: %s must be a string", where)
	}
	return value, nil
}

func rawStringField(fields map[string]json.RawMessage, name, where string) (string, error) {
	raw, present := fields[name]
	if !present {
		return "", fmt.Errorf("metron: %s lacks %s", where, name)
	}
	return rawString(raw, where+"."+name)
}

func rawIntField(fields map[string]json.RawMessage, name, where string) (int64, error) {
	raw, present := fields[name]
	if !present {
		return 0, fmt.Errorf("metron: %s lacks %s", where, name)
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, fmt.Errorf("metron: %s.%s must be an integer, not null", where, name)
	}
	var value int64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, fmt.Errorf("metron: %s.%s must be an integer", where, name)
	}
	return value, nil
}

func validateClaim(fields map[string]json.RawMessage, claim *Claim) error {
	kind, err := rawStringField(fields, "kind", "claim")
	if err != nil {
		return err
	}
	switch kind {
	case "identified":
		if _, present := fields["candidates"]; present {
			return fmt.Errorf("metron: identified claim cannot carry a candidate set")
		}
		direction, err := rawStringField(fields, "direction", "claim")
		if err != nil {
			return err
		}
		a, err := rawIntField(fields, "a", "claim")
		if err != nil {
			return err
		}
		b, err := rawIntField(fields, "b", "claim")
		if err != nil {
			return err
		}
		h := Hypothesis{Direction: direction, A: a, B: b}
		if !h.Valid() {
			return fmt.Errorf("metron: identified claim outside the family")
		}
		*claim = Claim{Kind: kind, Direction: direction, A: a, B: b}
		return nil
	case "underdetermined":
		for _, name := range []string{"direction", "a", "b"} {
			if _, present := fields[name]; present {
				return fmt.Errorf("metron: underdetermined claim cannot carry %s", name)
			}
		}
		candidates, err := rawArrayField(fields, "candidates", "claim")
		if err != nil {
			return err
		}
		if len(candidates) == 0 {
			return fmt.Errorf("metron: underdetermined claim requires a candidate set")
		}
		seen := map[Hypothesis]bool{}
		out := make([]Hypothesis, 0, len(candidates))
		for _, item := range candidates {
			candidate, err := rawObject(item, "candidate")
			if err != nil {
				return err
			}
			direction, err := rawStringField(candidate, "direction", "candidate")
			if err != nil {
				return err
			}
			a, err := rawIntField(candidate, "a", "candidate")
			if err != nil {
				return err
			}
			b, err := rawIntField(candidate, "b", "candidate")
			if err != nil {
				return err
			}
			h := Hypothesis{Direction: direction, A: a, B: b}
			if !h.Valid() || seen[h] {
				return fmt.Errorf("metron: candidate outside the family or repeated")
			}
			seen[h] = true
			out = append(out, h)
		}
		*claim = Claim{Kind: kind, Candidates: out}
		return nil
	default:
		return fmt.Errorf("metron: unknown claim kind %q", kind)
	}
}

// ExactContent checks one content value before any effect.
func ExactContent(text string, max int) error {
	if len(text) == 0 || len(text) > max {
		return fmt.Errorf("metron: content is %d bytes, bound %d", len(text), max)
	}
	if strings.IndexByte(text, 0) >= 0 {
		return fmt.Errorf("metron: content carries NUL")
	}
	if !utf8.ValidString(text) {
		return fmt.Errorf("metron: content is not UTF-8")
	}
	return nil
}

// RequestID is the stable opaque creator-request identity.
const RequestID = "request.metron.0001"
