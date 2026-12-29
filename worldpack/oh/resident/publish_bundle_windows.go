package resident

import (
	"path/filepath"
	"strings"
	"syscall"
)

func bundlePhysicalSpelling(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	return err == nil && strings.EqualFold(resolved, path)
}

func renameBundle(from, to string) error {
	source, err := syscall.UTF16PtrFromString(`\\?\` + from)
	if err != nil {
		return err
	}
	target, err := syscall.UTF16PtrFromString(`\\?\` + to)
	if err != nil {
		return err
	}
	return syscall.MoveFile(source, target)
}

func publishKeptRecord(from, to string) error {
	// MoveFile publishes an immutable record without replacing an existing name.
	return renameBundle(from, to)
}
