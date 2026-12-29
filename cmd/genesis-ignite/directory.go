package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	packName      = "ignite-world.json"
	lockName      = "ignite-writer.lock"
	sessionPrefix = "ignite-session-"
)

// A fresh run can initialize only a dedicated directory. In particular, an
// old world with other filenames is not silently treated as a fresh world.
func checkDirectory(dir string, writable bool) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("-dir must be a real existing directory")
	}
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if physical != dir && (runtime.GOOS != "windows" || !strings.EqualFold(physical, dir)) {
		return errors.New("-dir must not lead through a filesystem link")
	}
	ledgerExists := false
	for _, name := range []string{bookName, packName, proofName, lockName, alarmName, recapName, statusName, statusNoteName} {
		info, err := os.Lstat(filepath.Join(dir, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return err
		case !info.Mode().IsRegular():
			return fmt.Errorf("experiment artifact %q is not a regular file", name)
		case name == bookName:
			ledgerExists = true
		}
	}
	if ledgerExists {
		return nil
	}
	if !writable {
		return fmt.Errorf("no native offline-v1 ledger at -dir (older books are not accepted): %w", os.ErrNotExist)
	}
	members, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, member := range members {
		switch member.Name() {
		case "STOP", lockName:
		default:
			return fmt.Errorf("-dir is not an empty experiment directory or a native offline-v1 run (%q exists)", member.Name())
		}
	}
	return nil
}
