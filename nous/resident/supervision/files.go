package supervision

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/diagnostics"
	"github.com/origin-realm/origin/proto/spec"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

const maximumJournalBytes = 64 << 20

// carriageReturn is the single byte a line terminator may carry across a
// checkout. It is stripped from the record view only, never from the bytes
// read, so the journal length returned to the caller stays the length on disk.
var carriageReturn = []byte{'\r'}

const (
	maximumDeltaStateBytes = 8 << 20
	maximumDeltaLineBytes  = 12 << 20
)

type fileActivation struct {
	file *os.File
	path string
	info os.FileInfo
}

// acquire never consults a timeout or steals a stale sentinel. After a process
// crash an operator must establish death/quiescence before removing OWNER.
func acquire(directory string) (*fileActivation, error) {
	return acquireWithin(context.Background(), directory, 0)
}

// Only a collision at exclusive creation is waitable. No carrier has been
// opened at this point. Expiry is a refusal, never evidence of a stale owner.
func acquireWithin(ctx context.Context, directory string, wait time.Duration) (*fileActivation, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "OWNER")
	create := func() (*os.File, error) { return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600) }
	file, err := create()
	if wait > 0 && errors.Is(err, os.ErrExist) {
		end := time.Now().Add(wait)
		for errors.Is(err, os.ErrExist) && time.Now().Before(end) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(min(10*time.Millisecond, time.Until(end))):
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !time.Now().Before(end) {
				break
			}
			file, err = create()
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: exclusive OWNER creation: %v", ErrNotOwner, err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	active := &fileActivation{file: file, path: path, info: info}
	if _, err = file.WriteString("pid=" + strconv.Itoa(os.Getpid()) + "\nNo automatic takeover. Prove the previous process is stopped before removing this file.\n"); err != nil {
		active.Close()
		return nil, err
	}
	if err = file.Sync(); err != nil {
		active.Close()
		return nil, err
	}
	return active, nil
}

func (active *fileActivation) Check() error {
	if active == nil || active.file == nil {
		return ErrNotOwner
	}
	info, err := os.Stat(active.path)
	if err != nil || !os.SameFile(info, active.info) {
		return ErrNotOwner
	}
	return nil
}

func (active *fileActivation) Close() error {
	if active == nil || active.file == nil {
		return nil
	}
	check := active.Check()
	err := active.file.Close()
	active.file = nil
	if check != nil {
		return check
	}
	if err != nil {
		return err
	}
	return os.Remove(active.path)
}

type storeLine struct {
	Prior spec.Hash `json:"prior"`
	State State     `json:"state"`
	Hash  spec.Hash `json:"hash"`
}

// deltaLine is an operational carrier, not a canonical world schema. The
// splice preserves exact typed JSON bytes, including saved proposal envelopes.
type deltaLine struct {
	Version   uint32    `json:"store_version"`
	Prior     spec.Hash `json:"prior"`
	Revision  uint64    `json:"revision"`
	Base      spec.Hash `json:"base"`
	Prefix    int       `json:"prefix"`
	Suffix    int       `json:"suffix"`
	Insert    []byte    `json:"insert"`
	StateHash spec.Hash `json:"state_hash"`
	Hash      spec.Hash `json:"hash"`
}

func deltaFormat(version uint32) bool {
	return version == DeltaJournalVersion || populationJournal(version)
}

func populationJournal(version uint32) bool {
	return version == PopulationJournalVersion || version == ResidentJournalVersion
}

func deltaState(state State) ([]byte, error) {
	return sizedDeltaState(state, 0)
}

func sizedDeltaState(state State, previousBytes int) ([]byte, error) {
	return sizedDeltaStateWithSpare(state, previousBytes, nil)
}

