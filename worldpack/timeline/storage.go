package timeline

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/origin-realm/origin/chronos"
)

const (
	formatVersion = 1
	branchVersion = 2
	branchMoments = 1_000_000
	journalName   = "history.jsonl"
	cutName       = "cut.json"
	lockName      = "owner.lock"
)

var errCommittedJournal = errors.New("timeline: committed journal bytes differ")

// Replaceable in serial package tests to exercise errors from directory sync.
var syncTimelineDirectory = syncTimelineDirectoryOnDisk

type forkPoint struct {
	At             int    `json:"step"`
	Parent         string `json:"source_prefix_root"`
	Source         string `json:"source,omitempty"`
	SourcePosition int    `json:"source_position,omitempty"`
	Change         string `json:"change,omitempty"`
}

type cut struct {
	Version    int        `json:"version"`
	Kind       string     `json:"kind"`
	Steps      int        `json:"model_steps"`
	Step       int        `json:"step,omitempty"`
	Position   int        `json:"position"`
	Bytes      int64      `json:"bytes"`
	Root       string     `json:"prefix_root"`
	Pending    bool       `json:"pending,omitempty"`
	Fork       *forkPoint `json:"fork,omitempty"`
	ForkIntent string     `json:"fork_intent,omitempty"`
}

func digest(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

func validDigest(s string) bool {
	hexText, ok := strings.CutPrefix(s, "sha256:")
	_, err := hex.DecodeString(hexText)
	return ok && len(hexText) == 2*sha256.Size && err == nil && strings.ToLower(hexText) == hexText
}

func validName(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	return !strings.ContainsAny(name, "/\\:\x00\r\n")
}

func (r Rule) cutVersion() int {
	if r.modern() {
		return branchVersion
	}
	return formatVersion
}

func (r Rule) momentLimit() int {
	if r.modern() {
		return r.Steps + branchMoments
	}
	return r.Steps + 1
}

func loadCut(dir string, r Rule) (cut, error) {
	c, _, err := loadCutBytes(dir, r)
	return c, err
}

func loadCutBytes(dir string, r Rule) (cut, []byte, error) {
	var c cut
	marker, err := readCutBytes(dir, &c)
	if err != nil {
		return c, nil, err
	}
	if err := validateCut(c, r, true); err != nil {
		return c, nil, err
	}
	return c, marker, nil
}

func validateCut(c cut, r Rule, wholeMoment bool) error {
	if c.Version != r.cutVersion() {
		return fmt.Errorf("timeline: unsupported cut version %d (expected %d)", c.Version, r.cutVersion())
	}
	if c.Kind != r.Kind || c.Steps != r.Steps {
		return fmt.Errorf("timeline: incompatible model %s/%d; cut requires %s/%d", r.Kind, r.Steps, c.Kind, c.Steps)
	}
	if c.Position < 0 || c.Position > 1+deedsPerMoment*r.momentLimit() || c.Bytes < 0 ||
		(wholeMoment && c.Position > 0 && (c.Position-1)%deedsPerMoment != 0) ||
		(c.Bytes > 0 && (c.Bytes-1)/(chronos.VERSE_LIMIT_BYTES+1) >= int64(c.Position)) || !validDigest(c.Root) ||
		(c.Position == 0) != (c.Bytes == 0) {
		return errors.New("timeline: invalid committed cut; expected a whole native moment")
	}
	if r.modern() {
		return c.validateModernBoundary()
	}
	if c.Fork != nil && (!r.stellar() || c.Fork.At < 0 || c.Fork.At > r.Steps ||
		c.Position < 1+deedsPerMoment*c.Fork.At || !validDigest(c.Fork.Parent)) {
		return errors.New("timeline: invalid legacy fork point")
	}
	return nil
}

func (c cut) validateModernBoundary() error {
	if c.ForkIntent != "" {
		if c.Fork == nil || c.ForkIntent != c.Fork.fingerprint() {
			return fmt.Errorf("timeline: step %d: branch intent differs from the published cut", c.Step)
		}
		if c.Position == c.Fork.SourcePosition && c.Step != c.Fork.At {
			return fmt.Errorf("timeline: step %d: published cut has physical step %d", c.Fork.At, c.Step)
		}
	}
	if c.Step < 0 || c.Step > c.Steps || (c.Step > 0 && c.Position < 1+deedsPerMoment*c.Step) ||
		(c.Fork != nil && (!c.Fork.valid(c.Steps) || c.Step < c.Fork.At || c.Position < c.Fork.SourcePosition ||
			(c.Position == c.Fork.SourcePosition && (!c.Pending || c.Step != c.Fork.At)))) {
		return fmt.Errorf("timeline: step %d: invalid physical step or fork point", c.Step)
	}
	return nil
}

func (fork forkPoint) valid(steps int) bool {
	return fork.At >= 0 && fork.At <= steps && validName(fork.Source) && validDigest(fork.Parent) &&
		fork.SourcePosition >= 1+fork.At*deedsPerMoment && (fork.SourcePosition-1)%deedsPerMoment == 0 &&
		isObject([]byte(fork.Change))
}

func readCut(dir string, c *cut) error {
	_, err := readCutBytes(dir, c)
	return err
}

func readCutBytes(dir string, c *cut) ([]byte, error) {
	path := filepath.Join(dir, cutName)
	if err := regularFile(path); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("timeline: invalid cut in %q: %w", dir, err)
	}
	return b, nil
}

func regularFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("timeline: expected a regular file at %q", path)
	}
	return nil
}

func saveCut(dir string, c cut) error {
	b, err := encodeCut(c)
	if err != nil {
		return err
	}
	return publishFile(dir, cutName, b)
}

func encodeCut(c cut) ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func publishFile(dir, name string, b []byte) (err error) {
	f, err := os.CreateTemp(dir, "."+name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(b)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	// A Windows reader briefly holding the previous cut without
	// FILE_SHARE_DELETE must not abort a whole run. Retry the same
	// atomic rename; never unlink the last valid cut first.
	target := filepath.Join(dir, name)
	for delay := time.Millisecond; ; delay *= 2 {
		err = replaceTimelineFile(f.Name(), target)
		if err == nil {
			// A failed sync is not a failed rename: the new marker is
			// already visible, so return the error without retrying it.
			return syncTimelineDirectory(dir)
		}
		if runtime.GOOS != "windows" || delay > 128*time.Millisecond ||
			!(errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(32))) {
			return err
		}
		time.Sleep(delay)
	}
}

// The OS releases this native Chronos ownership on process death. Serialize
// cursor changes too: this gate is distinct from the journal being recovered.
func withWriter(dir string, f func() error) (err error) {
	path := filepath.Join(dir, lockName)
	if err := regularFile(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	owner, err := chronos.OpenPersistentLedger(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, owner.Release()) }()
	return f()
}

func withReader(dir string, restoreLock bool, f func() error) error {
	path := filepath.Join(dir, lockName)
	if err := regularFile(path); err != nil {
		if restoreLock && errors.Is(err, os.ErrNotExist) {
			// Only rule-aware writable recovery may recreate a copied
			// history's empty lock. Verify never modifies its inputs.
			return withWriter(dir, f)
		}
		return err
	}
	return chronos.WithJournalReadOwnership(path, f)
}

