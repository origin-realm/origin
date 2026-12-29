package oh

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// PreparedCopy retains the exact journal and entry bytes verified by
// PrepareCopy. Its paths are only for checking isolation, not for rereading
// the source when writing a staged copy.
type PreparedCopy struct {
	current preparedJournal
	parent  *preparedJournal
}

type preparedJournal struct {
	source    *Ledger
	directory os.FileInfo
	committed *timeline.Committed
	entries   map[Ref][]byte
}

// Directory returns the directory bound to this ledger.
func (l *Ledger) Directory() string { return l.dir }

// PrepareCopy takes one read-only capture of the ledger and its explicit
// parent, if any. The returned snapshot and copy refer to the same head.
func (l *Ledger) PrepareCopy() (Snapshot, *PreparedCopy, error) {
	return l.prepareCopy(true)
}

// ReplayForCopy verifies the current head with the same strict read rules as
// PrepareCopy without keeping the bytes needed to write a staged copy.
func (l *Ledger) ReplayForCopy() (Snapshot, error) {
	s, _, err := l.prepareCopy(false)
	return s, err
}

func (l *Ledger) prepareCopy(retain bool) (Snapshot, *PreparedCopy, error) {
	directory, err := copyDirectoryInfo(l.dir)
	if err != nil {
		return Snapshot{}, nil, err
	}
	var result Snapshot
	var copy *PreparedCopy
	readCurrent := func(parent *Snapshot) error {
		allowed := []*timeline.Session{l.session, l.legacy}
		if l.pageSession != nil {
			allowed = []*timeline.Session{l.pageSession}
		}
		return timeline.WithCommitted(l.dir, allowed, func(committed *timeline.Committed) error {
			s, entries, err := l.readCopyJournal(committed, parent, retain)
			if err != nil {
				return err
			}
			result = s
			if retain {
				copy = &PreparedCopy{current: preparedJournal{l, directory, committed, entries}}
			}
			return nil
		})
	}
	switch {
	case l.pageSession == nil && l.parent == nil:
		err = readCurrent(nil)
	case l.pageSession == nil || l.parent == nil || l.parent.pageSession != nil || l.parent.parent != nil:
		err = errors.New("continuation requires its original source ledger")
	default:
		err = l.withCopyParent(directory, retain, func(parent Snapshot, journal *preparedJournal) error {
			// Keep the parent's committed lock throughout the child capture,
			// so the two snapshots are one exact continuation binding.
			if err := readCurrent(&parent); err != nil {
				return err
			}
			if retain {
				copy.parent = journal
			}
			return nil
		})
	}
	if err != nil {
		return Snapshot{}, nil, err
	}
	return result, copy, nil
}

func (l *Ledger) withCopyParent(child os.FileInfo, retain bool, read func(Snapshot, *preparedJournal) error) error {
	parent := l.parent
	directory, err := copyDirectoryInfo(parent.dir)
	if err != nil {
		return err
	}
	if os.SameFile(child, directory) {
		return errors.New("continuation and its source must be different volumes")
	}
	return timeline.WithCommitted(parent.dir, []*timeline.Session{parent.session}, func(committed *timeline.Committed) error {
		s, entries, err := parent.readCopyJournal(committed, nil, retain)
		if err != nil {
			return fmt.Errorf("verify continuation source for copy: %w", err)
		}
		return read(s, &preparedJournal{parent, directory, committed, entries})
	})
}

