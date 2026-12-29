package cove

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// DefaultDir is shared by the desktop reader and the resident writer. Do not
// resolve a relative default against two potentially different working dirs.
func DefaultDir() (string, error) {
	if dir := os.Getenv("GENESIS_DIR"); dir != "" {
		if !filepath.IsAbs(dir) {
			return "", errors.New("GENESIS_DIR must be an absolute path")
		}
		return filepath.Clean(dir), nil
	}
	userDir := os.UserConfigDir
	if runtime.GOOS == "windows" {
		userDir = os.UserCacheDir // %LOCALAPPDATA%, alongside ORIGIN/workroom
	}
	base, err := userDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(base) {
		return "", errors.New("no absolute user data directory was found; set GENESIS_DIR to an absolute path")
	}
	return filepath.Join(base, "ORIGIN", "worlds", "genesis"), nil
}