func sizedDeltaStateWithSpare(state State, previousBytes int, spare []byte) ([]byte, error) {
	if state.Revision == 0 {
		return nil, nil
	}
	state.Revision = 0
	var raw []byte
	var err error
	if state.Config.StoreFormat == ResidentJournalVersion {
		raw, err = encodeResidentState(state, previousBytes)
	} else if state.Config.StoreFormat == PopulationJournalVersion {
		raw, err = encodePopulationState(state)
	} else if state.Config.StoreFormat == DeltaJournalVersion && spare != nil {
		buffer := bytes.NewBuffer(spare[:0])
		err = json.NewEncoder(buffer).Encode(state)
		if err == nil {
			raw = buffer.Bytes()
			raw = raw[:len(raw)-1] // Encoder adds one trailing newline.
		}
	} else {
		raw, err = json.Marshal(state)
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > maximumDeltaStateBytes {
		return nil, fmt.Errorf("%w: reconstructed operational state budget exhausted", ErrHeld)
	}
	return raw, nil
}

func encodeDelta(prior spec.Hash, previous, next State) ([]byte, spec.Hash, error) {
	line, digest, _, err := frameDelta(prior, previous, next, deltaWriteBase{})
	return line, digest, err
}

// deltaWriteBase is the complete, owned wire from one successful private
// append. It is empty for callers that must derive the prior state as usual.
type deltaWriteBase struct {
	wire  []byte
	hash  spec.Hash
	spare []byte // Independently owned, formerly synced wire; never aliases wire.
}

// frameDelta also returns the complete State bytes a reopen will decode.
func frameDelta(prior spec.Hash, previous, next State, base deltaWriteBase) ([]byte, spec.Hash, deltaWriteBase, error) {
	if base.wire == nil {
		wire, err := deltaState(previous)
		if err != nil {
			return nil, "", deltaWriteBase{}, err
		}
		base.wire = wire
	}
	before := base.wire
	raw, err := sizedDeltaStateWithSpare(next, len(before), base.spare)
	if err != nil {
		return nil, "", deltaWriteBase{}, err
	}
	prefix := 0
	for prefix < len(before) && prefix < len(raw) && before[prefix] == raw[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(before)-prefix && suffix < len(raw)-prefix && before[len(before)-suffix-1] == raw[len(raw)-suffix-1] {
		suffix++
	}
	if base.hash == "" {
		base.hash = spec.DigestOf(before)
	}
	record := deltaLine{Version: next.Config.StoreFormat, Prior: prior, Revision: next.Revision,
		Base: base.hash, Prefix: prefix, Suffix: suffix, Insert: raw[prefix : len(raw)-suffix], StateHash: spec.DigestOf(raw)}
	sealed, err := json.Marshal(record)
	if err != nil {
		return nil, "", deltaWriteBase{}, err
	}
	record.Hash = spec.DigestOf(sealed)
	line, err := json.Marshal(record)
	if err != nil {
		return nil, "", deltaWriteBase{}, err
	}
	if len(line) > maximumDeltaLineBytes {
		return nil, "", deltaWriteBase{}, fmt.Errorf("%w: encoded operational record budget exhausted", ErrHeld)
	}
	return line, record.Hash, deltaWriteBase{wire: raw, hash: record.StateHash}, nil
}

// deltaReplayBase owns the canonical wire verified in this read. Only a plain
// load, or a read-only internal v2 projection, may carry it to the next line.
type deltaReplayBase struct {
	attempts  []int // opening bracket, commas and closing bracket of the last phase's attempts
	wire      []byte
	spare     []byte // previous buffer, never the one currently being checked
	hash      spec.Hash
	projected bool
}

// An exact, unique serialization identifies the array in a verified
// State. Offsets survive only while the splice changes one item in this
// array. No offsets come from the journal, and none persist across reads.
func locateAttempts(base []byte, attempts []resident.Record) []int {
	if len(attempts) == 0 || len(attempts) > MaximumPopulationResidents {
		return nil
	}
	data, err := json.Marshal(attempts)
	if err != nil {
		return nil
	}
	start := bytes.Index(base, data)
	if start < 0 || bytes.Contains(base[start+1:], data) {
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(data, &items) != nil {
		return nil
	}
	at := []int{start}
	for _, item := range items {
		start += 1 + len(item)
		at = append(at, start)
	}
	return at
}

// Check just the changed value at its original JSON depth. Arrays and
// objects count equally towards the decoder's nesting limit. Unchanged
// siblings were checked at this depth in the previous exact wire.
func exactNested(part []byte, depth int, dst any) bool {
	check := make([]byte, len(part)+2*depth)
	copy(check[depth:], part)
	for i := range depth {
		check[i], check[len(check)-1-i] = '[', ']'
	}
	return json.Valid(check) && json.Unmarshal(part, dst) == nil && equalBytesValue(dst, part)
}

// Only accept edits bounded by two verified delimiters, or one append
// just inside the closing bracket. A changed layout drops the index.
func replayOneAttempt(previous State, base *deltaReplayBase, raw []byte, record deltaLine) (State, []int) {
	last := len(previous.Phases) - 1
	if last < 0 || previous.Phases[last].Hold != nil || previous.Phases[last].Status == PhaseComplete {
		return State{}, nil
	}
	attempts := previous.Phases[last].Attempts
	at := base.attempts
	if at == nil {
		at = locateAttempts(base.wire, attempts)
	}
	if len(at) != len(attempts)+1 {
		return State{}, nil
	}
	i := len(attempts)
	if record.Prefix == at[i] && record.Suffix == len(base.wire)-at[i] &&
		len(record.Insert) > 1 && record.Insert[0] == ',' && i < MaximumPopulationResidents {
		// Inserting immediately before the closing bracket. The new comma
		// takes its place, and the bracket moves to the end of the insert.
		at = append(slices.Clip(at), at[i])
	} else {
		i = 0
		for i < len(attempts) && at[i+1] < record.Prefix {
			i++
		}
		if i == len(attempts) || record.Prefix <= at[i] || record.Suffix < len(base.wire)-at[i+1] {
			return State{}, nil
		}
	}
	delta := len(raw) - len(base.wire)
	var item resident.Record
	// State -> phases -> PhaseRecord -> attempts.
	if !exactNested(raw[at[i]+1:at[i+1]+delta], 4, &item) {
		return State{}, nil
	}
	next := previous
	next.Revision = 0
	next.Phases = slices.Clone(previous.Phases)
	updated := make([]resident.Record, len(at)-1)
	copy(updated, attempts)
	updated[i] = item
	next.Phases[last].Attempts = updated
	// Do not advance the old offsets if a later transition check fails.
	at = slices.Clone(at)
	for k := i + 1; k < len(at); k++ {
		at[k] += delta
	}
	return next, at
}

// The last phase has an exact encoding in the previous, verified State.
// It must occur only once: the very same object can also occur inside
// somebody else's raw JSON. Reuse the rest only when the splice leaves
// everything on both sides intact. Otherwise decode the whole State.
func replayLastPhase(previous State, base, raw []byte, record deltaLine) (State, bool) {
	last := len(previous.Phases) - 1
	// Target active checkpoints. Don't encode a large held diagnostic or
	// a completed phase merely to locate it for an unrelated revision.
	if (previous.WorkAuthority != nil && record.Version != DeltaJournalVersion) || last < 0 || previous.Phases[last].Hold != nil || previous.Phases[last].Status == PhaseComplete {
		return State{}, false
	}
	old, err := json.Marshal(&previous.Phases[last])
	if err != nil {
		return State{}, false
	}
	start := bytes.Index(base, old)
	if start < 0 || start > record.Prefix || bytes.Contains(base[start+1:], old) {
		return State{}, false
	}
	tail := len(base) - start - len(old)
	// A value can be shallow enough on its own but too deep inside State.
	if tail > record.Suffix {
		return State{}, false
	}
	part := raw[start : len(raw)-tail]
	var phase PhaseRecord
	if !exactNested(part, 2, &phase) {
		return State{}, false
	}
	next := previous
	next.Revision = 0
	next.Phases = slices.Clone(previous.Phases)
	next.Phases[last] = phase
	return next, true
}

func decodeDelta(line []byte, prior spec.Hash, previous State, fixedConfig []byte, checkedBase *deltaReplayBase) (State, spec.Hash, error) {
	if len(line) > maximumDeltaLineBytes {
		return State{}, "", fmt.Errorf("%w: oversized operational delta", ErrConflict)
	}
	var record deltaLine
	if err := json.Unmarshal(line, &record); err != nil {
		err = operationDecodeCause(line, new(deltaLine), err)
		return State{}, "", fmt.Errorf("%w: malformed operational delta: %v", ErrConflict, err)
	}
	if !deltaFormat(record.Version) || (previous.Revision > 0 && previous.Config.StoreFormat != record.Version) ||
		previous.Revision == ^uint64(0) || record.Revision != previous.Revision+1 || record.Prior != prior {
		return State{}, "", rejectDeltaLine(line, "operational delta chain")
	}
	sealed := record
	sealed.Hash = ""
	rawSeal, err := json.Marshal(sealed)
	if err != nil || !matchesOperationSeal(rawSeal, line, record.Hash) {
		return State{}, "", rejectDeltaLine(line, "operational delta seal")
	}
	var base []byte
	var baseHash spec.Hash
	if checkedBase != nil && previous.Revision > 0 {
		base, baseHash = checkedBase.wire, checkedBase.hash
	} else {
		base, err = deltaState(previous)
		if err != nil {
			return State{}, "", fmt.Errorf("%w: operational delta base", ErrConflict)
		}
		baseHash = spec.DigestOf(base)
	}
	if baseHash != record.Base {
		return State{}, "", fmt.Errorf("%w: operational delta base", ErrConflict)
	}
	// Check each subtraction before sizing or slicing; forged integers must not
	// wrap an allocation or admit a different previous state as their base.
	if record.Prefix < 0 || record.Prefix > len(base) || record.Suffix < 0 || record.Suffix > len(base)-record.Prefix ||
		record.Prefix > maximumDeltaStateBytes || record.Suffix > maximumDeltaStateBytes-record.Prefix || len(record.Insert) > maximumDeltaStateBytes-record.Prefix-record.Suffix {
		return State{}, "", fmt.Errorf("%w: operational delta splice bounds", ErrConflict)
	}
	// Keep only two alternating, bounded buffers during a private read.
	// The current base must stay intact for splice and locality checks.
	var raw []byte
	if checkedBase != nil {
		raw = checkedBase.spare[:0]
	}
	size := record.Prefix + len(record.Insert) + record.Suffix
	if size > cap(raw) {
		raw = make([]byte, 0, min(maximumDeltaStateBytes, max(size, 2*cap(raw))))
	}
	raw = append(raw, base[:record.Prefix]...)
	raw = append(raw, record.Insert...)
	raw = append(raw, base[len(base)-record.Suffix:]...)
	if spec.DigestOf(raw) != record.StateHash {
		return State{}, "", fmt.Errorf("%w: reconstructed operational state hash", ErrConflict)
	}
	var state State
	var located []int
	if record.Version == ResidentJournalVersion {
		state, located, err = decodeResidentState(raw, base, previous, checkedBase, record)
	} else {
		// A checked base can prove that a local edit left the rest of State
		// intact. An ambiguous edit still needs the full exact round trip.
		var local bool
		if checkedBase != nil && previous.Revision > 0 {
			workV2 := record.Version == DeltaJournalVersion && previous.WorkAuthority != nil
			if workV2 {
				state, located = replayOneAttempt(previous, checkedBase, raw, record)
				local = located != nil
			} else if !checkedBase.projected && record.Version == PopulationJournalVersion && previous.WorkAuthority == nil {
				state, local = replayPopulationAppend(previous, base, raw, record.Prefix)
				if !local {
					state, located = replayOneAttempt(previous, checkedBase, raw, record)
					local = located != nil
				}
			}
			if !local && (record.Version == DeltaJournalVersion || (!checkedBase.projected && previous.WorkAuthority == nil)) {
				state, local = replayLastPhase(previous, base, raw, record)
			}
		}
		if !local {
			if record.Version == PopulationJournalVersion {
				state, err = decodePopulationState(raw)
			} else if err = json.Unmarshal(raw, &state); err == nil && !equalBytesValue(state, raw) {
				err = ErrConflict
			}
		}
	}
	if err != nil || state.Revision != 0 || state.Version != StateVersion || state.Config.StoreFormat != record.Version {
		return State{}, "", fmt.Errorf("%w: reconstructed operational state", ErrConflict)
	}
	if previous.Revision > 0 && (state.ConfigDigest != previous.ConfigDigest || !equalDeltaConfig(state.Config, fixedConfig) || state.RunID != previous.RunID || state.Scripture != previous.Scripture) {
		return State{}, "", fmt.Errorf("%w: operational delta changes pinned installation", ErrConflict)
	}
	state.Revision = record.Revision
	if populationJournal(record.Version) && populationMemoryStep(previous, state) != nil {
		return State{}, "", fmt.Errorf("%w: population memory transition", ErrConflict)
	}
	if checkedBase != nil {
		checkedBase.wire, checkedBase.spare, checkedBase.hash, checkedBase.attempts = raw, base, record.StateHash, located
	}
	return state, record.Hash, nil
}

func equalDeltaConfig(config Config, fixed []byte) bool {
	encoded, err := spec.CanonicalBytes(config)
	return err == nil && bytes.Equal(encoded, fixed)
}

type fileStore struct {
	telemetry *diagnostics.Hub
	file      *os.File
	state     State
	head      spec.Hash
	bytes     int64
	failed    bool
	writeBase deltaWriteBase
}

func readBounded(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	raw, err := readBoundedFrom(file)
	if closeErr := file.Close(); closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	return raw, err
}

func readBoundedFrom(file io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(file, maximumJournalBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maximumJournalBytes {
		return nil, fmt.Errorf("%w: journal exceeds %d bytes", ErrInvalid, maximumJournalBytes)
	}
	return raw, nil
}

func loadStore(path string) (State, spec.Hash, int64, error) {
	return loadStoreProjected(path, nil)
}

// A general projection gets the existing callback semantics: the next base
// is always derived from the State after the callback.
func loadStoreProjected(path string, project func(State) error) (State, spec.Hash, int64, error) {
	return readOperations(path, project, nil, false)
}

// The internal work and service projections neither mutate a cut nor
// retain it without a detached copy. Only their v2 read uses owned wire.
func loadStoreReadOnlyV2Projection(path string, project func(State) error) (State, spec.Hash, int64, error) {
	return readOperations(path, project, nil, true)
}

func readOperations(path string, project func(State) error, physical io.Writer, readOnlyV2 bool) (State, spec.Hash, int64, error) {
	state, head, length, err := replayOperations(project, readOnlyV2, func(apply func([]byte) error) (int64, error) {
		return walkOperations(path, project != nil, physical, apply)
	})
	if err != nil {
		return State{}, "", 0, err
	}
	if length == 0 {
		return State{}, spec.ZeroDigest, 0, nil
	}
	return state, head, length, nil
}

// Replay does not expose a revision until its whole record and transition
// have passed. The reader decides whether a failed tail can expose that cut.
func replayOperations(project func(State) error, readOnlyV2 bool, walk func(func([]byte) error) (int64, error)) (State, spec.Hash, int64, error) {
	state := State{}
	head := spec.ZeroDigest
	var fixedDeltaConfig []byte
	base := deltaReplayBase{projected: project != nil}
	apply := func(line []byte) error {
		// A line ending is transport, not record content. The same journal
		// stored with LF and checked out with CRLF is one and the same
		// journal, and both must seal. Exactly one trailing CR is dropped, so a
		// record is still required to be byte-exact apart from its terminator:
		// "\r\r" survives the trim and still fails equalBytesValue.
		line = bytes.TrimSuffix(line, carriageReturn)
		if len(line) == 0 {
			return fmt.Errorf("%w: blank operational record", ErrConflict)
		}
		var record storeLine
		var header struct {
			Version uint32 `json:"store_version"`
		}
		if err := json.Unmarshal(line, &header); err != nil {
			return fmt.Errorf("%w: malformed operational header", ErrHeld)
		}
		if header.Version != 0 {
			if !deltaFormat(header.Version) || (state.Revision > 0 && state.Config.StoreFormat != header.Version) {
				return fmt.Errorf("%w: unsupported or mixed operational format", ErrConflict)
			}
			previous := state
			var checkedBase *deltaReplayBase
			if project == nil || (readOnlyV2 && header.Version == DeltaJournalVersion) {
				checkedBase = &base
			}
			next, nextHead, err := decodeDelta(line, head, previous, fixedDeltaConfig, checkedBase)
			if err != nil {
				return err
			}
			if err := serviceBindingStep(previous, next); err != nil {
				return err
			}
			state, head = next, nextHead
			if previous.Revision == 0 {
				// Every later delta checks the same canonical config.
				// A first record that cannot render it still opens alone,
				// as before, and cannot match a subsequent config.
				fixedDeltaConfig, _ = spec.CanonicalBytes(state.Config)
			}
			if project != nil {
				return project(state)
			}
			return nil
		}
		if err := json.Unmarshal(line, &record); err != nil {
			return rejectStoreLine(line, "", err)
		}
		if record.Prior != head || record.State.Version != StateVersion || state.Revision == ^uint64(0) || record.State.Revision != state.Revision+1 || record.State.Config.StoreFormat != 0 || state.Config.StoreFormat != 0 {
			return rejectStoreLine(line, "operational revision chain", nil)
		}
		sealed := record
		sealed.Hash = ""
		rawSeal, err := json.Marshal(sealed)
		if err != nil || !matchesOperationSeal(rawSeal, line, record.Hash) {
			return rejectStoreLine(line, "operational seal", nil)
		}
		if err := serviceBindingStep(state, record.State); err != nil {
			return err
		}
		state = record.State
		head = record.Hash
		if project != nil {
			return project(state)
		}
		return nil
	}
	length, err := walk(apply)
	return state, head, length, err
}

// Both operational carriers place Hash last. Reconstruct the exact wire
// comparison from the encoding used for its digest instead of encoding the
// whole record again. Unknown or duplicate fields cannot survive this check.
func matchesOperationSeal(seal, line []byte, hash spec.Hash) bool {
	const end = `"}`
	if !bytes.HasSuffix(seal, []byte(`,"hash":""}`)) || len(line) != len(seal)+len(hash) {
		return false
	}
	cut := len(seal) - len(end)
	return bytes.Equal(line[:cut], seal[:cut]) && string(line[cut:len(line)-len(end)]) == string(hash) &&
		bytes.HasSuffix(line, []byte(end)) && spec.DigestOf(seal) == hash
}

// Decode straight from the existing line on success. A streaming decoder would
// allocate another line-sized buffer. If anything disagrees with the exact
// encoding, recover the original strict decoder's error class and detail.
func operationDecodeCause(line []byte, dst any, fallback error) error {
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	return fallback
}

func rejectDeltaLine(line []byte, detail string) error {
	if err := operationDecodeCause(line, new(deltaLine), nil); err != nil {
		return fmt.Errorf("%w: malformed operational delta: %v", ErrConflict, err)
	}
	return fmt.Errorf("%w: %s", ErrConflict, detail)
}

func rejectStoreLine(line []byte, detail string, decodeErr error) error {
	if err := operationDecodeCause(line, new(storeLine), decodeErr); err != nil {
		return fmt.Errorf("%w: malformed operational journal: %v", ErrHeld, err)
	}
	return fmt.Errorf("%w: %s", ErrConflict, detail)
}

// A projection may observe a cut, so its entire physical input must still
// pass before the first callback. An ordinary read publishes only at EOF.
func walkOperations(path string, projected bool, physical io.Writer, apply func([]byte) error) (int64, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var input io.Reader = file
	if physical != nil {
		input = io.TeeReader(file, physical)
	}
	if !projected {
		if size := operationReadWindow(file); size != 0 {
			defer file.Close()
			return readPrivateOperations(input, size, apply)
		}
	}
	raw, err := readBoundedFrom(input)
	file.Close()
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		return 0, fmt.Errorf("%w: operational journal has a torn tail; bytes preserved", ErrHeld)
	}
	length := int64(len(raw))
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte{'\n'})
		if err := apply(line); err != nil {
			return 0, err
		}
		raw = rest
	}
	return length, nil
}

// A suspect tail selects the original bounded read, not a refusal. The
// hint never sets the extent. Keep a modest window for larger logs: tiny
// buffers leave the decoder running frequent collections on long resumes.
func operationReadWindow(file *os.File) int {
	const small, large = 64 << 10, 4 << 20
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return small
	}
	if info.Size() > maximumJournalBytes {
		return 0
	}
	var last [1]byte
	if n, err := file.ReadAt(last[:], info.Size()-1); err == nil && n == 1 && last[0] != '\n' {
		return 0
	}
	return min(large, max(small, int(info.Size())/2))
}

