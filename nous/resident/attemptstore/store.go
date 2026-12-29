// Package attemptstore is the file-backed implementation of the resident
// attempt Checkpoint seam declared in nous/resident.
//
// It owns one attempt directory exclusively, validates every journal before
// admitting it, and appends, syncs and closes a complete JSON line before a
// checkpoint is acknowledged. One declared bound, maxJournalSize, governs both
// halves of that work: loading consumes no more than the bound, and an append
// that would push an already acknowledged history past it is refused before any
// byte is written, because the same store could not read that history back.
// The cistern and catchment examples exercise this storage contract.
//
// Two deliberate properties of this package:
//
//   - Refusal strings retain their original "cistern:" prefix because callers
//     match the text. The prefix does not limit the store to the cistern world.
//     The on-disk JSON Lines format is unchanged.
//   - This is not declared the final production-store choice. The power-loss
//     model, backup and restore, and recovery objectives remain open.
package attemptstore

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	attemptSuffix  = ".jsonl"
	hostLockName   = ".resident-attempts.lock"
	maxJournalSize = 8 << 20
)

// AttemptRepository exclusively owns one attempt directory. Every resident
// attempt producer for that directory must use this one owner so both RequestID
// and PrayerID reservations cover all journals in the process.
type AttemptRepository struct {
	seal      sync.Mutex
	directory string
	lockPath  string
	closed    bool
	poisoned  error
	requests  map[string]*AttemptJournal
	prayers   map[spec.PrayerID]string
}

// AttemptJournal is one append-only JSON-lines record of one logical attempt.
type AttemptJournal struct {
	repository *AttemptRepository
	path       string
	requestID  string
	prayerID   spec.PrayerID
	// bytes is this journal's acknowledged on-disk size, counted on load and after
	// each acknowledged append. It is what a reopen must read back under
	// maxJournalSize, so an append is refused when it would exceed that.
	bytes   int
	current *resident.Record
}

// OpenAttemptRepository takes an exclusive create-if-absent host lock, then
// validates every existing attempt journal before returning. A stale lock is
// deliberately not removed or repaired automatically.
func OpenAttemptRepository(directory string) (*AttemptRepository, error) {
	if strings.TrimSpace(directory) == "" {
		return nil, errors.New("cistern: attempt directory is empty")
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("cistern: create attempt directory: %w", err)
	}
	repository := &AttemptRepository{
		directory: directory,
		lockPath:  filepath.Join(directory, hostLockName),
		requests:  make(map[string]*AttemptJournal),
		prayers:   make(map[spec.PrayerID]string),
	}
	lock, err := os.OpenFile(repository.lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cistern: acquire exclusive attempt lock %s: %w", repository.lockPath, err)
	}
	lockText := []byte(fmt.Sprintf("pid=%d\n", os.Getpid()))
	written, writeErr := lock.Write(lockText)
	if writeErr == nil && written != len(lockText) {
		writeErr = io.ErrShortWrite
	}
	syncErr := lock.Sync()
	closeErr := lock.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return nil, fmt.Errorf("cistern: establish exclusive attempt lock: %w", err)
	}
	if err := repository.loadAll(nil); err != nil {
		if removeErr := os.Remove(repository.lockPath); removeErr != nil {
			return nil, errors.Join(err, fmt.Errorf("cistern: release lock after load refusal: %w", removeErr))
		}
		return nil, err
	}
	return repository, nil
}

