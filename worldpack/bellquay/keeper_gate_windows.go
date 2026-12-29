package bellquay

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/origin-realm/origin/chronos"
)

var lockShiftFile = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// Windows already holds shared admission until the reader lock is taken.
func recheckShiftIntent(_ *os.File) error { return nil }

// Both one-byte ranges are outside the accepted extent of start.json.
// Ordinary reads of the sealed record stay compatible even with exclusive
// intent. Closing each read-only handle releases only its own range lock.
func tryShiftGate(file *os.File, slot shiftGateSlot, exclusive bool) error {
	const (
		lockfileFailImmediately = 1
		lockfileExclusive       = 2
		errorLockViolation      = syscall.Errno(33)
		errorNotSupported       = syscall.Errno(50)
	)
	flags := uintptr(lockfileFailImmediately)
	if exclusive {
		flags |= lockfileExclusive
	}
	// Leave headroom for the bounded reader's one-byte growth check.
	offset := syscall.Overlapped{Offset: 2*shiftMaxBytes + uint32(slot)}
	ok, _, err := lockShiftFile.Call(file.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&offset)))
	runtime.KeepAlive(file)
	if ok != 0 {
		return nil
	}
	switch {
	case errors.Is(err, errorLockViolation):
		return chronos.ErrJournalOwned
	case errors.Is(err, errorNotSupported):
		return errShiftGatesUnsupported
	default:
		return err
	}
}
