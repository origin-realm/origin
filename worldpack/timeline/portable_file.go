package timeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CheckPortableDirectory checks an absolute local path without following
// symlinks or reparse points in any component.
func CheckPortableDirectory(dir string) error {
	_, err := portableDirectory(dir)
	return err
}

func portableAbsolutePath(path string) (string, error) {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", fmt.Errorf("not a clean absolute portable path: %q", path)
	}
	return path, nil
}

func portableDirectory(dir string) (os.FileInfo, error) {
	absolute, err := portableAbsolutePath(dir)
	if err != nil {
		return nil, err
	}
	if !portableLocalVolume(absolute) {
		return nil, fmt.Errorf("not a local portable path: %q", absolute)
	}
	volume := filepath.VolumeName(absolute)
	path := volume + string(filepath.Separator)
	parts := strings.Split(absolute[len(path):], string(filepath.Separator))
	paths := []string{path}
	for _, part := range parts {
		if part == "" {
			continue
		}
		if !filepath.IsLocal(part) {
			return nil, fmt.Errorf("not a portable directory component: %q", part)
		}
		path = filepath.Join(path, part)
		paths = append(paths, path)
	}
	var info os.FileInfo
	for _, path := range paths {
		info, err = os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || !portableUnlinked(info) {
			return nil, fmt.Errorf("not a plain directory: %q", path)
		}
	}
	return info, nil
}

// OpenPortableFile opens a named, singly linked regular file under an
// explicitly authorized directory. The caller must close the returned handle.
func OpenPortableFile(dir, name string) (*os.File, error) {
	if !filepath.IsLocal(name) || name == "." || filepath.Clean(name) != name {
		return nil, fmt.Errorf("not a portable file name: %q", name)
	}
	absolute, err := portableAbsolutePath(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(absolute, name)
	if err := CheckPortableDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || !portableUnlinked(before) {
		return nil, fmt.Errorf("not a plain file: %q", path)
	}
	f, err := openPortableFile(path)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err == nil && (!actual.Mode().IsRegular() || !portableUnlinked(actual) || !os.SameFile(before, actual)) {
		err = fmt.Errorf("file identity changed: %q", path)
	}
	if err == nil {
		err = RecheckPortableFile(f)
	}
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// RecheckPortableFile checks that the path still names the open portable file.
func RecheckPortableFile(f *os.File) error {
	if err := CheckPortableDirectory(filepath.Dir(f.Name())); err != nil {
		return err
	}
	named, err := os.Lstat(f.Name())
	if err != nil {
		return err
	}
	actual, err := f.Stat()
	if err != nil {
		return err
	}
	return checkPortableFileIdentity(f.Name(), named, actual)
}

func checkPortableFileIdentity(path string, named, actual os.FileInfo) error {
	if !named.Mode().IsRegular() || !portableUnlinked(named) || !os.SameFile(named, actual) {
		return fmt.Errorf("file identity changed: %q", path)
	}
	return nil
}
