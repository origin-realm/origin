//go:build !windows

package timeline

import (
	"os"
	"syscall"
)

func portableLocalVolume(string) bool { return true }

func portableUnlinked(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (info.IsDir() || stat.Nlink == 1)
}

func openPortableFile(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open portable file", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}
