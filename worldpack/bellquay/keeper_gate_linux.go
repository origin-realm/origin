//go:build linux && !android

package bellquay

import (
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/origin-realm/origin/chronos"
)

// Linux open-file-description locks are separate from flock and survive
// closes of other handles to the same file. The two Bell marks live beyond
// the bounded contents of start.json; neither needs a writable handle.
func tryShiftGate(file *os.File, slot shiftGateSlot, exclusive bool) error {
	const (
		ofdGetLock = 36 // F_OFD_GETLK
		ofdSetLock = 37 // F_OFD_SETLK
	)
	offset := int64(2*shiftMaxBytes) + int64(slot)
	lock := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: io.SeekStart, Start: offset, Len: 1}
	command := ofdGetLock

	// Writers publish intent and look for readers. Readers look for intent
	// and publish their own membership. A hypothetical write-lock query
	// observes a shared mark without acquiring write access or a lock.
	publish := (slot == shiftGateIntent && exclusive) || (slot == shiftGateReaders && !exclusive)
	if publish {
		command = ofdSetLock
		lock.Type = syscall.F_RDLCK
	}
	err := syscall.FcntlFlock(file.Fd(), command, &lock)
	switch {
	case errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENOSYS), errors.Is(err, syscall.EOPNOTSUPP):
		return errShiftGatesUnsupported
	case publish && errors.Is(err, syscall.EAGAIN):
		// Our marks are shared: a conflicting write lock is not ours. In
		// that case leave the decision to native journal ownership.
		return errShiftGatesUnsupported
	case err != nil:
		return err
	case publish || lock.Type == syscall.F_UNLCK:
		return nil
	case lock.Type == syscall.F_RDLCK && lock.Pid == -1 && lock.Start == offset && lock.Len == 1:
		return chronos.ErrJournalOwned
	default:
		// Do not mistake an unrelated file-range lock for a Bell lease.
		return errShiftGatesUnsupported
	}
}

// Check again with our reader mark already held, closing the gap between
// first checking admission and marking this read.
func recheckShiftIntent(file *os.File) error {
	return tryShiftGate(file, shiftGateIntent, false)
}
