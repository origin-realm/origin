//go:build windows

package supervision

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

// Grant sharing, not write access. A reader must not prevent publication
// of a new services.head. The original handle still reads the old file.
func sharedHandle(path string, access uint32) (syscall.Handle, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	name, err := syscall.UTF16PtrFromString(full)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	const share = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	return syscall.CreateFile(name, access, share, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

func openCarrier(path string) (*os.File, error) {
	handle, err := sharedHandle(path, syscall.GENERIC_READ)
	if err != nil {
		return nil, &os.PathError{Op: "open carrier", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

var setServiceFileInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("SetFileInformationByHandle")

// FILE_RENAME_INFO for FileRenameInfoEx. The variable-length UTF-16 name
// starts at First, not at sizeof(header), which includes trailing padding.
type serviceRenameInfo struct {
	Flags     uint32
	Root      syscall.Handle
	NameBytes uint32
	First     uint16
}

// MoveFileEx (os.Rename) cannot replace an open destination even when the
// reader shares delete. Request one same-directory, POSIX-style replacement
// of the already synced, closed temporary anchor. No unlink, retry, fallback
// or claim of power-loss durability. Unsupported systems must report failure.
func publishServiceAnchor(from, to string) error {
	failure := func(err error) error {
		return &os.LinkError{Op: "publish service anchor", Old: from, New: to, Err: err}
	}
	if err := setServiceFileInfo.Find(); err != nil {
		return failure(err)
	}
	target, err := filepath.Abs(to)
	if err != nil {
		return failure(err)
	}
	name, err := syscall.UTF16FromString(target)
	if err != nil {
		return failure(err)
	}
	const (
		renameAccess    = 0x10000 // DELETE, required to rename the source handle
		renameInfoEx    = 22
		replaceExisting = 1
		posixSemantics  = 2
	)
	size := int(unsafe.Offsetof(serviceRenameInfo{}.First)) + 2*(len(name)-1)
	storage := make([]byte, size+2)
	info := (*serviceRenameInfo)(unsafe.Pointer(&storage[0]))
	info.Flags = replaceExisting | posixSemantics
	info.NameBytes = uint32(2 * (len(name) - 1))
	copy(unsafe.Slice(&info.First, len(name)), name)
	handle, err := sharedHandle(from, renameAccess)
	if err != nil {
		return failure(err)
	}
	ok, _, callErr := setServiceFileInfo.Call(uintptr(handle), renameInfoEx, uintptr(unsafe.Pointer(info)), uintptr(size))
	runtime.KeepAlive(storage)
	closeErr := syscall.CloseHandle(handle)
	if ok == 0 {
		return failure(errors.Join(callErr, closeErr))
	}
	if closeErr != nil {
		return failure(closeErr)
	}
	return nil
}