// capture returns only the originally committed extent. Even Run first checks
// that the retained bytes have not changed before discarding an interrupted
// append; neither a missing committed byte nor an unexplained tail is repaired.
func capture(dir string, c cut, recovery bool) (raw []byte, tail, exists bool, err error) {
	path := filepath.Join(dir, journalName)
	err = regularFile(path)
	if errors.Is(err, os.ErrNotExist) && c.Position == 0 && c.Root == digest(nil) {
		return nil, false, false, nil
	}
	if err != nil {
		return nil, false, false, fmt.Errorf("timeline: missing or unreadable committed journal: %w", err)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, false, fmt.Errorf("timeline: opening committed journal: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, false, err
	}
	raw, tail, err = captureJournal(f, info, c, recovery)
	return raw, tail, err == nil, err
}

// captureJournal checks the boundary against the bytes from the supplied
// handle; the portable path opens and keeps its stricter handle itself.
func captureJournal(f *os.File, info os.FileInfo, c cut, recovery bool) (raw []byte, tail bool, err error) {
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("timeline: committed journal is not a regular file")
	}
	tail = info.Size() > c.Bytes
	readBytes := min(c.Bytes, info.Size())
	if readBytes > int64(int(^uint(0)>>1)) {
		return nil, false, errors.New("timeline: committed journal exceeds addressable memory")
	}
	raw = make([]byte, int(readBytes))
	if _, err := io.ReadFull(f, raw); err != nil {
		return nil, false, err
	}
	if info.Size() < c.Bytes {
		return raw, false, fmt.Errorf("%w: truncated at byte %d of %d", errCommittedJournal, info.Size(), c.Bytes)
	}
	if digest(raw) != c.Root {
		return raw, false, fmt.Errorf("%w: committed prefix root differs", errCommittedJournal)
	}
	if tail && (!recovery || !c.Pending) {
		return nil, false, errors.New("timeline: unexpected bytes past committed cut (an interrupted run may need resume)")
	}
	return raw, tail, nil
}

func truncateJournal(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	truncateErr := f.Truncate(size)
	if truncateErr == nil {
		truncateErr = f.Sync()
	}
	return errors.Join(truncateErr, f.Close())
}

func discardPendingStep(dir string, c cut) error {
	prefix, tail, _, err := capture(dir, c, true)
	if err == nil && tail {
		err = archivePendingTail(dir, c, prefix)
	}
	if err == nil {
		c.Pending = false
		err = saveCut(dir, c)
	}
	if err != nil {
		return fmt.Errorf("timeline: restoring the last committed step: %w", err)
	}
	return nil
}

func prefixAt(raw []byte, position int) ([]byte, error) {
	end := 0
	for i := 0; i < position; i++ {
		n := bytes.IndexByte(raw[end:], '\n')
		if n == -1 {
			return nil, errors.New("solar ledger: missing native record at source cut")
		}
		end += n + 1
	}
	return raw[:end], nil
}

// Kind identifies the rule to use before taking ownership. The locked
// operation always checks the actual cut again. No cut means a new run.
func Kind(dir string) (string, error) {
	var c cut
	e := readCut(dir, &c)
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if (c.Version != formatVersion && c.Version != branchVersion) || c.Kind == "" {
		return "", fmt.Errorf("unsupported cut %d / %q in %s", c.Version, c.Kind, dir)
	}
	return c.Kind, nil
}

// Head gives the last committed physical step from the atomic cut marker. It
// does not acquire writer ownership or attest the journal; use Verify for that.
func Head(dir string) (int, error) {
	var c cut
	if err := readCut(dir, &c); err != nil {
		return 0, err
	}
	if c.Position < 0 || (c.Position > 0 && (c.Position-1)%deedsPerMoment != 0) ||
		c.Step < 0 || c.Step > c.Steps || (c.Step > 0 && (c.Position < 1 || (c.Position-1)/deedsPerMoment < c.Step)) {
		return 0, errors.New("timeline: invalid committed cut")
	}
	switch c.Version {
	case branchVersion:
		return c.Step, nil
	case formatVersion:
		if c.Position == 0 {
			return 0, nil
		}
		step := (c.Position - 1) / deedsPerMoment
		if c.Fork != nil && step > c.Fork.At {
			step--
		}
		if step > c.Steps {
			return 0, errors.New("timeline: invalid committed step")
		}
		return step, nil
	default:
		return 0, fmt.Errorf("timeline: unsupported cut version %d", c.Version)
	}
}
