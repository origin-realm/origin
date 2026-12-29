package witness

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

type frameWindow [][]bool

func (w *frameWindow) UnmarshalJSON(raw []byte) error {
	var values [][]*bool
	if err := json.Unmarshal(raw, &values); err != nil {
		return errors.New("Observation accepts only Boolean frames ordered from oldest to newest")
	}
	if len(values) == 0 || len(values) > 16 || len(values[0]) == 0 ||
		len(values[0]) > 32 || len(values)*len(values[0]) > 45 {
		return errors.New("Observation must be a Boolean matrix with 1–16 frames, 1–32 channels, and at most 45 total points")
	}
	frames := make(frameWindow, len(values))
	for row, frame := range values {
		if len(frame) != len(values[0]) {
			return errors.New("Every frame in an observation must have the same number of channels")
		}
		frames[row] = make([]bool, len(frame))
		for column, on := range frame {
			if on == nil {
				return errors.New("Each observation point must be true or false; it cannot be missing")
			}
			frames[row][column] = *on
		}
	}
	*w = frames
	return nil
}

func (w frameWindow) sameShape(other frameWindow) error {
	if len(w) != len(other) || len(w[0]) != len(other[0]) {
		return errors.New("Frame and channel counts must match within the same experience ledger")
	}
	return nil
}

type operation struct {
	Op               string       `json:"op"`
	At               *int         `json:"at"`
	Frames           frameWindow  `json:"frames"`
	Reading          string       `json:"reading"`
	Through          *int         `json:"through"`
	AllowPriorEffect bool         `json:"allow_prior_effect"`
	Offer            int          `json:"offer"`
	Observation      int          `json:"observation"`
	Choice           string       `json:"choice"`
	ReplyDigest      string       `json:"reply_digest"`
	Request          int          `json:"request"`
	Result           string       `json:"result"`
	From             *int         `json:"from"`
	Records          []experience `json:"records"`
}

var operationKeys = map[string][]string{
	"observe":        {"frames", "reading", "through"},
	"offer_reading":  {"frames", "through", "allow_prior_effect"},
	"choose_reading": {"offer", "reading"},
	"choose":         {"observation", "choice", "reply_digest"},
	"settle":         {"request", "result"},
	"import":         {"from", "records"},
}

func decodeOperation(input []byte) (operation, error) {
	var event operation
	var args map[string]json.RawMessage
	if err := json.Unmarshal(input, &args); err != nil || args == nil {
		return event, errors.New("Experience input must be an object")
	}
	if len(args) == 0 {
		return event, nil
	}
	var inner string
	if len(args) != 1 || json.Unmarshal(args["event"], &inner) != nil || len(inner) == 0 || len(inner) > 96<<10 {
		return event, errors.New("Experience input must be an event string containing a JSON operation")
	}
	if err := entryFields(json.NewDecoder(bytes.NewBufferString(inner))); err != nil {
		return event, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(inner), &fields); err != nil || fields == nil {
		return event, errors.New("event must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewBufferString(inner))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&event); err != nil {
		return event, fmt.Errorf("Invalid experience-operation fields: %w", err)
	}
	// Only the new two-step exchange requires an unambiguous outer envelope.
	// Leave the previously shipped operations' replay semantics unchanged.
	if event.Op == "offer_reading" || event.Op == "choose_reading" {
		if err := entryFields(json.NewDecoder(bytes.NewReader(input))); err != nil {
			return event, err
		}
	}
	allowed, ok := operationKeys[event.Op]
	if !ok || event.At == nil || *event.At < 0 {
		return event, errors.New("Experience operations require a known op and a non-negative at cursor")
	}
	for key, raw := range fields {
		if key != "at" && key != "op" && !slices.Contains(allowed, key) {
			return event, fmt.Errorf("%s does not accept field %q", event.Op, key)
		}
		if bytes.Equal(raw, []byte("null")) {
			return event, fmt.Errorf("Field %q must not be null", key)
		}
		if key == "allow_prior_effect" && !event.AllowPriorEffect {
			return event, errors.New("allow_prior_effect may only be explicitly set to true")
		}
	}
	if _, given := fields["reply_digest"]; given && !validDigest(event.ReplyDigest) {
		return event, errors.New("reply_digest must be a 64-character lowercase SHA-256 hexadecimal string")
	}
	if event.Op == "import" {
		if err := exactImportFields(fields["records"]); err != nil {
			return event, err
		}
	}
	return event, event.validate()
}

// The JSON decoder matches struct fields case-insensitively, even with
// DisallowUnknownFields. Require exact wire keys on admission and replay.
// entryFields has already rejected repeated keys at every nesting level.
func exactImportFields(raw json.RawMessage) error {
	var records []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &records); err != nil {
		return errors.New("External witness records must be an array")
	}
	for i, fields := range records {
		if len(fields) != 3 || fields["frames"] == nil || fields["source"] == nil || fields["result"] == nil {
			return fmt.Errorf("External witness record %d must have exactly the lowercase fields frames, source, and result", i+1)
		}
	}
	return nil
}