// No intermediate result escapes this read. The whole file's physical
// errors (I/O, size, termination) still outrank any earlier record error.
func readPrivateOperations(input io.Reader, window int, apply func([]byte) error) (int64, error) {
	r := bufio.NewReaderSize(io.LimitReader(input, maximumJournalBytes+1), window)
	var length int64
	var failure error
	for {
		row, err := operationLine(r)
		length += int64(len(row))
		if err != nil {
			switch {
			case errors.Is(err, os.ErrNotExist):
				return 0, nil
			case err != io.EOF:
				return 0, err
			case length > maximumJournalBytes:
				return 0, fmt.Errorf("%w: journal exceeds %d bytes", ErrInvalid, maximumJournalBytes)
			case len(row) != 0:
				return 0, fmt.Errorf("%w: operational journal has a torn tail; bytes preserved", ErrHeld)
			}
			return length, failure
		}
		if failure == nil && length <= maximumJournalBytes {
			failure = apply(row[:len(row)-1])
		}
	}
}

// A complete buffered line needs no copy. The returned bytes are borrowed
// only until the next read. ReadBytes also accepts rows wider than the buffer.
func operationLine(r *bufio.Reader) ([]byte, error) {
	if buffered, _ := r.Peek(r.Buffered()); bytes.IndexByte(buffered, '\n') >= 0 {
		return r.ReadSlice('\n')
	}
	return r.ReadBytes('\n')
}

