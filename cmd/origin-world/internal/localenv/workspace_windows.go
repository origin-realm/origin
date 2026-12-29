package localenv

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var workspaceDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

func localWorkspaceVolume(path string) bool {
	drive := filepath.VolumeName(path)
	if len(drive) != 2 || drive[1] != ':' {
		return false
	}
	root, err := syscall.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return false
	}
	kind, _, _ := workspaceDriveType.Call(uintptr(unsafe.Pointer(root)))
	return kind == 2 || kind == 3 || kind == 6 // removable, fixed, RAM; never a network drive
}

func workspaceReparse(info os.FileInfo) bool {
	attrs, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attrs.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func installedSlotFact(path string, directory bool) string {
	return slotEntryFact(path, directory, false)
}

func installedSlotWorkFact(path string) string {
	return slotEntryFact(path, true, true)
}

func slotEntryFact(path string, directory, bindLocation bool) string {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	const fileReadAttributes = 0x80
	handle, err := syscall.CreateFile(name, fileReadAttributes,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(handle)
	var info syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(handle, &info) != nil ||
		info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory ||
		info.FileIndexHigh == 0 && info.FileIndexLow == 0 ||
		!directory && info.NumberOfLinks != 1 {
		return ""
	}
	identity := fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	if bindLocation {
		var location [32768]uint16
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(handle), &location[0], uint32(len(location)), 0)
		if err != nil || n == 0 || n >= uint32(len(location)) {
			return ""
		}
		pathDigest := sha256.Sum256([]byte(syscall.UTF16ToString(location[:n])))
		return fmt.Sprintf("%s:%x", identity, pathDigest)
	}
	if directory {
		return identity
	}
	return fmt.Sprintf("%s:%08x%08x:%08x%08x", identity,
		info.LastWriteTime.HighDateTime, info.LastWriteTime.LowDateTime, info.FileSizeHigh, info.FileSizeLow)
}
