package timeline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// recoveryCutRule checks the exact fields of a cut.json marker and returns
// the layout needed to inspect the committed journal without running its law.
// Both versions require version, kind, model_steps, position, bytes and
// prefix_root; pending marks a publication in progress. A v1 fork records
// step and source_prefix_root. V2 also records a top-level step when positive.
// A v2 fork adds source, source_position and change, and its marker may
// include a top-level fork_intent (earlier v2 writers omitted it).
func recoveryCutRule(c cut, marker []byte) (Rule, error) {
	r := Rule{Kind: c.Kind, Steps: c.Steps}
	fields, err := recoveryObject(marker)
	if err != nil {
		return r, err
	}
	required := []string{"version", "kind", "model_steps", "position", "bytes", "prefix_root"}
	if c.Pending {
		required = append(required, "pending")
	}
	_, hasFork := fields["fork"]
	if hasFork {
		required = append(required, "fork")
	}
	forkFields := []string{"step", "source_prefix_root"}
	var optional []string
	extraMoments := 1
	switch c.Version {
	case formatVersion:
		if !r.isV1Kind() || (hasFork && !r.stellar()) {
			return r, fmt.Errorf("invalid v1 model kind or fork: %q", c.Kind)
		}
	case branchVersion:
		if !validName(c.Kind) || r.stellar() || c.Kind == "orbit" {
			return r, fmt.Errorf("invalid v2 model kind: %q", c.Kind)
		}
		r.Advance = func(int, []byte, []byte) ([]byte, error) {
			return nil, errors.New("recovery cannot run a model law")
		}
		extraMoments = branchMoments
		if c.Step > 0 {
			required = append(required, "step")
		}
		if hasFork {
			forkFields = append(forkFields, "source", "source_position", "change")
			optional = []string{"fork_intent"} // Pre-intent v2 markers did not write it.
		}
	default:
		return r, fmt.Errorf("unsupported cut version %d", c.Version)
	}
	if err := checkRecoveryFields(fields, required, optional); err != nil {
		return r, err
	}
	if hasFork {
		nested, err := recoveryObject(fields["fork"])
		if err != nil {
			return r, fmt.Errorf("fork: %w", err)
		}
		if err := checkRecoveryFields(nested, forkFields, nil); err != nil {
			return r, fmt.Errorf("fork: %w", err)
		}
	}
	const maxMoments = (math.MaxInt - 1) / deedsPerMoment
	if c.Steps < 1 || c.Steps > maxMoments-extraMoments ||
		c.Position < 0 || c.Position > 1+deedsPerMoment*r.momentLimit() ||
		(c.Position > 0 && (c.Position-1)%deedsPerMoment != 0) ||
		c.Bytes < 0 || (c.Position == 0) != (c.Bytes == 0) ||
		(c.Bytes > 0 && (c.Bytes-1)/(chronos.VERSE_LIMIT_BYTES+1) >= int64(c.Position)) || !validDigest(c.Root) {
		return r, errors.New("invalid step limit or committed extent")
	}
	if r.modern() {
		if _, present := fields["fork_intent"]; present && c.ForkIntent == "" {
			return r, errors.New("empty fork_intent")
		}
		return r, c.validateModernBoundary()
	}
	if c.Fork != nil && (c.Fork.At < 0 || c.Fork.At > c.Steps ||
		c.Position < 1+deedsPerMoment*c.Fork.At || !validDigest(c.Fork.Parent)) {
		return r, errors.New("invalid v1 fork point")
	}
	return r, nil
}

