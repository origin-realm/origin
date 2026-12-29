package localenv

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	slotPrefix = "ORIGIN-"
	slotMarker = "local-app-slot.txt"
)

// InInstalledSlot reserves the retired launcher location and marker so that
// the CLI cannot accidentally treat either one as a standalone directory.
func InInstalledSlot(programDir string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	for dir := filepath.Clean(programDir); ; dir = filepath.Dir(dir) {
		if isInstalledSlotName(filepath.Base(dir)) {
			return true
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if !filepath.IsAbs(programDir) || !plainWorkspaceAncestors(programDir) {
		return false
	}
	_, err := os.Lstat(filepath.Join(programDir, slotMarker))
	return !errors.Is(err, os.ErrNotExist)
}

func isInstalledSlotName(name string) bool {
	if len(name) != len(slotPrefix)+64 || !strings.EqualFold(name[:len(slotPrefix)], slotPrefix) {
		return false
	}
	for _, ch := range name[len(slotPrefix):] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", ch) {
			return false
		}
	}
	return true
}