func equalBytesValue(value any, raw []byte) bool {
	encoded, err := json.Marshal(value)
	return err == nil && bytes.Equal(encoded, raw)
}

// A resumeImage lives inside one openActivated call under one OWNER. It
// carries no handle or right to write. The digest covers all physical bytes,
// including line endings, rather than just a revision, decoded state or head.
type resumeImage struct {
	state  State
	head   spec.Hash
	length int64
	digest []byte
}

func (image *resumeImage) read(path string, format uint32) (State, error) {
	if !populationJournal(format) {
		state, _, _, err := loadStore(path)
		return state, err
	}
	sum := sha256.New()
	state, head, length, err := readOperations(path, nil, sum, false)
	if err == nil {
		*image = resumeImage{state: state, head: head, length: length, digest: sum.Sum(nil)}
	}
	return state, err
}

// A population resume compares the actual append handle with the verified
// physical bytes. It never creates a missing carrier or adopts a changed one.
func (host *Host) openOperations(path string, image *resumeImage) error {
	if image.digest == nil {
		var err error
		host.disk, err = openStore(path)
		return err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	// From here openActivated's deferred Close owns the handle, even on
	// a failed read. A failed close must keep the OWNER sentinel.
	host.disk = &fileStore{file: file}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(file, image.length+1))
	if err != nil {
		return err
	}
	if n != image.length || !bytes.Equal(sum.Sum(nil), image.digest) {
		return fmt.Errorf("%w: operations changed during resume", ErrConflict)
	}
	host.disk.state, host.disk.head, host.disk.bytes = image.state, image.head, image.length
	return nil
}

