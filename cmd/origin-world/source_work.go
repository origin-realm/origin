package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/localenv"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const sourceWorkFlag = "--source-work"
const sourceWorkUsage = "open --source-work does not accept a world name, directory, or other options."

func openSourceWork(ctx context.Context, emit entry.Emit) error {
	dir, err := os.Getwd()
	if err != nil {
		return entry.Invalid("Cannot determine the checkout. From its root, run go run -mod=readonly ./cmd/origin-world open --source-work.")
	}
	e, err := sourceWorkEngine(dir, localenv.SourceDataDirectory())
	if err != nil {
		return err
	}
	return serveOpenedInstalled(ctx, ctx, e, "", 0, emit)
}

func sourceWorkEngine(dir, userData string) (entry.Engine, error) {
	w, checkout, err := localenv.ResolveSourceWorkspace(dir, userData)
	if err != nil {
		return entry.Engine{}, entry.Invalid(err.Error())
	}
	if err := checkSourceWorkPaths(w, checkout); err != nil {
		return entry.Engine{}, err
	}
	// This preset deliberately has no external mounts, installed sidecar,
	// owned model, browser launch, or inherited workspace configuration.
	residences, err := (entry.Residences{}).WithLocal(w.LocalResidence, w.Histories, w.State, checkout)
	if err != nil {
		return entry.Engine{}, err
	}
	return installedWorldEngine(w.Histories, residences), nil
}

func checkSourceWorkPaths(w localenv.Workspace, checkout string) error {
	bad := entry.Invalid("Local workspace is unavailable, overlaps the source checkout, contains a junction, or is in use; no old volume will be migrated and no alternate location will be used.")
	// Portable checks walk existing parents before children and never create a path.
	for _, path := range []string{w.Histories, w.State, w.LocalResidence,
		filepath.Join(w.LocalResidence, "materials", "resident")} {
		if err := timeline.CheckPortableDirectory(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return bad
		}
	}
	if sourceWorkContains(checkout, w.Root) || sourceWorkContains(w.Root, checkout) {
		return bad
	}
	// Check only the writable book's fixed native files; do not read their contents.
	for _, name := range []string{"cut.json", "history.jsonl", "owner.lock"} {
		file, err := timeline.OpenPortableFile(w.LocalResidence, name)
		if err == nil {
			err = file.Close()
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return bad
		}
	}
	return nil
}

func sourceWorkContains(root, path string) bool {
	if relative, err := filepath.Rel(root, path); err == nil &&
		relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return true
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	for dir := path; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err == nil && os.SameFile(info, rootInfo) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}
