//go:build linux && !go1.25

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// The older Linux standard library has no os.Root.Link. Pin the directory
// with a descriptor and publish relative to the kernel's own descriptor path.
type linuxPackedDirectory struct{ dir *os.File }

const packedOfflineSupported = true

func openOfflinePackedDirectory(path string, expected os.FileInfo) (offlinePackedDirectory, error) {
	fd, err := syscall.Open(path, syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	actual, err := f.Stat()
	if err != nil || !os.SameFile(expected, actual) {
		f.Close()
		return nil, errors.New("directory was replaced")
	}
	return &linuxPackedDirectory{f}, nil
}

func (d *linuxPackedDirectory) Close() { d.dir.Close() }

func (d *linuxPackedDirectory) Open(name string) (*os.File, error) {
	fd, err := syscall.Openat(int(d.dir.Fd()), name, syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func (d *linuxPackedDirectory) Publish(name string, raw []byte) error {
	dir := fmt.Sprintf("/proc/self/fd/%d", d.dir.Fd())
	return saveResidentBytes(filepath.Join(dir, name), raw)
}
