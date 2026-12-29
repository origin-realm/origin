package localenv

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// SourceDataDirectory is the platform's persistent per-user data directory,
// not an Origin setting, the executable's build directory, or a cache.
func SourceDataDirectory() string {
	switch runtime.GOOS {
	case "windows":
		return os.Getenv("LOCALAPPDATA")
	case "darwin":
		home, _ := os.UserHomeDir()
		if filepath.IsAbs(home) {
			return filepath.Join(home, "Library", "Application Support")
		}
	default:
		if data := os.Getenv("XDG_DATA_HOME"); data != "" {
			return data
		}
		home, _ := os.UserHomeDir()
		if filepath.IsAbs(home) {
			return filepath.Join(home, ".local", "share")
		}
	}
	return ""
}

// ResolveSourceWorkspace validates the current module in a source checkout
// and its one fixed per-user layout. It never opens a book or creates a path.
func ResolveSourceWorkspace(moduleDir, userData string) (Workspace, string, error) {
	moduleDir = filepath.Clean(moduleDir)
	const fromRoot = "Cannot verify the ORIGIN checkout. From its root, run go run -mod=readonly ./cmd/origin-world open --source-work."
	rejected := errors.New(fromRoot)
	if !filepath.IsAbs(moduleDir) || !localWorkspaceVolume(moduleDir) || !plainWorkspaceAncestors(moduleDir) {
		return Workspace{}, "", rejected
	}
	checkout := moduleDir
	if sourceModule(checkout, "github.com/origin-realm/origin") {
		moduleDir = filepath.Join(checkout, "cmd", "origin-world")
	} else if filepath.Base(moduleDir) == "origin-world" && filepath.Base(filepath.Dir(moduleDir)) == "cmd" {
		checkout = filepath.Dir(filepath.Dir(moduleDir))
	} else {
		return Workspace{}, "", rejected
	}
	if !localWorkspaceVolume(moduleDir) || !plainWorkspaceAncestors(moduleDir) ||
		!sourceModule(checkout, "github.com/origin-realm/origin") {
		return Workspace{}, "", rejected
	}
	if _, err := os.Lstat(filepath.Join(moduleDir, "go.mod")); !errors.Is(err, os.ErrNotExist) &&
		!sourceModule(moduleDir, "github.com/origin-realm/origin/cmd/origin-world") {
		return Workspace{}, "", errors.New("The nested ORIGIN module declaration could not be verified.")
	}
	if info, err := os.Lstat(filepath.Join(moduleDir, "main.go")); err != nil || !plainWorkspaceFile(info) {
		return Workspace{}, "", errors.New("Cannot find the ordinary ORIGIN CLI source entry; no other workspace was opened.")
	}

	userData = filepath.FromSlash(userData)
	bad := errors.New("The local user-data directory is unavailable, contains a directory junction, or overlaps the source; old workbooks will not be migrated and no alternate location will be used.")
	if !filepath.IsAbs(userData) || filepath.Clean(userData) != userData || filepath.Dir(userData) == userData || !localWorkspaceVolume(userData) {
		return Workspace{}, "", bad
	}
	w := workspaceAt(filepath.Join(userData, "ORIGIN-Source"), "")
	w.LocalResidence = filepath.Join(w.Root, "work")
	return w, checkout, nil
}

func sourceModule(dir, module string) bool {
	path := filepath.Join(dir, "go.mod")
	info, err := os.Lstat(path)
	if err != nil || !plainWorkspaceFile(info) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !plainWorkspaceFile(opened) {
		return false
	}
	line, err := bufio.NewReader(io.LimitReader(f, 4096)).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "module "+module
}
