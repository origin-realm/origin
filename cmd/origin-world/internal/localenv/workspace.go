package localenv

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	workspaceMarker = "local-install.txt"
)

type Workspace struct {
	Mode, Root, Histories, State, LocalResidence string
}

// ResolveWorkspace admits only a standalone directory. Installation markers
// are negative evidence: never treat an old installation as a fresh workspace.
func ResolveWorkspace(programDir, mode string) (Workspace, error) {
	blocked := errors.New("The CLI cannot open this workspace as a standalone directory; no alternate workspace was opened.")
	if !filepath.IsAbs(programDir) || mode != "" && mode != "portable" {
		return Workspace{}, blocked
	}
	programDir = filepath.Clean(programDir)
	if !localWorkspaceVolume(programDir) || !plainWorkspaceAncestors(programDir) || InInstalledSlot(programDir) {
		return Workspace{}, blocked
	}
	if _, err := os.Lstat(filepath.Join(programDir, workspaceMarker)); !errors.Is(err, os.ErrNotExist) {
		return Workspace{}, blocked
	}
	if !portableWorkspaceClear(programDir) {
		return Workspace{}, blocked
	}
	return workspaceAt(programDir, "portable"), nil
}

// Do not silently create or write a portable book when the fixed install
// location could already hold state and its selecting marker is missing. Only
// check metadata; the sibling need not contain valid data to be ambiguous.
func portableWorkspaceClear(programDir string) bool {
	parent := filepath.Dir(programDir)
	work := workspaceAt(filepath.Join(parent, "work"), "installed")
	if !plainWorkspaceAncestors(parent) {
		return false
	}
	info, err := os.Lstat(work.Root)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !info.IsDir() || workspaceReparse(info) {
		return false
	}
	programInfo, err := os.Lstat(programDir)
	if err != nil || !programInfo.IsDir() || workspaceReparse(programInfo) {
		return false
	}
	if os.SameFile(programInfo, info) {
		return true // a portable program can itself be in a folder named work
	}
	// Absence of one kind of persisted state does not clear the others.
	// A present but unreadable/invalid marker is also ambiguous.
	return workspaceFileAbsent(work.Root, "cut.json", "residence", "acceptance") &&
		workspaceFileAbsent(work.Root, "last.json", ".origin") &&
		workspaceFileAbsent(work.Root, "resumed-worlds") &&
		workspaceHistoriesClear(work.Histories)
}

func workspaceFileAbsent(root, name string, subdirs ...string) bool {
	for _, subdir := range subdirs {
		root = filepath.Join(root, subdir)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || !info.IsDir() || workspaceReparse(info) {
			return false
		}
	}
	_, err := os.Lstat(filepath.Join(root, name))
	return errors.Is(err, os.ErrNotExist)
}

func workspaceHistoriesClear(path string) bool {
	observed, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !observed.IsDir() || workspaceReparse(observed) {
		return false
	}
	dir, err := os.Open(path)
	if err != nil {
		return false
	}
	defer dir.Close()
	opened, err := dir.Stat()
	current, statErr := os.Lstat(path)
	if err != nil || statErr != nil || !opened.IsDir() || !current.IsDir() ||
		workspaceReparse(opened) || workspaceReparse(current) ||
		!os.SameFile(observed, opened) || !os.SameFile(current, opened) {
		return false
	}

	// Inspect at most two first-level entries. One regular README is
	// ordinary packaging; any other activity could be an old installation.
	entries, err := dir.ReadDir(1)
	if len(entries) == 0 {
		return errors.Is(err, io.EOF)
	}
	if err != nil {
		return false
	}
	switch strings.ToLower(entries[0].Name()) {
	case "readme", "readme.md", "readme.txt":
		info, err := entries[0].Info()
		if err != nil || !plainWorkspaceFile(info) {
			return false
		}
	default:
		return false
	}
	entries, err = dir.ReadDir(1)
	return len(entries) == 0 && errors.Is(err, io.EOF)
}

// Inspect parents before children so an invalid workspace path never leads
// the probe through a directory reparse point.
func plainWorkspaceAncestors(path string) bool {
	parent := filepath.Dir(path)
	if parent != path && !plainWorkspaceAncestors(parent) {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && !workspaceReparse(info)
}

func workspaceAt(root, mode string) Workspace {
	return Workspace{Mode: mode, Root: root, Histories: filepath.Join(root, "histories"),
		State: filepath.Join(root, ".origin"), LocalResidence: filepath.Join(root, "residence", "acceptance")}
}

func plainWorkspaceFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && !workspaceReparse(info)
}
