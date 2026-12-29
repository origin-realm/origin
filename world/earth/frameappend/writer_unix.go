//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package frameappend

import (
	"errors"
	"os"
	"syscall"
)

func openExclusive(path string) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(err, syscall.Close(fd))
	}
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil {
		return nil, errors.Join(err, syscall.Close(fd))
	}
	if stat.Mode&syscall.S_IFMT != syscall.S_IFREG || stat.Nlink != 1 {
		return nil, errors.Join(errors.New("film: output cannot be a symlink, hard link or special file"), syscall.Close(fd))
	}
	return os.NewFile(uintptr(fd), path), nil
}
