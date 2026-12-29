package kernel

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"sync"

	"github.com/origin-realm/origin/proto/spec"
)

// Each of the two checkpoint fields can retain an input and normalized
// fragment of at most this capacity. Oversized inputs are never retained.
const checkpointPartLimit = 128 << 10

type checkpointEnvelopeEncoder struct {
	mu    sync.Mutex
	keys  [2]string
	parts [2]checkpointPart
}

type checkpointPart struct {
	raw        []byte
	normalized checkpointFragment
}

// A fragment carries the output of spec's normalization of one RawMessage.
type checkpointFragment struct {
	bytes []byte
}

func newCheckpointEnvelopeEncoder() *checkpointEnvelopeEncoder {
	encoder := new(checkpointEnvelopeEncoder)
	envelope := reflect.TypeOf(authoritativeCheckpointEnvelope{})
	for index, name := range []string{"FactualState", "Subjects"} {
		field, found := envelope.FieldByName(name)
		if !found || field.Type != reflect.TypeOf(json.RawMessage(nil)) {
			return encoder
		}
		encoder.keys[index], _, _ = strings.Cut(field.Tag.Get("json"), ",")
	}
	return encoder
}

func (part *checkpointPart) normalize(raw json.RawMessage) (checkpointFragment, error) {
	if part.normalized.bytes != nil && bytes.Equal(part.raw, raw) {
		return part.normalized, nil
	}
	out, err := spec.CanonicalBytes(raw)
	if err != nil {
		return checkpointFragment{}, err
	}
	result := checkpointFragment{bytes: out}
	if cap(out) > checkpointPartLimit {
		*part = checkpointPart{}
		return result, nil
	}
	if cap(part.raw) < len(raw) {
		part.raw = make([]byte, len(raw))
	}
	part.raw = part.raw[:len(raw)]
	copy(part.raw, raw)
	part.normalized = result
	return result, nil
}

// encodeStateFacts is used only for the factual bytes freshly returned by
// State.Checkpoint or State.PreviewCheckpointConsidering. Those bytes came
// from CanonicalOwnedBytes, so their strings, integer spellings and object
// order are already fixed. json.Valid still checks the JSON depth accepted by
// the original raw decoder. No oversized factual bytes enter the cache.
func (encoder *checkpointEnvelopeEncoder) encodeStateFacts(envelope authoritativeCheckpointEnvelope) ([]byte, error) {
	if encoder == nil || len(envelope.FactualState) <= checkpointPartLimit ||
		len(envelope.Subjects) > checkpointPartLimit || !json.Valid(envelope.FactualState) {
		return encoder.encode(envelope)
	}

	encoder.mu.Lock()
	defer encoder.mu.Unlock()
	encoder.parts[0] = checkpointPart{}
	subjects, err := spec.CanonicalBytes(envelope.Subjects)
	if err != nil {
		return spec.CanonicalBytes(envelope)
	}
	return encoder.encodeWithFragments(envelope, [2]checkpointFragment{
		{bytes: envelope.FactualState}, {bytes: subjects},
	})
}

func (encoder *checkpointEnvelopeEncoder) encode(envelope authoritativeCheckpointEnvelope) ([]byte, error) {
	if encoder == nil {
		return spec.CanonicalBytes(envelope)
	}
	encoder.mu.Lock()
	defer encoder.mu.Unlock()

	raw := [2]json.RawMessage{envelope.FactualState, envelope.Subjects}
	oversized := false
	for index, value := range raw {
		if len(value) > checkpointPartLimit {
			encoder.parts[index] = checkpointPart{}
			oversized = true
		}
	}
	if oversized {
		return spec.CanonicalBytes(envelope)
	}

	var normalized [2]checkpointFragment
	for index, value := range raw {
		fragment, err := encoder.parts[index].normalize(value)
		if err != nil {
			// Let the original encoder select and wrap the refusal.
			return spec.CanonicalBytes(envelope)
		}
		normalized[index] = fragment
	}
	return encoder.encodeWithFragments(envelope, normalized)
}

// encodeWithFragments is called under encoder.mu. A shell or layout error
// goes through the ordinary encoder to preserve the first refusal.
func (encoder *checkpointEnvelopeEncoder) encodeWithFragments(envelope authoritativeCheckpointEnvelope, normalized [2]checkpointFragment) ([]byte, error) {
	shell := envelope
	shell.FactualState, shell.Subjects = nil, nil
	encoded, err := spec.CanonicalBytes(shell)
	if err == nil {
		if out, ok := spliceCheckpointFragments(encoded, encoder.keys, normalized); ok {
			return out, nil
		}
	}
	return spec.CanonicalBytes(envelope)
}

type checkpointSlot struct {
	field, end int
}

// Find the two declared top-level nulls in the typed envelope's own order.
func spliceCheckpointFragments(shell []byte, keys [2]string, fields [2]checkpointFragment) ([]byte, bool) {
	const marker = "null"
	if keys[0] == "" || keys[1] == "" || keys[0] == keys[1] {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(shell))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	var seen [2]bool
	var slots [2]checkpointSlot
	var value json.RawMessage
	count := 0
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil || decoder.Decode(&value) != nil {
			return nil, false
		}
		for field, name := range keys {
			if key != name {
				continue
			}
			if seen[field] || string(value) != marker {
				return nil, false
			}
			slots[count] = checkpointSlot{field, int(decoder.InputOffset())}
			seen[field] = true
			count++
		}
	}
	token, err = decoder.Token()
	if err != nil || token != json.Delim('}') || decoder.InputOffset() != int64(len(shell)) || count != len(slots) {
		return nil, false
	}

	out := make([]byte, 0, len(shell)-len(slots)*len(marker)+len(fields[0].bytes)+len(fields[1].bytes))
	last := 0
	for _, slot := range slots {
		out = append(out, shell[last:slot.end-len(marker)]...)
		out = append(out, fields[slot.field].bytes...)
		last = slot.end
	}
	return append(out, shell[last:]...), true
}
