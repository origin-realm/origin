package bellquay

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// Prepare publishes only a complete signed opening and refuses to replace another save.
func Prepare(path string) error { return prepareVisit(path, true) }

// PrepareEmpty publishes only the authored genesis, before either keeper acts.
func PrepareEmpty(path string) error { return prepareVisit(path, false) }

func prepareVisit(path string, signed bool) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("a save already exists at %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	world, err := Summon()
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(path), ".bell-quay-")
	if err != nil {
		return err
	}
	defer os.Remove(stage)
	journal := filepath.Join(stage, "opening")
	defer os.Remove(journal)
	if err := prepareOpening(world, journal, signed); err != nil {
		return err
	}
	// Linking into this directory publishes without replacing a concurrently
	// created destination. Readers cannot see one keeper sign before the other.
	return os.Link(journal, path)
}

func prepareOpening(world *kernel.HostedRealm, path string, signed bool) (err error) {
	stone, err := chronos.OpenPersistentAionLedger(path, world.Realm())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	rt, err := world.NewRuntimeOnStone(RunID, Mira, stone)
	if err != nil {
		return err
	}
	if _, err := rt.Begin(); err != nil {
		return err
	}
	if !signed {
		return nil
	}
	keepers := world.Realm().Realm().Genesis.Residents
	miraKeeper, renKeeper := keepers[0], keepers[1]
	if miraKeeper.SelfID != Mira || renKeeper.SelfID != Ren {
		return errors.New("Bell Quay opening requires its two declared keepers")
	}
	if _, err := rt.ProcessMoment(0, []spec.Prayer{Prayer("opening", miraKeeper, "rest", 0)}); err != nil {
		return err
	}
	_, err = rt.ProcessMoment(1, []spec.Prayer{
		Prayer("mira-takes", miraKeeper, "undertake-high-bell", 1),
		Prayer("ren-takes", renKeeper, "undertake-low-bell", 1),
	})
	return err
}

// ErrStaleHead is a refusal without submitting anything against a changed save.
var ErrStaleHead = errors.New("the save changed while choosing; reopen it")

// Act submits one choice against the notice the visitor saw. A stale view
// requires reopening even when the same command would still be legal.
func Act(path string, head VisitHead, choice string) error {
	_, err := takeTurn(path, head, choice)
	return err
}

// CommittedReadbackError means ActAndObserve captured the submitted choice's
// head under journal ownership but could not return a notice at that head.
// This can include a release error before readback. Do not submit again on
// the strength of this error.
type CommittedReadbackError struct {
	head  VisitHead
	cause error
}

func (e *CommittedReadbackError) Error() string { return e.cause.Error() }

func (e *CommittedReadbackError) Unwrap() error { return e.cause }

// CommittedHead is the exact head captured for the submitted choice.
func (e *CommittedReadbackError) CommittedHead() VisitHead { return e.head }

// ActAndObserve returns a replayed notice only if it is the exact result
// of this choice. If it obtained the committed head but cannot return the
// matching notice, it returns a *CommittedReadbackError and a zero Notice.
// Other errors, except ErrStaleHead, do not rule out submission.
func ActAndObserve(path string, head VisitHead, choice string) (Notice, error) {
	return actAndObserve(path, head, choice, readCommitted)
}

func actAndObserve(path string, head VisitHead, choice string, readback func(string, VisitHead) (Notice, error)) (Notice, error) {
	committed, err := takeTurn(path, head, choice)
	if err == nil {
		var n Notice
		n, err = readback(path, committed)
		if err == nil {
			return n, nil
		}
	}
	// takeTurn only supplies this head after applying the move. Its deferred
	// Release may also return an error without clearing the captured head.
	if committed != "" {
		return Notice{}, &CommittedReadbackError{head: committed, cause: err}
	}
	return Notice{}, err
}

func readCommitted(path string, committed VisitHead) (Notice, error) {
	n, err := Open(path)
	if err != nil {
		return Notice{}, err
	}
	if n.Head != committed {
		// This is not ErrStaleHead: the original action already ran.
		return Notice{}, errors.New("save changed after submission; inspect both histories before acting again")
	}
	return n, nil
}

func takeTurn(path string, head VisitHead, choice string) (_ VisitHead, err error) {
	action, ok := DecodeChoice(choice)
	if !ok {
		return "", fmt.Errorf("unknown choice %q", choice)
	}
	world, err := Summon()
	if err != nil {
		return "", err
	}
	stone, err := chronos.RecallIntactAionJournal(path, world.Realm())
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	rt, err := world.ResumeRuntime(RunID, Mira, stone)
	if err != nil {
		return "", err
	}
	current, err := HeadFor(rt)
	if err != nil {
		return "", err
	}
	if current != head {
		return "", ErrStaleHead
	}
	if err := ApplyMove(world, rt, action); err != nil {
		return "", err
	}
	// Still under native journal ownership, before a detached read can
	// observe another valid timeline at the same path.
	return HeadFor(rt)
}

// Open verifies a detached read-only journal and projects only the public
// bell duties, attendance counters and the decisions about their keepers.
func Open(path string) (Notice, error) {
	world, err := Summon()
	if err != nil {
		return Notice{}, err
	}
	stone, err := chronos.InspectJournal(path)
	if err != nil {
		return Notice{}, err
	}
	rt, err := world.NewRuntime(RunID, Mira)
	if err != nil {
		return Notice{}, err
	}
	proof, err := stone.Verify(rt, world.Realm().GenesisCheckpoint())
	if err != nil {
		return Notice{}, err
	}
	if !proof.Verified() {
		return Notice{}, errors.New("save does not replay under Bell Quay rules")
	}
	return ProjectNotice(world, rt)
}