// InspectAttemptHistory checks a quiescent attempt directory without taking
// ownership. It returns every decoded revision for the requested pairs that
// have journals. A visible writer or stale lock refuses the read. The result
// is neither a reservation nor a concurrent snapshot.
func InspectAttemptHistory(directory string, requests []resident.Request) (map[string][]resident.Record, error) {
	if strings.TrimSpace(directory) == "" {
		return nil, errors.New("cistern: attempt directory is empty")
	}
	lockPath := filepath.Join(directory, hostLockName)
	if err := requireAbsentLock(lockPath); err != nil {
		return nil, err
	}
	// Reuse the same reader and identity checks as a writable open. This
	// detached repository never leaves the function or takes a host lock.
	repository := &AttemptRepository{
		directory: directory,
		requests:  make(map[string]*AttemptJournal),
		prayers:   make(map[spec.PrayerID]string),
	}
	histories := make(map[string][]resident.Record, len(requests))
	for _, request := range requests {
		histories[request.RequestID] = nil
	}
	if err := repository.loadAll(histories); err != nil {
		return nil, err
	}
	for _, request := range requests {
		journal, err := repository.Journal(request.RequestID, request.PrayerID)
		if err != nil {
			return nil, err
		}
		if len(histories[request.RequestID]) == 0 {
			info, err := os.Lstat(journal.path)
			if err == nil {
				return nil, fmt.Errorf("cistern: attempt path %s is occupied by %s", journal.path, info.Mode())
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("cistern: inspect attempt path: %w", err)
			}
			delete(histories, request.RequestID)
		}
	}
	if err := requireAbsentLock(lockPath); err != nil {
		return nil, err
	}
	return histories, nil
}

func requireAbsentLock(path string) error {
	_, err := os.Lstat(path)
	if err == nil {
		return fmt.Errorf("cistern: attempt lock %s is present; directory must be quiescent", path)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cistern: inspect attempt lock: %w", err)
	}
	return nil
}

// A nonnil history map selects a read-only inspection; its keys select the
// journals whose full revisions the caller needs.
func (repository *AttemptRepository) loadAll(histories map[string][]resident.Record) error {
	entries, err := os.ReadDir(repository.directory)
	if err != nil {
		return fmt.Errorf("cistern: read attempt directory: %w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), attemptSuffix) {
			if histories != nil {
				info, err := entry.Info()
				if err != nil {
					return fmt.Errorf("cistern: inspect attempt journal %s: %w", entry.Name(), err)
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("cistern: attempt journal %s is not a regular file", entry.Name())
				}
			}
			paths = append(paths, filepath.Join(repository.directory, entry.Name()))
		}
	}
	sort.Strings(paths)
	for _, path := range paths {
		records, journalBytes, err := loadAttemptRecords(path)
		if err != nil {
			return err
		}
		first := records[0]
		requestID := first.Request.RequestID
		prayerID := first.Request.PrayerID
		if !safeJournalID(requestID) {
			return fmt.Errorf("cistern: journal %s carries an unsafe request identity %q", path, requestID)
		}
		if filepath.Base(path) != requestID+attemptSuffix {
			return fmt.Errorf("cistern: journal %s does not exactly match request %q", path, requestID)
		}
		requestKey := journalKey(requestID)
		if prior, exists := repository.requests[requestKey]; exists {
			return fmt.Errorf("cistern: request %q appears in both %s and %s", requestID, prior.path, path)
		}
		if prior, exists := repository.prayers[prayerID]; exists {
			return fmt.Errorf("cistern: prayer %q appears under requests %q and %q", prayerID, prior, requestID)
		}
		current := records[len(records)-1]
		repository.requests[requestKey] = &AttemptJournal{
			repository: repository, path: path, requestID: requestID, prayerID: prayerID,
			bytes: journalBytes, current: &current,
		}
		repository.prayers[prayerID] = requestID
		if _, requested := histories[requestID]; requested {
			histories[requestID] = records
		}
	}
	return nil
}

// Journal reserves both identities or returns the exact existing journal.
func (repository *AttemptRepository) Journal(requestID string, prayerID spec.PrayerID) (*AttemptJournal, error) {
	if repository == nil {
		return nil, errors.New("cistern: attempt repository is nil")
	}
	repository.seal.Lock()
	defer repository.seal.Unlock()
	if repository.closed {
		return nil, errors.New("cistern: attempt repository is closed")
	}
	if repository.poisoned != nil {
		return nil, repository.poisoned
	}
	if !safeJournalID(requestID) || prayerID == "" {
		return nil, errors.New("cistern: request or prayer identity is invalid")
	}
	requestKey := journalKey(requestID)
	if existing, found := repository.requests[requestKey]; found {
		if existing.prayerID != prayerID {
			return nil, fmt.Errorf("cistern: request %q is already reserved for prayer %q", requestID, existing.prayerID)
		}
		if existing.requestID != requestID {
			return nil, fmt.Errorf("cistern: request %q aliases reserved request %q on case-insensitive filesystems", requestID, existing.requestID)
		}
		return existing, nil
	}
	if owner, found := repository.prayers[prayerID]; found {
		return nil, fmt.Errorf("cistern: prayer %q is already reserved by request %q", prayerID, owner)
	}
	journal := &AttemptJournal{
		repository: repository, path: filepath.Join(repository.directory, requestID+attemptSuffix),
		requestID: requestID, prayerID: prayerID,
	}
	repository.requests[requestKey] = journal
	repository.prayers[prayerID] = requestID
	return journal, nil
}

