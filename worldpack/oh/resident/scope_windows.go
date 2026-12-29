package resident

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var scopeGetDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

func scopeDriveType(root string) uintptr {
	p, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return 0
	}
	kind, _, _ := scopeGetDriveType.Call(uintptr(unsafe.Pointer(p)))
	return kind
}

func scopePathInfo(path string, directory bool) scopePathIdentity {
	identity := scopeWindowsPath(path, directory, scopeDriveType, scopeWindowsFileInfo)
	if identity != nil && directory {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !strings.EqualFold(resolved, path) {
			return nil
		}
	}
	return identity
}

func scopeWindowsPath(path string, directory bool, driveType func(string) uintptr, stat func(string) (os.FileInfo, error)) scopePathIdentity {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(path) {
		return nil
	}
	root := volume + string(filepath.Separator)
	switch driveType(root) {
	case 2, 3, 5, 6: // removable, fixed, CD-ROM, RAM
	default:
		return nil
	}
	parts := strings.Split(strings.TrimSuffix(path, string(filepath.Separator)), string(filepath.Separator))
	current := root
	identity := make(scopePathIdentity, 0, len(parts))
	for i, part := range parts {
		if i > 0 {
			if !filepath.IsLocal(part) {
				return nil
			}
			current = filepath.Join(current, part)
		}
		info, err := stat(current)
		if err != nil || !ScopeNotReparse(info) {
			return nil
		}
		if directory || i < len(parts)-1 {
			if !info.IsDir() {
				return nil
			}
		} else if !info.Mode().IsRegular() {
			return nil
		}
		identity = append(identity, info)
	}
	return identity
}

func scopeWindowsFileInfo(path string) (os.FileInfo, error) {
	// Stat the handle, so the captured identity cannot be looked up lazily
	// by path after this directory has been replaced.
	const readAttributes = 0x80
	file, err := openScopeWindowsFile(path, readAttributes,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		syscall.FILE_FLAG_BACKUP_SEMANTICS)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

func ScopeNotReparse(info os.FileInfo) bool {
	attr, _ := info.Sys().(*syscall.Win32FileAttributeData)
	return attr != nil && attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func ScopeRegularFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && ScopeNotReparse(info)
}

func OpenScopeFile(path string) (*os.File, error) {
	return openScopeWindowsFile(path, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, 0)
}

func openScopeWindowsFile(path string, access, share, flags uint32) (*os.File, error) {
	// This path has already been validated as a local drive spelling. Do not
	// follow a reparse point swapped in at the final component before opening.
	// The extended form preserves ordinary long paths.
	p, err := syscall.UTF16PtrFromString("\\\\?\\" + path)
	if err != nil {
		return nil, err
	}
	fd, err := syscall.CreateFile(p, access, share, nil, syscall.OPEN_EXISTING, flags|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
