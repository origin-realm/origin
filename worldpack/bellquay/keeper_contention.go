package bellquay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/worldpack/bellquay/internal/keeperfile"
)

// Bell processes coordinate on existing, read-only save objects. Intent keeps
// new readers out while a committer drains earlier readers. Neither lock is
// journal custody: native ownership still decides whether the world can open.
type shiftGates struct {
	intent  *os.File
	readers *os.File
}

type shiftGateSlot uint32

const (
	shiftGateIntent shiftGateSlot = iota
	shiftGateReaders
)

var errShiftGatesUnsupported = errors.New("bellquay: local reader coordination is unsupported")

func openShiftGates(world string) (*shiftGates, error) {
	anchor := filepath.Join(filepath.Dir(world), shiftStart)
	readers, identity, err := keeperfile.OpenBounded(anchor, shiftMaxBytes)
	if errors.Is(err, os.ErrNotExist) {
		// The opening inspects its journal once before start.json is sealed.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	intent, sameAnchor, err := keeperfile.OpenBounded(anchor, shiftMaxBytes)
	if err != nil {
		return nil, errors.Join(err, readers.Close())
	}
	if !os.SameFile(identity, sameAnchor) {
		return nil, errors.Join(errShiftChanged, intent.Close(), readers.Close())
	}
	return &shiftGates{intent: intent, readers: readers}, nil
}

func shiftJournalBusy(path string) error {
	return &os.PathError{Op: "own journal", Path: path, Err: chronos.ErrJournalOwned}
}

func withShiftReadOwnership(path string, read func() error) (err error) {
	gates, err := openShiftGates(path)
	if err != nil {
		return err
	}
	if gates == nil {
		return chronos.WithJournalReadOwnership(path, read)
	}
	defer func() { err = errors.Join(err, gates.readers.Close()) }()

	// Admit this read before letting a writer close admission. Keep only the
	// reader lock across the native open and the snapshot or reservation.
	lockErr := gates.lockReader(path)
	closeErr := gates.intent.Close()
	if errors.Is(lockErr, errShiftGatesUnsupported) {
		lockErr = nil // Native ownership remains the fallback on this filesystem.
	}
	if err := errors.Join(lockErr, closeErr); err != nil {
		return err
	}
	return chronos.WithJournalReadOwnership(path, read)
}

func (g *shiftGates) lockReader(path string) error {
	err := tryShiftGate(g.intent, shiftGateIntent, false)
	if err == nil {
		err = tryShiftGate(g.readers, shiftGateReaders, false)
	}
	if err == nil {
		err = recheckShiftIntent(g.intent)
	}
	if errors.Is(err, chronos.ErrJournalOwned) {
		return shiftJournalBusy(path)
	}
	return err
}

const shiftCommitReadWaitLimit = time.Second

type shiftGateClockKey struct{}

func recallShiftForCommit(ctx context.Context, path string, referee chronos.AionReferee) (stone *chronos.Ledger, err error) {
	gates, err := openShiftGates(path)
	if err != nil {
		return nil, err
	}
	if gates != nil {
		defer func() {
			if closeErr := errors.Join(gates.readers.Close(), gates.intent.Close()); closeErr != nil {
				if stone != nil {
					closeErr = errors.Join(closeErr, stone.Release())
					stone = nil
				}
				err = errors.Join(err, closeErr)
			}
		}()
		now := time.Now
		if clock, ok := ctx.Value(shiftGateClockKey{}).(func() time.Time); ok {
			now = clock
		}
		until := now().Add(shiftCommitReadWaitLimit)
		err = awaitShiftGate(ctx, path, gates.intent, shiftGateIntent, until, now)
		if err == nil {
			err = awaitShiftGate(ctx, path, gates.readers, shiftGateReaders, until, now)
		}
		if err != nil && !errors.Is(err, errShiftGatesUnsupported) {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Never poll the world or reinterpret native contention. A holder that
	// does not use the Bell gates gets the same immediate native refusal.
	stone, err = chronos.RecallIntactAionJournalWithLimit(path, referee, shiftMaxBytes)
	return stone, err
}

func awaitShiftGate(ctx context.Context, path string, file *os.File, slot shiftGateSlot, until time.Time, now func() time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := tryShiftGate(file, slot, true)
	if !errors.Is(err, chronos.ErrJournalOwned) {
		return err
	}
	const checkInterval = 5 * time.Millisecond
	ticker := time.NewTicker(checkInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := ctx.Err(); err != nil {
				return err
			}
			if !now().Before(until) {
				return shiftJournalBusy(path)
			}
			err := tryShiftGate(file, slot, true)
			if !errors.Is(err, chronos.ErrJournalOwned) {
				return err
			}
		}
	}
}