// Checkpoint implements resident.Checkpoint with revision CAS and a complete,
// appended, synced, closed JSON line before acknowledgement. An append that would
// push the acknowledged journal past maxJournalSize is refused before any byte is
// written, because a reopen could not read an acknowledged history back.
func (journal *AttemptJournal) Checkpoint(expectedRevision uint64, next resident.Record) error {
	if journal == nil || journal.repository == nil {
		return errors.New("cistern: attempt journal is nil")
	}
	repository := journal.repository
	repository.seal.Lock()
	defer repository.seal.Unlock()
	if repository.closed {
		return errors.New("cistern: attempt repository is closed")
	}
	if repository.poisoned != nil {
		return repository.poisoned
	}
	if next.Request.RequestID != journal.requestID || next.Request.PrayerID != journal.prayerID {
		return fmt.Errorf("cistern: checkpoint identities differ from reserved request %q prayer %q", journal.requestID, journal.prayerID)
	}
	if err := validateStoredRecord(next); err != nil {
		return err
	}
	if journal.current == nil {
		if expectedRevision != 0 || next.Revision != 1 || next.Phase != resident.PhasePrepared {
			return fmt.Errorf("cistern: create expects prepared revision 1, got expected=%d revision=%d phase=%s",
				expectedRevision, next.Revision, next.Phase)
		}
	} else {
		if expectedRevision != journal.current.Revision || next.Revision != expectedRevision+1 {
			return fmt.Errorf("cistern: stale checkpoint has=%d expected=%d next=%d",
				journal.current.Revision, expectedRevision, next.Revision)
		}
		if err := sameImmutable(*journal.current, next); err != nil {
			return err
		}
		if !validStoredTransition(journal.current.Phase, next.Phase) {
			return fmt.Errorf("cistern: invalid attempt transition %s -> %s", journal.current.Phase, next.Phase)
		}
	}
	line, err := json.Marshal(next)
	if err != nil {
		return fmt.Errorf("cistern: encode checkpoint: %w", err)
	}
	// Encoding checks each raw value on its own. A reopen decodes the whole
	// line, so ask the reader before the first byte is written.
	if !json.Valid(line) {
		return fmt.Errorf("cistern: checkpoint cannot be read back: %s", deepestCell(next))
	}
	line = append(line, '\n')
	if journal.bytes+len(line) > maxJournalSize {
		return fmt.Errorf("cistern: %s would exceed %d bytes", journal.path, maxJournalSize)
	}
	file, err := os.OpenFile(journal.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("cistern: open checkpoint journal: %w", err)
	}
	written, writeErr := file.Write(line)
	if writeErr == nil && written != len(line) {
		writeErr = io.ErrShortWrite
	}
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		repository.poisoned = fmt.Errorf("cistern: checkpoint persistence is uncertain: %w", err)
		return repository.poisoned
	}
	owned, err := copyRecord(next)
	if err != nil {
		repository.poisoned = fmt.Errorf("cistern: persisted checkpoint cannot be owned: %w", err)
		return repository.poisoned
	}
	journal.bytes += len(line)
	journal.current = &owned
	return nil
}

