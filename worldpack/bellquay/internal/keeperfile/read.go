// Package keeperfile reads the private shift and its external handoff
// under the same ordinary-file and single-link requirements.
package keeperfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var ErrChanged = errors.New("bellquay: keeper evidence changed; inspect the original save")

// Root checks the directory and each ancestor; a fresh leaf need not exist.
func Root(directory string, fresh bool) (string, error) {
	if directory == "" {
		return "", errors.New("bellquay: missing keeper directory")
	}
	root, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	path := root
	if fresh {
		path = filepath.Dir(root)
	}
	for {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || !Plain(info) {
			return "", fmt.Errorf("bellquay: not an ordinary directory: %q", path)
		}
		if filepath.Dir(path) == path {
			return root, nil
		}
		path = filepath.Dir(path)
	}
}

// OpenBounded opens a nonempty ordinary, single-link file for reading.
// The caller owns the descriptor and the returned pre-open identity.
func OpenBounded(path string, limit int64) (*os.File, os.FileInfo, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !before.Mode().IsRegular() || !Plain(before) || before.Size() <= 0 || before.Size() > limit {
		return nil, nil, ErrChanged
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil || !os.SameFile(before, info) || !singleLink(file, info) {
		return nil, nil, errors.Join(ErrChanged, file.Close())
	}
	return file, before, nil
}

// Read pins the file identity as well as its bounded nonempty content.
func Read(path string, limit int64) (_ []byte, _ os.FileInfo, err error) {
	file, before, err := OpenBounded(path, limit)
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	data, err := io.ReadAll(io.LimitReader(file, before.Size()+1))
	if err != nil {
		return nil, nil, err
	}
	after, err := os.Lstat(path)
	if err != nil || !after.Mode().IsRegular() || !Plain(after) || !os.SameFile(before, after) ||
		!singleLink(file, after) || int64(len(data)) != before.Size() || after.Size() != before.Size() ||
		!before.ModTime().Equal(after.ModTime()) {
		return nil, nil, ErrChanged
	}
	return data, after, nil
}
