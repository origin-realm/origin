package frameappend

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func openExclusive(path string) (*os.File, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	name, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return nil, err
	}
	// Native sharing allows independent read handles, but no other writer, file
	// replacement or deletion while this producer owns the single film file.
	const openReparsePoint = 0x00200000
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ, nil, syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL|openReparsePoint, 0)
	if err != nil {
		return nil, err
	}
	var stat syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(handle, &stat); err != nil {
		return nil, errors.Join(err, syscall.CloseHandle(handle))
	}
	if stat.FileAttributes&(syscall.FILE_ATTRIBUTE_REPARSE_POINT|syscall.FILE_ATTRIBUTE_DIRECTORY) != 0 || stat.NumberOfLinks != 1 {
		return nil, errors.Join(errors.New("film: output cannot be a reparse point or hard link"), syscall.CloseHandle(handle))
	}
	return os.NewFile(uintptr(handle), path), nil
}