func openStore(path string) (*fileStore, error) {
	state, head, length, err := loadStore(path)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	return &fileStore{file: file, state: state, head: head, bytes: length}, nil
}

func (store *fileStore) Load() (State, error) { return ownState(store.state), nil }
func (store *fileStore) Commit(expected uint64, next State) error {
	return store.commit(expected, next, ownState)
}

func (store *fileStore) commit(expected uint64, next State, copyState func(State) State) error {
	return store.commitCheckpoint(expected, next, copyState, false)
}

// Only Host.save gives the private file store an already normalized, detached
// checkpoint. Direct callers never seed or consume the preceding frame.
func (store *fileStore) commitOwned(expected uint64, next State) error {
	return store.commitCheckpoint(expected, next, copyCheckpoint, true)
}

func (store *fileStore) discardWriteBase() {
	if store != nil {
		store.writeBase = deltaWriteBase{}
	}
}

func (store *fileStore) commitCheckpoint(expected uint64, next State, copyState func(State) State, owned bool) error {
	var base deltaWriteBase
	if owned {
		base = store.writeBase
	}
	store.discardWriteBase()
	if err := serviceBindingStep(store.state, next); err != nil {
		return err
	}
	if store.failed || expected == ^uint64(0) || store.state.Revision != expected || next.Revision != expected+1 || next.Version != StateVersion ||
		(store.state.Revision > 0 && store.state.Config.StoreFormat != next.Config.StoreFormat) {
		return ErrConflict
	}
	if deltaFormat(next.Config.StoreFormat) {
		// An acknowledged delta must remain readable under the same installation.
		if store.state.Revision > 0 && (next.ConfigDigest != store.state.ConfigDigest || !equalValue(next.Config, store.state.Config) || next.RunID != store.state.RunID || next.Scripture != store.state.Scripture) {
			return fmt.Errorf("%w: operational delta changes pinned installation", ErrConflict)
		}
		if populationJournal(next.Config.StoreFormat) && populationMemoryStep(store.state, next) != nil {
			return fmt.Errorf("%w: population memory transition", ErrConflict)
		}
		encodingStarted := time.Now()
		raw, digest, framed, err := frameDelta(store.head, store.state, next, base)
		if err != nil {
			return err
		}
		// A reopen decodes these bytes, whatever copy function the caller
		// passed. The resident format frames a header and then its pairs,
		// whose records were each checked at State depth when appended.
		readable := framed.wire
		if next.Config.StoreFormat == ResidentJournalVersion {
			readable, _, _, _ = residentParts(readable)
		}
		if !json.Valid(readable) {
			cell, levels := deepestCell(next, "", 0)
			return tooDeep(cell, levels)
		}
		store.measured(diagnostics.OperationSerialization, encodingStarted, uint64(len(raw)))
		if err := store.appendRevision(next, raw, digest, copyState); err != nil {
			return err
		}
		// Only after Sync may the predecessor become scratch. Keep entire
		// allocations within the per-store bound, dropping the spare first.
		if owned && cap(framed.wire) <= maximumDeltaStateBytes {
			if next.Config.StoreFormat == DeltaJournalVersion && cap(base.wire) <= maximumDeltaStateBytes-cap(framed.wire) {
				framed.spare = base.wire[:0]
			}
			store.writeBase = framed
		}
		return nil
	}
	if next.Config.StoreFormat != 0 {
		return ErrConflict
	}
	encodingStarted := time.Now()
	state, err := readableCopy(copyState, next, "", 0)
	if err != nil {
		return err
	}
	record := storeLine{Prior: store.head, State: state}
	// Record.Proposal.Prayer is a byte-exact adapter envelope. Canonicalizing
	// the enclosing operational document would reorder its raw JSON fields.
	// Seal the exact typed JSON carrier bytes instead; no protocol hash changes.
	sealed, err := json.Marshal(record)
	digest := spec.DigestOf(sealed)
	if err != nil {
		return err
	}
	record.Hash = digest
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	// The line wraps the State once more than any copy of it does.
	if !json.Valid(raw) {
		cell, levels := deepestCell(next, "", 0)
		return tooDeep(cell, levels)
	}
	store.measured(diagnostics.OperationSerialization, encodingStarted, uint64(len(raw)))
	return store.appendRevision(next, raw, digest, copyState)
}

