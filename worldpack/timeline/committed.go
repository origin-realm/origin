package timeline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/origin-realm/origin/chronos"
)

const portableCutLimit = 4096

// Committed is an immutable, exactly verified capture of a clean timeline
// cut. Its marker and journal bytes are retained together.
type Committed struct {
	view         verifiedView
	sourceMarker []byte
	confirmed    *atomic.Bool
}

// History returns an independent copy of the captured history.
func (c *Committed) History() History { return cloneHistory(c.view.history) }

// Head returns the captured step and root, which can describe a projection
// rather than the original source journal's physical head.
func (c *Committed) Head() (int, string) {
	return len(c.view.history.States) - 1, c.view.history.Digest
}

// Kind returns the exact rule kind written in the captured cut.
func (c *Committed) Kind() string { return c.view.cut.Kind }

// SameSourceCut compares the originally verified markers, not filesystem
// identity or the latest head now. Ancestor projections do not alter this pin.
func (c *Committed) SameSourceCut(other *Committed) bool {
	return c != nil && other != nil && len(c.sourceMarker) != 0 && bytes.Equal(c.sourceMarker, other.sourceMarker)
}

// PrefixDigest returns the native journal root at a captured physical step.
func (c *Committed) PrefixDigest(at int) (string, error) {
	if c == nil || c.view.stone == nil {
		return "", errors.New("timeline: no captured committed journal")
	}
	return c.view.prefixDigest(at)
}

// CaptureCommitted verifies and captures a fully committed journal. Exactly
// one of the supplied sessions must match the cut's kind.
func CaptureCommitted(dir string, allowed ...*Session) (*Committed, error) {
	var committed *Committed
	if err := WithCommitted(dir, allowed, func(c *Committed) error {
		committed = c
		return nil
	}); err != nil {
		return nil, err
	}
	return committed, nil
}

// WithCommitted delivers a strictly captured journal while its shared owner
// lock remains held. It rechecks the source paths and boundary before success.
// If use stages an output, publish it only after WithCommitted returns nil.
func WithCommitted(dir string, allowed []*Session, use func(*Committed) error) error {
	return withPortableCommitted(dir, allowed, false, use)
}

func withPortableCommitted(dir string, allowed []*Session, lineage bool, use func(*Committed) error) error {
	if use == nil {
		return errors.New("timeline: missing committed capture callback")
	}
	owner, err := OpenPortableFile(dir, lockName)
	if err != nil {
		return err
	}
	defer owner.Close()
	var confirmation *atomic.Bool
	err = chronos.WithJournalReadOwnership(owner.Name(), func() error {
		if err := RecheckPortableFile(owner); err != nil {
			return err
		}
		if err := withCommittedJournal(filepath.Dir(owner.Name()), allowed, lineage, func(c *Committed) error {
			// A callback can replace the pointed-to value. Confirm only
			// the token that belongs to the view just captured here.
			confirmation = c.confirmed
			return use(c)
		}); err != nil {
			return err
		}
		return RecheckPortableFile(owner)
	})
	if err == nil {
		confirmation.Store(true)
	}
	return err
}

func withCommittedJournal(dir string, allowed []*Session, lineage bool, use func(*Committed) error) error {
	marker, err := OpenPortableFile(dir, cutName)
	if err != nil {
		return err
	}
	defer marker.Close()
	c, rawCut, err := readCommittedCut(marker, lineage)
	if err != nil {
		return err
	}
	s, err := committedSession(c.Kind, allowed)
	if err != nil {
		return err
	}
	if err := s.check(dir, 0); err != nil {
		return err
	}
	if err := validateCut(c, s.rule, true); err != nil {
		return err
	}

	history, err := OpenPortableFile(dir, journalName)
	if err != nil {
		return err
	}
	defer history.Close()
	start, err := history.Stat()
	if err != nil {
		return err
	}
	if start.Size() != c.Bytes {
		return errors.New("timeline: journal size differs from its committed cut")
	}
	raw, _, err := captureJournal(history, start, c, false)
	if err != nil {
		return err
	}
	key, err := pathKey(dir)
	if err != nil {
		return err
	}
	view, reused, err := s.verifyCaptured(key, c, rawCut, raw)
	if err != nil {
		return err
	}
	if err := use(&Committed{view: view, sourceMarker: rawCut, confirmed: new(atomic.Bool)}); err != nil {
		return err
	}
	if err := checkCommittedPaths(marker, history, rawCut, start); err != nil {
		return err
	}
	if !reused {
		s.remember(key, view)
	}
	return nil
}

func readCommittedCut(marker *os.File, lineage bool) (cut, []byte, error) {
	var c cut
	raw, err := io.ReadAll(io.LimitReader(marker, portableCutLimit+1))
	if err != nil {
		return c, nil, err
	}
	if len(raw) > portableCutLimit || json.Unmarshal(raw, &c) != nil {
		return c, nil, errors.New("timeline: invalid portable journal cut")
	}
	// The old capture cannot follow a fork, even at an otherwise clean cut.
	if !lineage && (c.Version != branchVersion || c.Step < 1 || c.Bytes < 1 ||
		c.Pending || c.Fork != nil || c.ForkIntent != "") {
		return c, nil, errors.New("timeline: copy requires a canonical, committed cut without a native fork")
	}
	if lineage && (c.Version != branchVersion || c.Step < 0 || c.Bytes < 1 || c.Pending) {
		return c, nil, errors.New("timeline: lineage requires a canonical, committed native cut")
	}
	canonical, err := encodeCut(c)
	if err != nil {
		return c, nil, err
	}
	if !bytes.Equal(canonical, raw) {
		return c, nil, errors.New("timeline: non-canonical portable journal cut")
	}
	return c, raw, nil
}

func committedSession(kind string, allowed []*Session) (*Session, error) {
	var selected *Session
	for _, s := range allowed {
		if s == nil || s.rule.Kind != kind {
			continue
		}
		if selected != nil {
			return nil, fmt.Errorf("timeline: multiple sessions for portable kind %q", kind)
		}
		selected = s
	}
	if selected == nil {
		return nil, fmt.Errorf("timeline: unsupported portable kind %q", kind)
	}
	return selected, nil
}

func checkCommittedPaths(marker, history *os.File, rawCut []byte, start os.FileInfo) error {
	if err := RecheckPortableFile(marker); err != nil {
		return err
	}
	if err := RecheckPortableFile(history); err != nil {
		return err
	}
	finish, err := history.Stat()
	if err != nil {
		return err
	}
	currentCut, err := io.ReadAll(io.NewSectionReader(marker, 0, portableCutLimit+1))
	if err != nil {
		return err
	}
	if finish.Size() != start.Size() || !finish.ModTime().Equal(start.ModTime()) || !bytes.Equal(currentCut, rawCut) {
		return errors.New("timeline: committed journal changed during capture")
	}
	return nil
}

// WriteNew writes the captured marker and history bytes and an empty owner
// lock to a new private staging directory after successful capture. It never
// replaces an existing directory or file. The caller owns cleanup after an error.
func (c *Committed) WriteNew(dir string) error {
	if c == nil || c.confirmed == nil || !c.confirmed.Load() {
		return errors.New("timeline: no captured committed journal")
	}
	dir, err := portableAbsolutePath(dir)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(filepath.Base(dir)) {
		return fmt.Errorf("not a portable destination name: %q", dir)
	}
	if err := CheckPortableDirectory(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{lockName, nil},
		{cutName, c.view.marker},
		{journalName, c.view.raw},
	} {
		f, err := os.OpenFile(filepath.Join(dir, file.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(file.data)
		if err == nil {
			err = f.Sync()
		}
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