func (event operation) validate() error {
	switch event.Op {
	case "observe":
		if len(event.Frames) == 0 || (event.Through != nil && *event.Through < 0) {
			return errors.New("Observation requires visible frames; the selected experience prefix must not be negative")
		}
		switch event.Reading {
		case "", "adaptive", "legacy", "recent", "evidence", "contrast", "interaction", "empty":
		default:
			return errors.New("Unsupported cognition projection: reading must be adaptive, legacy, interaction, recent, evidence, contrast (single-point opposite external evidence), or empty")
		}
	case "offer_reading":
		if len(event.Frames) == 0 || (event.Through != nil && *event.Through < 0) {
			return errors.New("Pre-question reading requires visible frames; the selected experience prefix must not be negative")
		}
	case "choose_reading":
		if event.Offer <= 0 || !validOfferedReading(event.Reading, true) {
			return errors.New("Pre-question reading requires an offer ID and recent, contrast, empty, or prior-effect")
		}
	case "choose":
		if event.Observation <= 0 || (event.Choice != "act" && event.Choice != "skip" && event.Choice != "bad") {
			return errors.New("A choice requires an observation ID and act, skip, or bad")
		}
	case "settle":
		if event.Request <= 0 || !result(event.Result) {
			return errors.New("Settlement requires a request ID and success, failure, or unseen")
		}
	case "import":
		if event.From == nil || *event.From < 0 || len(event.Records) == 0 || len(event.Records) > maxBatch {
			return errors.New("External witness input requires a non-negative from and 1–128 records")
		}
		for _, record := range event.Records {
			if len(record.Frames) == 0 || !validExternal(record) {
				return errors.New("External witness input requires Boolean frames; prior/witness accept success, failure, or unseen, while pass accepts only no-action")
			}
		}
	}
	return nil
}

func validOfferedReading(reading string, allowPriorEffect bool) bool {
	return reading == "recent" || reading == "contrast" || reading == "empty" ||
		(allowPriorEffect && reading == priorEffectReading)
}

func validDigest(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil && digest == strings.ToLower(digest)
}

func result(v string) bool {
	return v == "success" || v == "failure" || v == "unseen"
}

func validExternal(e experience) bool {
	if e.Source == "pass" {
		return e.Result == "no-action"
	}
	return (e.Source == "prior" || e.Source == "witness") && result(e.Result)
}

// Reject ambiguous duplicate members, including within a batch record. The
// initial depth cap also bounds parser work on an input with unknown fields.
func entryFields(decoder *json.Decoder) error {
	if err := uniqueMembers(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return errors.New("event may contain only one JSON value")
	}
	return nil
}

func uniqueMembers(decoder *json.Decoder, depth int) error {
	if depth > 6 {
		return errors.New("event is nested too deeply")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok || seen[name] {
				return errors.New("event must not contain duplicate or invalid fields")
			}
			seen[name] = true
			if err = uniqueMembers(decoder, depth+1); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for decoder.More() {
			if err = uniqueMembers(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = decoder.Token()
	return err
}