// deepestCell names the free-form field that reaches furthest down the line.
// Each count starts with the containers above the field.
func deepestCell(record resident.Record) string {
	cell, levels := "percept.observation", 2+rawDepth(record.Percept.Observation)
	for index, choice := range record.Request.Choices {
		if total := 4 + rawDepth(choice.Payload); total > levels {
			cell, levels = fmt.Sprintf("request.choices[%d].payload", index), total
		}
	}
	if record.Proposal != nil {
		if total := 2 + rawDepth(record.Proposal.Prayer); total > levels {
			cell, levels = "proposal.prayer", total
		}
	}
	return fmt.Sprintf("%s reaches %d levels", cell, levels)
}

func rawDepth(raw []byte) (deepest int) {
	depth, quoted := 0, false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[' || c == '{':
			depth++
			deepest = max(deepest, depth)
		case c == ']' || c == '}':
			depth--
		}
	}
	return deepest
}

// Latest returns an owned copy of the last fully acknowledged record.
func (journal *AttemptJournal) Latest() (resident.Record, bool, error) {
	if journal == nil || journal.repository == nil {
		return resident.Record{}, false, errors.New("cistern: attempt journal is nil")
	}
	repository := journal.repository
	repository.seal.Lock()
	defer repository.seal.Unlock()
	if repository.closed {
		return resident.Record{}, false, errors.New("cistern: attempt repository is closed")
	}
	if journal.current == nil {
		return resident.Record{}, false, nil
	}
	owned, err := copyRecord(*journal.current)
	return owned, err == nil, err
}

// Close releases the process lock. A failed removal leaves a stale lock that a
// later operator must investigate and remove explicitly.
func (repository *AttemptRepository) Close() error {
	if repository == nil {
		return nil
	}
	repository.seal.Lock()
	defer repository.seal.Unlock()
	if repository.closed {
		return nil
	}
	if err := os.Remove(repository.lockPath); err != nil {
		return fmt.Errorf("cistern: release exclusive attempt lock: %w", err)
	}
	repository.closed = true
	return nil
}

func loadAttemptRecords(path string) ([]resident.Record, int, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, fmt.Errorf("cistern: read %s: %w", path, err)
	}
	raw, withinLimit, readErr := readJournalBounded(file, maxJournalSize)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return nil, 0, fmt.Errorf("cistern: read %s: %w", path, err)
	}
	if !withinLimit {
		return nil, 0, fmt.Errorf("cistern: %s exceeds %d bytes", path, maxJournalSize)
	}
	if len(raw) == 0 {
		return nil, 0, fmt.Errorf("cistern: %s is an empty ambiguous journal", path)
	}
	if raw[len(raw)-1] != '\n' {
		return nil, 0, fmt.Errorf("cistern: %s has a torn final line", path)
	}
	lines := bytes.Split(raw[:len(raw)-1], []byte{'\n'})
	records := make([]resident.Record, len(lines))
	for index, line := range lines {
		if len(line) == 0 {
			return nil, 0, fmt.Errorf("cistern: %s line %d is empty", path, index+1)
		}
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&records[index]); err != nil {
			return nil, 0, fmt.Errorf("cistern: %s line %d: %w", path, index+1, err)
		}
		if err := expectJSONEnd(decoder); err != nil {
			return nil, 0, fmt.Errorf("cistern: %s line %d: %w", path, index+1, err)
		}
		if err := validateStoredRecord(records[index]); err != nil {
			return nil, 0, fmt.Errorf("cistern: %s line %d: %w", path, index+1, err)
		}
		if records[index].Revision != uint64(index+1) {
			return nil, 0, fmt.Errorf("cistern: %s line %d carries revision %d", path, index+1, records[index].Revision)
		}
		if index == 0 {
			if records[index].Phase != resident.PhasePrepared {
				return nil, 0, fmt.Errorf("cistern: %s does not begin prepared", path)
			}
			continue
		}
		if err := sameImmutable(records[0], records[index]); err != nil {
			return nil, 0, fmt.Errorf("cistern: %s line %d: %w", path, index+1, err)
		}
		if !validStoredTransition(records[index-1].Phase, records[index].Phase) {
			return nil, 0, fmt.Errorf("cistern: %s line %d has invalid transition %s -> %s",
				path, index+1, records[index-1].Phase, records[index].Phase)
		}
	}
	return records, len(raw), nil
}

