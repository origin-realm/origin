package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/worldpack/timeline"
	"golang.org/x/sys/windows"
)

const separateGateName = ".separate-io.lock"

// Only the explicitly selected host prepares gates. The caller holds the
// owner lock and has validated either empty desks or their saved identities.
func prepareSeparateGates(ctx context.Context, cfg separateConfig, seats []string, state *separateState) error {
	if !state.Ready {
		// An interruption after creating the first gate must not turn the next
		// validated re-entry into an attempt to take over a nonempty directory.
		if err := writeSeparateFile(cfg.Private, separateStateName, state); err != nil {
			return err
		}
	}
	for _, key := range seats {
		if err := separateWaitContextErr(ctx); err != nil {
			return err
		}
		dir := cfg.Seats[key]
		_, err := readSeparateFile(dir, separateGateName, 0)
		if errors.Is(err, os.ErrNotExist) {
			f, createErr := os.OpenFile(filepath.Join(dir, separateGateName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if createErr != nil {
				return createErr
			}
			if err = f.Close(); err != nil {
				return err
			}
			_, err = readSeparateFile(dir, separateGateName, 0)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// A byte beyond EOF is a rendezvous, not content. Both handles are read-only.
// A nil release means a legacy desk; a nil context means try once, never wait.
func lockSeparateGate(ctx context.Context, dir string, exclusive bool) (func(), error) {
	f, err := timeline.OpenPortableFile(dir, separateGateName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.Size() != 0 {
		f.Close()
		return nil, errors.New("This seat's transfer gate is not an empty regular file")
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	h := windows.Handle(f.Fd())
	var offset windows.Overlapped
	// A caller deadline alone is not consent to wait in one-shot mode.
	_, waiting := ctx.(separateGateWindow)
	if waiting {
		_, waiting = ctx.Deadline()
	}
	for {
		if ctx != nil {
			if err = separateWaitContextErr(ctx); err != nil {
				f.Close()
				return nil, err
			}
		}
		err = windows.LockFileEx(h, flags, 0, 1, 0, &offset)
		if err == nil {
			return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, &offset); _ = f.Close() }, nil
		}
		if !waiting || !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func checkSeparateWaitGate(ctx context.Context, dir string) error {
	// Discovery does not contend with a reader or start a second clock.
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := timeline.OpenPortableFile(filepath.Clean(filepath.FromSlash(dir)), separateGateName)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("This seat has no transfer gate to wait on. Ask the host to open a window with --for, or omit --wait to check once")
	}
	if err != nil {
		return errors.New("Could not verify this seat's transfer gate")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != 0 {
		return errors.New("This seat's transfer gate is not an empty regular file")
	}
	return nil
}

func separateGateBusy(err error) bool { return errors.Is(err, windows.ERROR_LOCK_VIOLATION) }
