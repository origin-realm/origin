//go:build windows

package chronos

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Sharing restrictions are attached to the actual file until CloseHandle.
// Read-only raw readers remain possible; a second writer (including this
// process through a hard-link alias) conflicts with FILE_SHARE_READ alone.
//
// The name reaches CreateFileW as filepath.Abs returns it — fully qualified and
// cleaned, but without the \\?\ extended prefix that os.OpenFile would have
// added on a host without process-level long-path awareness. Every current Go
// runtime sets that awareness on Windows 10.0.15063 and later, so the two
// routes hand the kernel the same ordinary name there; measured on Windows
// 11 26200, ordinary paths of 359-414 bytes and their relative equivalents
// behave identically through both routes. On an older Windows build this
// backend would refuse a long ordinary name where the former route succeeded.
// This difference on older Windows builds remains a limitation.
func acquireJournal(path string, create, writable bool) (*ownedJournal, bool, error) {
	name, err := filepath.Abs(path)
	if err != nil {
		return nil, false, err
	}
	ptr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, &os.PathError{Op: "own journal", Path: path, Err: err}
	}
	access := uint32(syscall.GENERIC_READ)
	if writable {
		access |= syscall.GENERIC_WRITE
	}
	mode := uint32(syscall.OPEN_EXISTING)
	if create {
		mode = syscall.CREATE_NEW
	}
	handle, err := syscall.CreateFile(ptr, access, syscall.FILE_SHARE_READ,
		nil, mode, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	created := create && err == nil
	if create && (errors.Is(err, syscall.ERROR_FILE_EXISTS) || errors.Is(err, syscall.ERROR_ALREADY_EXISTS)) {
		handle, err = syscall.CreateFile(ptr, access, syscall.FILE_SHARE_READ,
			nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	}
	if err != nil {
		// ERROR_SHARING_VIOLATION is the only collision classification.
		// Access denial and unsupported/I/O errors retain their native identity.
		if errors.Is(err, syscall.Errno(32)) {
			err = errors.Join(ErrJournalOwned, err)
		}
		return nil, false, &os.PathError{Op: "own journal", Path: path, Err: err}
	}
	file := os.NewFile(uintptr(handle), name)
	if _, err := statJournal(file); err != nil {
		return nil, false, errors.Join(err, file.Close())
	}
	return &ownedJournal{File: file}, created, nil
}
