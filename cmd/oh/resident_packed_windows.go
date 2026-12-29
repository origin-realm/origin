package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

const packedOfflineSupported = true

type windowsPackedDirectory struct {
	path string
	dirs []*os.File
}

func openOfflinePackedDirectory(path string, expected os.FileInfo) (offlinePackedDirectory, error) {
	root := &windowsPackedDirectory{path: path}
	for _, name := range offlinePackedAncestors(path) {
		p, err := syscall.UTF16PtrFromString("\\\\?\\" + name)
		if err != nil {
			root.Close()
			return nil, err
		}
		// Do not share DELETE: no opened ancestor may be replaced while we
		// open the next component or publish the final file.
		const readAttributes = 0x80
		fd, err := syscall.CreateFile(p, readAttributes, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
			nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			root.Close()
			return nil, err
		}
		f := os.NewFile(uintptr(fd), name)
		root.dirs = append(root.dirs, f)
		info, err := f.Stat()
		if err != nil || !info.IsDir() || !residentScopeNotReparse(info) || name == path && !os.SameFile(expected, info) {
			root.Close()
			return nil, errors.New("directory was replaced")
		}
	}
	return root, nil
}

func (d *windowsPackedDirectory) Close() {
	for i := len(d.dirs) - 1; i >= 0; i-- {
		d.dirs[i].Close()
	}
}

func (d *windowsPackedDirectory) Open(name string) (*os.File, error) {
	return openResidentScopeConfig(filepath.Join(d.path, name))
}

func (d *windowsPackedDirectory) Publish(name string, raw []byte) error {
	return saveResidentBytes(filepath.Join(d.path, name), raw)
}