// readJournalBounded consumes at most limit+1 bytes from source: the declared
// journal bound plus one sentinel byte, which is enough to tell a journal ending
// inside the bound from one that continues past it. A reader is therefore never
// asked for the rest of an oversized journal, and the returned bytes are a whole
// journal only when withinLimit is true. The bound itself is inclusive.
func readJournalBounded(source io.Reader, limit int) ([]byte, bool, error) {
	raw, err := io.ReadAll(io.LimitReader(source, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	return raw, len(raw) <= limit, nil
}

func expectJSONEnd(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func validateStoredRecord(record resident.Record) error {
	if record.Version != resident.RecordVersion || record.Revision == 0 || record.InputHash == "" ||
		record.RunID == "" || record.Scripture == "" || record.Request.RequestID == "" || record.Request.PrayerID == "" {
		return errors.New("checkpoint lacks version, revision, identity, or input hash")
	}
	switch record.Phase {
	case resident.PhasePrepared:
		if record.Revision != 1 {
			return errors.New("prepared checkpoint is not revision 1")
		}
	case resident.PhaseProviderStarted:
		if record.Revision != 2 {
			return errors.New("provider-started checkpoint is not revision 2")
		}
	case resident.PhaseProposed:
		if record.Revision != 3 {
			return errors.New("proposed checkpoint is not revision 3")
		}
	case resident.PhaseSubmissionStarted:
		if record.Revision != 4 {
			return errors.New("submission-started checkpoint is not revision 4")
		}
	case resident.PhaseSubmitted:
		if record.Revision != 5 {
			return errors.New("submitted checkpoint is not revision 5")
		}
	case resident.PhaseStopped:
		if record.Revision < 2 || record.Revision > 5 {
			return errors.New("stopped checkpoint has impossible revision")
		}
	default:
		return fmt.Errorf("unknown checkpoint phase %q", record.Phase)
	}
	return nil
}

func validStoredTransition(from, to resident.Phase) bool {
	switch from {
	case resident.PhasePrepared:
		return to == resident.PhaseProviderStarted || to == resident.PhaseStopped
	case resident.PhaseProviderStarted:
		return to == resident.PhaseProposed || to == resident.PhaseStopped
	case resident.PhaseProposed:
		return to == resident.PhaseSubmissionStarted || to == resident.PhaseStopped
	case resident.PhaseSubmissionStarted:
		return to == resident.PhaseSubmitted || to == resident.PhaseStopped
	default:
		return false
	}
}

func sameImmutable(left, right resident.Record) error {
	type immutable struct {
		Version        uint32
		RunID          spec.RunID
		Scripture      spec.Hash
		Request        resident.Request
		ExpectedMoment spec.WorldMoment
		Percept        spec.Percept
		InputHash      spec.Hash
	}
	leftHash, err := spec.CanonicalDigest(immutable{
		left.Version, left.RunID, left.Scripture, left.Request, left.ExpectedMoment, left.Percept, left.InputHash,
	})
	if err != nil {
		return fmt.Errorf("seal prior immutable input: %w", err)
	}
	rightHash, err := spec.CanonicalDigest(immutable{
		right.Version, right.RunID, right.Scripture, right.Request, right.ExpectedMoment, right.Percept, right.InputHash,
	})
	if err != nil {
		return fmt.Errorf("seal next immutable input: %w", err)
	}
	if leftHash != rightHash {
		return errors.New("immutable attempt input changed")
	}
	return nil
}

func copyRecord(record resident.Record) (resident.Record, error) {
	raw, err := json.Marshal(record)
	if err != nil {
		return resident.Record{}, err
	}
	var owned resident.Record
	if err := json.Unmarshal(raw, &owned); err != nil {
		return resident.Record{}, err
	}
	return owned, nil
}

func safeJournalID(value string) bool {
	if value == "" || len(value) > spec.MaxRequestIDBytes {
		return false
	}
	for index := range value {
		character := value[index]
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '-' || character == '_' {
			continue
		}
		return false
	}
	upper := strings.ToUpper(value)
	switch upper {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func journalKey(requestID string) string { return strings.ToLower(requestID) }