func (l *Ledger) readCopyJournal(committed *timeline.Committed, parent *Snapshot, retain bool) (Snapshot, map[Ref][]byte, error) {
	kind, err := ledgerKind(committed.Kind())
	if err != nil {
		return Snapshot{}, nil, err
	}
	verified := committed.History()
	if len(verified.Events) == 0 {
		return Snapshot{}, nil, errors.New("copy requires a committed Oh journal with entries")
	}

	var rawEntries map[Ref][]byte
	if retain {
		rawEntries = make(map[Ref][]byte)
	}
	entries := make(map[Ref]Entry)
	load := func(ref Ref) (Entry, error) {
		if !validRef(ref) {
			return Entry{}, errors.New("invalid journal entry reference")
		}
		if entry, ok := entries[ref]; ok {
			return entry, nil
		}
		f, err := timeline.OpenPortableFile(l.dir, filepath.Join("materials", string(ref)))
		if err != nil {
			return Entry{}, err
		}
		defer f.Close()
		raw, err := io.ReadAll(f)
		if err != nil {
			return Entry{}, err
		}
		entry, err := decodeEntry(ref, raw)
		if err != nil {
			return Entry{}, err
		}
		if err := timeline.RecheckPortableFile(f); err != nil {
			return Entry{}, fmt.Errorf("%w: %w", ErrLedgerChanged, err)
		}
		entries[ref] = entry
		if retain {
			rawEntries[ref] = raw
		}
		return entry, nil
	}
	s, err := l.snapshotWith(verified, kind == legacyID, kind == pageWorldID, load, parent, true)
	if err != nil {
		return Snapshot{}, nil, err
	}
	if s.historicalRefusal != "" {
		return Snapshot{}, nil, errors.New(s.historicalRefusal)
	}
	return s, rawEntries, nil
}

// WriteNew writes the captured bytes into fresh directories under the
// caller's isolated staging root. A continuation requires a sibling evidence
// directory for its parent. The returned ledger has fresh verifier sessions
// with the original checker registries, ready for independent replay.
func (p *PreparedCopy) WriteNew(dst, parentDst string) (*Ledger, error) {
	if p == nil || p.current.committed == nil {
		return nil, errors.New("prepare a committed journal before writing a copy")
	}
	if err := p.checkDestinations(dst, parentDst); err != nil {
		return nil, err
	}
	if err := p.current.write(dst); err != nil {
		return nil, err
	}
	source := p.current.source
	result := newLedger(dst, source.checks, source.materialChecks)
	if p.parent != nil {
		if err := p.parent.write(parentDst); err != nil {
			return nil, err
		}
		parent := p.parent.source
		result.parent = newLedger(parentDst, parent.checks, parent.materialChecks)
		result.pageSession = newContinuationSession()
	}
	return result, nil
}

func (p *PreparedCopy) checkDestinations(dst, parentDst string) error {
	if dst == "" || (p.parent != nil) != (parentDst != "") {
		return errors.New("expected new journal copy destinations and its required source evidence")
	}
	dst = filepath.FromSlash(dst)
	parentDst = filepath.FromSlash(parentDst)
	if !cleanCopyDestination(dst) || parentDst != "" && !cleanCopyDestination(parentDst) {
		return errors.New("journal copy destinations must be clean absolute paths")
	}
	root := filepath.Dir(dst)
	stage, err := copyDirectoryInfo(root)
	if err != nil {
		return err
	}
	if p.parent != nil {
		parentStage, err := copyDirectoryInfo(filepath.Dir(parentDst))
		if err != nil {
			return err
		}
		relation, err := filepath.Rel(dst, parentDst)
		if err != nil || relation == "." || !os.SameFile(stage, parentStage) {
			return errors.New("journal copy destinations must be distinct siblings")
		}
	}
	for path := root; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if os.SameFile(p.current.directory, info) || p.parent != nil && os.SameFile(p.parent.directory, info) {
			return errors.New("journal copy staging must be outside its source volumes")
		}
		if filepath.Dir(path) == path {
			return nil
		}
	}
}

func cleanCopyDestination(dst string) bool {
	return filepath.IsAbs(dst) && filepath.Clean(dst) == dst && filepath.IsLocal(filepath.Base(dst))
}

func copyDirectoryInfo(dir string) (os.FileInfo, error) {
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	// SameFile resolves Windows' lazy file ID while the directory is still
	// at its checked source path. WriteNew need not touch the source again.
	if !info.IsDir() || !os.SameFile(info, info) {
		return nil, fmt.Errorf("cannot identify portable directory %q", dir)
	}
	return info, nil
}

func (j preparedJournal) write(dst string) error {
	if err := j.committed.WriteNew(dst); err != nil {
		return err
	}
	materials := filepath.Join(dst, "materials")
	if err := os.Mkdir(materials, 0700); err != nil {
		return err
	}
	for ref, raw := range j.entries {
		path := filepath.Join(materials, string(ref))
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(raw)
		if err == nil {
			err = f.Sync()
		}
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
