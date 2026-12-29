package supervision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/proto/spec"
)

// Only the new static carrier allocates by resident. No new names, bodies,
// epochs or corrections can create capacity outside the pinned roster.
func memoryCapacity(config Config) int {
	if config.StoreFormat != ResidentJournalVersion {
		return MaximumMemoryRecords
	}
	n := len(config.Residents)
	if !staticPopulation(config.PopulationVersion) || n < 2 || n > MaximumPopulationResidents {
		return -1
	}
	return n * MaximumMemoryRecords
}

func checkResidentRoom(state State, self spec.SelfID) error {
	if memoryCapacity(state.Config) < 0 || !slices.ContainsFunc(state.Config.Residents, func(r ResidentConfig) bool { return r.SelfID == self }) {
		return fmt.Errorf("%w: memory outside the resident roster", ErrMemoryPolicy)
	}
	if len(state.Memory.Records) >= MaximumMemoryRecords {
		count := 0
		for i := range state.Memory.Records {
			if state.Memory.Records[i].SelfID == self {
				count++
			}
		}
		if count >= MaximumMemoryRecords {
			return fmt.Errorf("%w: resident memory record limit %d", ErrInvalid, MaximumMemoryRecords)
		}
	}
	return nil
}

// The existing delta seals and bounds the entire reconstructed byte string:
// compact state without memory, LF, compact array of all pairs, LF, root.
// Compact JSON cannot contain a literal LF. The root follows the array so
// one append still edits only the tail. The outer JSONL format is unchanged.
type residentHeader struct {
	State
	Memory json.RawMessage `json:"memory,omitempty"`
}

func encodeResidentState(state State, previousBytes int) ([]byte, error) {
	pairs, err := acknowledgedPairs(state)
	if err != nil {
		return nil, err
	}
	// Use the preceding frame's bounded length as a sizing hint. Encode
	// supplies each LF. A private writer can retain this complete frame only
	// after a successful append; the encoder doesn't keep another copy.
	var out bytes.Buffer
	out.Grow(previousBytes)
	enc := json.NewEncoder(&out)
	if err := enc.Encode(residentHeader{State: state}); err != nil {
		return nil, err
	}
	if err := enc.Encode(pairs); err != nil {
		return nil, err
	}
	out.WriteString(string(state.Memory.Root))
	return out.Bytes(), nil
}

func residentParts(raw []byte) (head, pairs, root []byte, ok bool) {
	head, rest, _ := bytes.Cut(raw, []byte{'\n'})
	pairs, root, ok = bytes.Cut(rest, []byte{'\n'})
	ok = ok && len(root) == len(spec.ZeroDigest) && len(pairs) >= 2 && pairs[0] == '[' && pairs[len(pairs)-1] == ']'
	return
}

func decodeResidentState(raw, base []byte, previous State, checked *deltaReplayBase, record deltaLine) (State, []int, error) {
	head, pairs, root, ok := residentParts(raw)
	if !ok {
		return State{}, nil, ErrConflict
	}
	m := previous.Memory
	before := []byte("[]")
	var oldHead []byte
	if previous.Revision == 0 {
		m = MemoryState{Records: []MemoryRecord{}, Acks: []MemoryAck{}}
	} else {
		oldHead, before, _, ok = residentParts(base)
		if !ok {
			return State{}, nil, ErrConflict
		}
	}

	var h residentHeader
	var located []int
	var local bool
	if checked != nil && previous.Revision > 0 && previous.WorkAuthority == nil {
		// A memory append leaves the exact header intact. For an edit
		// wholly inside the header, remove the unchanged LF/pairs/LF/root
		// from the splice coordinates before reusing the phase reader.
		tail := len(base) - len(oldHead)
		switch {
		case bytes.Equal(head, oldHead):
			h.State = previous
			h.Revision = 0
			local = true
		case record.Suffix >= tail && len(raw)-len(head) == tail:
			record.Suffix -= tail
			window := deltaReplayBase{wire: oldHead, attempts: checked.attempts}
			h.State, located = replayOneAttempt(previous, &window, head, record)
			local = located != nil
			if !local {
				h.State, local = replayLastPhase(previous, oldHead, head, record)
			}
		}
	}
	if !local && (json.Unmarshal(head, &h) != nil || h.Memory != nil || !equalBytesValue(h, head)) {
		return State{}, nil, ErrConflict
	}
	if h.Config.StoreFormat != ResidentJournalVersion || memoryCapacity(h.Config) < 0 {
		return State{}, nil, ErrConflict
	}
	// Projected reads rederive the exact base and own a separate value.
	if checked == nil && previous.Revision > 0 {
		m = owned(m)
	}
	// The entire previous array is already verified. Decode at most ONE
	// pair, only after proving all older bytes identical. populationMemoryStep
	// still checks the actual revision, prior root, record and acknowledgement.
	if !bytes.Equal(pairs, before) {
		added, ok := bytes.CutPrefix(pairs[:len(pairs)-1], before[:len(before)-1])
		if !ok {
			return State{}, nil, ErrConflict
		}
		if len(m.Records) > 0 {
			added, ok = bytes.CutPrefix(added, []byte{','})
		}
		var p journalPair
		if !ok || json.Unmarshal(added, &p) != nil || p.Record == nil || p.Ack == nil || !equalBytesValue(p, added) {
			return State{}, nil, ErrConflict
		}
		m.Records = append(slices.Clip(m.Records), *p.Record)
		m.Acks = append(slices.Clip(m.Acks), *p.Ack)
	}
	m.Root = spec.Hash(root)
	h.State.Memory = m
	return h.State, located, nil
}
