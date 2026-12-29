//go:build unix && go1.25

package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"syscall"
)

const packedOfflineSupported = true

type rootedPackedDirectory struct{ root *os.Root }

func openOfflinePackedDirectory(path string, expected os.FileInfo) (offlinePackedDirectory, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(expected, actual) {
		root.Close()
		return nil, errors.New("directory was replaced")
	}
	return &rootedPackedDirectory{root}, nil
}

func (d *rootedPackedDirectory) Close() { d.root.Close() }

func (d *rootedPackedDirectory) Open(name string) (*os.File, error) {
	return d.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func (d *rootedPackedDirectory) Publish(name string, raw []byte) error {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := ".oh-pack-" + hex.EncodeToString(suffix[:])
	f, err := d.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer d.root.Remove(tmp)
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return d.root.Link(tmp, name)
}
