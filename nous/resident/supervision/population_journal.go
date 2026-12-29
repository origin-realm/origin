package supervision

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/proto/spec"
)

// Only the physical State wire changes. The embedded State contributes every
// field except Memory, which is shadowed here. A memory append now changes one
// tail (new pair and new root), so the existing single splice retains every
// earlier pair. The root and the full ACK are stored, never inferred on read.
type populationWire struct {
	State
	Memory pairedMemory `json:"memory"`
}

type pairedMemory struct {
	Pairs journalPairs `json:"acknowledged_records"`
	Root  spec.Hash    `json:"root"`
}

type journalPair struct {
	Record *MemoryRecord `json:"record"`
	Ack    *MemoryAck    `json:"ack"`
}

type journalPairs []journalPair

// Enforce the count before allocating an untrusted array of records.
// UnmarshalJSON receives a single complete JSON value. The outer round trip
// still checks the exact spelling of every field, including nested records.
func (pairs *journalPairs) UnmarshalJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('[') {
		return ErrConflict
	}
	entries := make(journalPairs, 0)
	for d.More() {
		var p journalPair
		if len(entries) == MaximumMemoryRecords || d.Decode(&p) != nil || p.Record == nil || p.Ack == nil || p.Record.RecordID != p.Ack.RecordID {
			return ErrConflict
		}
		entries = append(entries, p)
	}
	*pairs = entries
	return nil
}

func encodePopulationState(state State) ([]byte, error) {
	pairs, err := acknowledgedPairs(state)
	if err != nil {
		return nil, ErrConflict
	}
	w := populationWire{State: state}
	w.Memory.Root = state.Memory.Root
	w.Memory.Pairs = pairs
	return json.Marshal(w)
}

func acknowledgedPairs(state State) (journalPairs, error) {
	m := state.Memory
	if !staticPopulation(state.Config.PopulationVersion) || m.Records == nil || m.Acks == nil ||
		len(m.Records) != len(m.Acks) || len(m.Records) > memoryCapacity(state.Config) {
		return nil, ErrConflict
	}
	pairs := make(journalPairs, len(m.Records))
	for i := range m.Records {
		if m.Records[i].RecordID != m.Acks[i].RecordID {
			return nil, ErrConflict
		}
		pairs[i] = journalPair{&m.Records[i], &m.Acks[i]}
	}
	return pairs, nil
}

func decodePopulationState(raw []byte) (State, error) {
	var w populationWire
	if err := json.Unmarshal(raw, &w); err != nil || !staticPopulation(w.Config.PopulationVersion) ||
		w.Memory.Pairs == nil || !equalBytesValue(w, raw) {
		return State{}, ErrConflict
	}
	n := len(w.Memory.Pairs)
	m := MemoryState{Root: w.Memory.Root, Records: make([]MemoryRecord, n), Acks: make([]MemoryAck, n)}
	for i, p := range w.Memory.Pairs {
		m.Records[i], m.Acks[i] = *p.Record, *p.Ack
	}
	w.State.Memory = m
	return w.State, nil
}

// A v3 append changes only the final pair list terminator and the root.
// Anchor at the end of the already checked wire, not a text match inside a
// user payload. The splice must retain every byte of every earlier pair and
// all non-memory fields. More general edits use the full State decoder.
func replayPopulationAppend(previous State, base, raw []byte, prefix int) (State, bool) {
	old := previous.Memory
	n := len(old.Records)
	if n >= MaximumMemoryRecords || len(raw) <= len(base) {
		return State{}, false
	}
	tail := []byte(`],"root":"` + string(old.Root) + `"}}`)
	start := len(base) - len(tail)
	if prefix < start || !bytes.HasSuffix(base, tail) {
		return State{}, false
	}
	if n != 0 {
		if raw[start] != ',' {
			return State{}, false
		}
		start++
	}
	// Decode at the original JSON depth, including the outer object.
	// The same bounded pair decoder and exact typed round trip apply.
	var part struct {
		Memory pairedMemory `json:"memory"`
	}
	piece := append([]byte(`{"memory":{"acknowledged_records":[`), raw[start:]...)
	if json.Unmarshal(piece, &part) != nil || len(part.Memory.Pairs) != 1 || !equalBytesValue(part, piece) {
		return State{}, false
	}
	pair := part.Memory.Pairs[0]
	next := previous
	next.Revision = 0
	next.Memory.Root = part.Memory.Root
	next.Memory.Records = append(slices.Clip(old.Records), *pair.Record)
	next.Memory.Acks = append(slices.Clip(old.Acks), *pair.Ack)
	// populationMemoryStep still validates revision, receipt, record and root.
	return next, true
}

// The ACK belongs to the operation that first made the record durable.
// A valid final root alone cannot prove that an earlier pair survived.
func populationMemoryStep(previous, next State) error {
	old, now := previous.Memory, next.Memory
	n, m := len(old.Records), len(now.Records)
	if previous.Revision == 0 {
		if m != 0 || len(now.Acks) != 0 || now.Root != spec.ZeroDigest {
			return ErrConflict
		}
		return nil
	}
	if len(old.Acks) != n || len(now.Acks) != m || m < n || m > n+1 ||
		!slices.Equal(old.Acks, now.Acks[:n]) || !reflect.DeepEqual(old.Records, now.Records[:n]) {
		return ErrConflict
	}
	if m == n {
		if now.Root != old.Root {
			return ErrConflict
		}
		return nil
	}
	if now.Acks[n].StoreRevision != next.Revision || now.Records[n].RecordDigest == "" {
		return ErrConflict
	}
	// The append must not write into spare slots owned by the previous cut.
	old.Records, old.Acks = slices.Clip(old.Records), slices.Clip(old.Acks)
	prior := State{Revision: previous.Revision, Config: previous.Config, Memory: old}
	checked, err := replayMemoryAppend(prior, now.Records[n], now.Acks[n])
	if err != nil || len(checked.Memory.Records) != m || checked.Memory.Root != now.Root {
		return ErrConflict
	}
	return nil
}