func (store *fileStore) appendRevision(next State, raw []byte, digest spec.Hash, copyState func(State) State) error {
	raw = append(raw, '\n')
	if store.bytes+int64(len(raw)) > maximumJournalBytes {
		return fmt.Errorf("%w: operational journal budget exhausted", ErrHeld)
	}
	appendStarted := time.Now()
	written, err := store.file.Write(raw)
	if err != nil || written != len(raw) {
		store.failed = true
		return fmt.Errorf("%w: operational append: %v", ErrUnknown, err)
	}
	if err := store.file.Sync(); err != nil {
		store.failed = true
		return err
	}
	store.measured(diagnostics.OperationAppendSync, appendStarted, uint64(len(raw)))
	store.state = copyState(next)
	store.head = digest
	store.bytes += int64(len(raw))
	return nil
}

// inspectedJournal copies before using CHRONOS's potentially mending reader.
// Even a malformed or torn original is never opened for append by diagnosis.
// The copy lives in a private temporary directory: a read-only check leaves the
// directory holding the original exactly as it found it.
func inspectedJournal(path string) (*chronos.Ledger, []byte, func() error, error) {
	noCleanup := func() error { return nil }
	raw, err := readBounded(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, noCleanup, nil
	}
	if err != nil {
		return nil, nil, noCleanup, err
	}
	scratch, err := os.MkdirTemp("", "origin-journal-inspection-")
	if err != nil {
		return nil, nil, noCleanup, err
	}
	copyPath := filepath.Join(scratch, "inspection.jsonl")
	cleanup := func() { os.RemoveAll(scratch) }
	if err = os.WriteFile(copyPath, raw, 0600); err != nil {
		cleanup()
		return nil, nil, noCleanup, err
	}
	stone, err := chronos.RecallFromJournal(copyPath)
	after, readErr := os.ReadFile(copyPath)
	if err != nil || readErr != nil || !bytes.Equal(raw, after) || (len(raw) > 0 && raw[len(raw)-1] != '\n') {
		failure := fmt.Errorf("%w: world journal malformed or torn; original preserved: %v", ErrHeld, err)
		if stone != nil {
			if closeErr := stone.Release(); closeErr != nil {
				failure = errors.Join(failure, closeErr)
			}
		}
		cleanup()
		return nil, raw, noCleanup, failure
	}
	return stone, raw, func() error {
		err := stone.Release()
		cleanup()
		return err
	}, nil
}

// InspectJournal reports storage evidence without opening the original for
// append. Successful inspection is not verification replay or phase completion.
func InspectJournal(path string) (HistoryMark, error) {
	stone, _, cleanup, err := inspectedJournal(path)
	defer cleanup()
	if err != nil {
		return HistoryMark{}, err
	}
	if stone == nil {
		return historyMark(nil), nil
	}
	return historyMark(stone.Deeds()), nil
}
