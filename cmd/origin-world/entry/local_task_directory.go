package entry

import "github.com/origin-realm/origin/worldpack/timeline"

// LocalTaskDirectoryID identifies the actual local directory for the host's
// private binding. Its value is never part of a task projection.
func LocalTaskDirectoryID(dir string) (string, error) {
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return "", err
	}
	_, id, err := captureLocalBook(dir, true)
	return id, err
}
