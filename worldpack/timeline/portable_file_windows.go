package timeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var portableGetDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

func portableLocalVolume(path string) bool {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' {
		return false
	}
	root, err := syscall.UTF16PtrFromString(volume + string(filepath.Separator))
	if err != nil {
		return false
	}
	kind, _, _ := portableGetDriveType.Call(uintptr(unsafe.Pointer(root)))
	switch kind {
	case 2, 3, 5, 6: // Removable, fixed, CD-ROM, RAM disk.
		return true
	default:
		return false
	}
}

func portableUnlinked(info os.FileInfo) bool {
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func openPortableFile(path string) (*os.File, error) {
	// A validated absolute path; OPEN_REPARSE_POINT avoids following a
	// replacement at the leaf between Lstat and CreateFile.
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil,
		syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open portable file", Path: path, Err: err}
	}
	var info syscall.ByHandleFileInformation
	err = syscall.GetFileInformationByHandle(handle, &info)
	if err == nil && (info.NumberOfLinks != 1 || info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0) {
		err = fmt.Errorf("expected a singly linked file: %q", path)
	}
	if err != nil {
		return nil, errors.Join(err, syscall.CloseHandle(handle))
	}
	return os.NewFile(uintptr(handle), path), nil
}
