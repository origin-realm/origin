package entry

import (
	"fmt"
	"path/filepath"
	"syscall"

	"github.com/origin-realm/origin/worldpack/oh/resident"
)

// Neither a scope edit nor replacing a directory entry is allowed while a
// controlled operation holds these handles. Retain file IDs, not paths or
// content fingerprints, to distinguish clones and same-name replacements.
func pinSharedProgram(dir string) ([3]string, func(), error) {
	var identity [3]string
	closeDir, err := pinHumanSeatStateDirectory(dir, false)
	if err != nil {
		return identity, nil, err
	}
	var handles []syscall.Handle
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = syscall.CloseHandle(handles[i])
		}
		closeDir()
	}
	for i, path := range []string{dir, filepath.Join(dir, resident.WorkScopeFile), filepath.Join(dir, "oh.exe")} {
		handle, ok := moveInOpenStablePath(path, i == 0)
		if !ok {
			closeAll()
			return identity, nil, sharedWorkStale
		}
		handles = append(handles, handle)
		var info syscall.ByHandleFileInformation
		if syscall.GetFileInformationByHandle(handle, &info) != nil || info.FileIndexHigh == 0 && info.FileIndexLow == 0 {
			closeAll()
			return identity, nil, sharedWorkStale
		}
		identity[i] = fmt.Sprintf("%08x:%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
		if i != 0 {
			identity[i] += fmt.Sprintf(":%d:%08x%08x", info.LastWriteTime.Nanoseconds(), info.FileSizeHigh, info.FileSizeLow)
		}
	}
	return identity, closeAll, nil
}

func pinSharedVolume(dir string, write bool) (string, func(), error) {
	if write {
		return pinHumanSeatVolume(dir, true)
	}
	return pinHumanSeatVolumePath(dir, filepath.Join(dir, "materials", "resident"), false)
}
