package timeline

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var moveFileExW = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

const (
	moveReplaceExisting = 0x1
	moveWriteThrough    = 0x8
)

// Replaceable in serial package tests to check the flags and returned error.
var moveTimelineFile = callMoveFileEx

func callMoveFileEx(from, to *uint16, flags uintptr) error {
	result, _, err := moveFileExW.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), flags)
	if result == 0 {
		return err
	}
	return nil
}

func replaceTimelineFile(source, target string) error {
	return moveTimelinePathOnDisk(source, target, moveReplaceExisting|moveWriteThrough)
}

func makeTimelineDirectories(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	info, err := os.Stat(dir)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		return &os.PathError{Op: "mkdir", Path: dir, Err: syscall.ENOTDIR}
	}
	if !errors.Is(err, os.ErrNotExist) || filepath.Dir(dir) == dir {
		return err
	}
	if err := makeTimelineDirectories(filepath.Dir(dir)); err != nil {
		return err
	}
	err = newTimelineDirectory(dir)
	if errors.Is(err, os.ErrExist) {
		// A concurrent opener may have published this directory first.
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			return nil
		}
	}
	return err
}

func newTimelineDirectory(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	staged, err := os.MkdirTemp(filepath.Dir(dir), ".timeline-dir-*")
	if err != nil {
		return err
	}
	// Stage beside the destination so the move stays on the same volume.
	// Do not replace an existing directory or use a copy-and-delete fallback.
	if err := moveTimelinePathOnDisk(staged, dir, moveWriteThrough); err != nil {
		_ = os.Remove(staged)
		return err
	}
	return nil
}

func moveTimelinePathOnDisk(source, target string, flags uintptr) error {
	from, err := timelineMovePath(source)
	if err != nil {
		return err
	}
	to, err := timelineMovePath(target)
	if err != nil {
		return err
	}
	if err := moveTimelineFile(from, to, flags); err != nil {
		return &os.LinkError{Op: "publish timeline path", Old: source, New: target, Err: err}
	}
	return nil
}

func timelineMovePath(path string) (*uint16, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Keep the long-path support of os.Rename when calling Win32 directly.
	if len(path) >= 248 && !strings.HasPrefix(path, `\\?\`) && !strings.HasPrefix(path, `\\.\`) {
		if strings.HasPrefix(path, `\\`) {
			path = `\\?\UNC\` + path[2:]
		} else {
			path = `\\?\` + path
		}
	}
	return syscall.UTF16PtrFromString(path)
}

// Published files and new directories use write-through moves above. Windows does
// not provide the POSIX directory fsync used by the other backend.
func syncTimelineDirectoryOnDisk(string) error { return nil }
func syncTimelineAncestors(string) error       { return nil }
