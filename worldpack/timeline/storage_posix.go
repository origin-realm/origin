//go:build !windows

package timeline

import (
	"errors"
	"os"
	"path/filepath"
)

func replaceTimelineFile(source, target string) error { return os.Rename(source, target) }

func makeTimelineDirectories(dir string) error { return os.MkdirAll(dir, 0o755) }
func newTimelineDirectory(dir string) error    { return os.Mkdir(dir, 0o755) }

func syncTimelineDirectoryOnDisk(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Before publishing the first cut, persist all directory names leading to it.
// An earlier attempt may have created some directories but failed to sync
// them; existence on retry does not prove durability.
func syncTimelineAncestors(dir string) error {
	path, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	for {
		parent := filepath.Dir(path)
		if err := syncTimelineDirectory(parent); err != nil {
			return err
		}
		if parent == path {
			return nil
		}
		path = parent
	}
}