// Use exact field presence rather than the decoded struct's zero values.
// In particular, the regular reader accepts case aliases and duplicate keys.
func recoveryObject(raw []byte) (map[string]json.RawMessage, error) {
	if !isObject(raw) {
		return nil, errors.New("expected a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key := token.(string)
		if _, duplicate := fields[key]; duplicate {
			return nil, fmt.Errorf("duplicate field %q", key)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if bytes.Equal(value, []byte("null")) {
			return nil, fmt.Errorf("null field %q", key)
		}
		fields[key] = value
	}
	return fields, nil
}

func checkRecoveryFields(fields map[string]json.RawMessage, required, optional []string) error {
	for _, key := range required {
		if _, present := fields[key]; !present {
			return fmt.Errorf("missing field %q", key)
		}
	}
	for key := range fields {
		if !slices.Contains(required, key) && !slices.Contains(optional, key) {
			return fmt.Errorf("unexpected field %q", key)
		}
	}
	return nil
}

func checkRecoveryJournal(dir string, c cut, r Rule) (prefix, tail []byte, err error) {
	prefix, hasTail, _, err := capture(dir, c, true)
	if err != nil {
		return nil, nil, err
	}
	if c.Position != 0 {
		stone, err := chronos.InspectAnchoredJournalBytes(prefix)
		if err != nil {
			return nil, nil, err
		}
		deeds := stone.DeedsFrom(0)
		if len(deeds) == 0 || deeds[0].Event.RunID != r.runID() {
			return nil, nil, errors.New("cut version or kind differs from the journal genesis")
		}
		head, forkCommitted, err := inspectHead(deeds, prefix, r, c)
		if err != nil {
			return nil, nil, err
		}
		if c.Fork != nil && !forkCommitted {
			return nil, nil, errors.New("branch change is not yet committed; resume with its world rule")
		}
		if c.Pending && head == c.Steps {
			return nil, nil, errors.New("no physical step remains to publish")
		}
	}
	if hasTail {
		tail, err = readRecoveryTail(dir, c)
		if err == nil {
			err = checkRecoveryTail(tail, c, r)
		}
	}
	return prefix, tail, err
}

func readRecoveryTail(dir string, c cut) ([]byte, error) {
	file, err := os.Open(filepath.Join(dir, journalName))
	if err != nil {
		return nil, err
	}
	defer file.Close()

	maxRecords := deedsPerMoment
	if c.Position == 0 {
		maxRecords = 1
	}
	const maxRecordBytes = chronos.VERSE_LIMIT_BYTES + 1 // Include the newline.
	limit := int64(maxRecords * maxRecordBytes)
	tail, err := io.ReadAll(io.NewSectionReader(file, c.Bytes, limit+1))
	if err != nil {
		return nil, err
	}
	records := bytes.Count(tail, []byte{'\n'})
	if len(tail) > 0 && tail[len(tail)-1] != '\n' {
		records++
	}
	if records > maxRecords || int64(len(tail)) > limit {
		return nil, fmt.Errorf("one pending publication can contain at most %d records of at most %d bytes each", maxRecords, maxRecordBytes)
	}
	for rest := tail; len(rest) != 0; {
		line, next, _ := bytes.Cut(rest, []byte{'\n'})
		if len(line) > chronos.VERSE_LIMIT_BYTES {
			return nil, errors.New("pending native record is too large")
		}
		rest = next
	}
	return tail, nil
}

// A complete branch request is never an ordinary tail, even if a damaged cut
// no longer names the fork. Before a request is written there is no command to
// classify; the committed prefix and the marker are the available evidence.
func checkRecoveryTail(tail []byte, c cut, r Rule) error {
	moment := spec.WorldMoment(max(0, (c.Position-1)/deedsPerMoment))
	wantType := []string{"prayer.world-driver", "granted", "prayer.resident-will", "granted"}
	if c.Position == 0 {
		wantType = []string{"administration.genesis"}
	}
	for i, kind := range wantType {
		line, rest, complete := bytes.Cut(tail, []byte{'\n'})
		if !complete {
			if kind == "prayer.resident-will" && len(line) != 0 {
				return errors.New("cannot identify the incomplete pending request; resume with its world rule")
			}
			return nil // No resident request has been written.
		}
		tail = rest
		var record struct {
			Version int                 `json:"v"`
			Aion    *chronos.AionDecree `json:"aion"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			return err
		}
		position := c.Position + i + 1
		if record.Version != 3 || record.Aion == nil {
			return fmt.Errorf("expected an aion record at position %d after the committed cut", position)
		}
		deed := *record.Aion
		if deed.Event.LedgerPosition != spec.LedgerPosition(position) || deed.Event.Type != kind ||
			deed.Event.RunID != r.runID() || deed.Event.WorldTime != moment {
			return fmt.Errorf("unexpected native record at position %d after the committed cut", position)
		}
		if kind == "prayer.resident-will" {
			if err := checkRecoveryAdvance(deed, r, moment); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkRecoveryAdvance(deed chronos.AionDecree, r Rule, moment spec.WorldMoment) error {
	var recorded struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if err := json.Unmarshal(deed.Event.Payload, &recorded); err != nil {
		return err
	}
	actual := recorded.Prayer
	if actual.VerbID != stepVerb {
		return errors.New("pending request is not an ordinary advance; resume with its world rule")
	}
	var input []byte
	if r.modern() {
		var argument modelInput
		if err := json.Unmarshal(actual.Payload, &argument); err != nil || !isObject([]byte(argument.Input)) {
			return errors.New("invalid input in pending advance")
		}
		input = []byte(argument.Input)
	}
	expected := prayer(r, moment, nil, input)
	if actual.IntentID != expected.IntentID || actual.RunID != expected.RunID || actual.Origin != expected.Origin ||
		actual.RequestedAt != moment || !samePayload(actual.Payload, expected.Payload) {
		return errors.New("pending advance does not match its native moment")
	}
	return nil
}
