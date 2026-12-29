package entry

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const humanSeatOnWindows = true

var (
	humanSeatMove     = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")
	moveHumanSeatFile = callHumanSeatMove
)

// Use the same Windows publication flags as timeline: flushed file contents,
// a same-directory move with WRITE_THROUGH, and no copy/delete fallback.
func callHumanSeatMove(source, target string, flags uintptr) error {
	winName := func(path string) (*uint16, error) {
		if len(path) >= 248 && !strings.HasPrefix(path, `\\?\`) {
			path = `\\?\` + path
		}
		return syscall.UTF16PtrFromString(path)
	}
	from, err := winName(source)
	if err != nil {
		return err
	}
	to, err := winName(target)
	if err != nil {
		return err
	}
	result, _, err := humanSeatMove.Call(uintptr(unsafe.Pointer(from)), uintptr(unsafe.Pointer(to)), flags)
	if result == 0 {
		return err
	}
	return nil
}

func pinHumanSeatStateDirectory(path string, create bool) (func(), error) {
	var parents []string
	for ; filepath.Dir(path) != path; path = filepath.Dir(path) {
		parents = append(parents, path)
	}
	if !moveInLocalDrive(path) {
		return nil, humanSeatUnavailable
	}
	var handles []syscall.Handle
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = syscall.CloseHandle(handles[i])
		}
	}
	for i := len(parents) - 1; i >= 0; i-- {
		dir := parents[i]
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) && create {
			if err := publishHumanSeatDirectory(dir); err != nil {
				closeAll()
				return nil, err
			}
		} else if err != nil {
			closeAll()
			return nil, err
		}
		handle, ok := moveInOpenStablePath(dir, true)
		if !ok {
			closeAll()
			return nil, humanSeatUnavailable
		}
		handles = append(handles, handle)
	}
	return closeAll, nil
}

func publishHumanSeatDirectory(dir string) error {
	temporary, err := os.MkdirTemp(filepath.Dir(dir), ".human-seat-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary)
	err = moveHumanSeatFile(temporary, dir, humanSeatWriteThrough)
	if err != nil {
		// A different volume's process may have published the shared user
		// directory first. The caller verifies and pins the resulting directory.
		if _, exists := os.Lstat(dir); exists == nil && errors.Is(err, os.ErrExist) {
			return nil
		}
	}
	return err
}

// Share MoveIn's physical-volume lock without requiring or opening oh.exe.
func pinHumanSeatVolume(dir string, write bool) (string, func(), error) {
	leaf := dir
	if write {
		leaf = filepath.Join(dir, "materials", "resident")
	}
	return pinHumanSeatVolumePath(dir, leaf, write)
}

// A release preview takes the same physical lock as a confirmation, but
// only pins the volume directory: it neither needs nor creates an archive.
func pinHumanReleaseVolume(dir string, confirm bool) (string, func(), error) {
	if confirm {
		return pinHumanSeatVolume(dir, true)
	}
	return pinHumanSeatVolumePath(dir, dir, true)
}

func pinHumanSeatVolumePath(dir, leaf string, write bool) (string, func(), error) {
	var paths []string
	for ; filepath.Dir(leaf) != leaf; leaf = filepath.Dir(leaf) {
		paths = append(paths, leaf)
	}
	if !moveInLocalDrive(leaf) {
		return "", nil, humanSeatUnavailable
	}
	var handles []syscall.Handle
	var volume syscall.Handle
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = syscall.CloseHandle(handles[i])
		}
	}
	for i := len(paths) - 1; i >= 0; i-- {
		handle, ok := moveInOpenStablePath(paths[i], true)
		if !ok {
			closeAll()
			return "", nil, humanSeatUnavailable
		}
		handles = append(handles, handle)
		if paths[i] == dir {
			volume = handle
		}
	}
	var info syscall.ByHandleFileInformation
	if volume == 0 || syscall.GetFileInformationByHandle(volume, &info) != nil || info.FileIndexHigh == 0 && info.FileIndexLow == 0 {
		closeAll()
		return "", nil, humanSeatUnavailable
	}
	key := fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	if !write {
		return key, closeAll, nil
	}
	unlock, err := lockMoveInVolume(info)
	if err != nil {
		closeAll()
		return "", nil, humanSeatBusy
	}
	return key, func() { unlock(); closeAll() }, nil
}
