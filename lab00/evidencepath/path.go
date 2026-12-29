// Package evidencepath resolves files inside an operator-selected, static
// evidence directory. Its contents must remain stable while in use.
package evidencepath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const maxPathBytes = 1024

var ErrUnsafePath = errors.New("symbolic link or special file")

func Root(root string) (string, error) {
	if root == "" {
		return "", errors.New("evidence root is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("evidence root must be a directory")
	}
	return canonical, nil
}

func ValidRelative(path string) bool {
	if path == "." || len(path) > maxPathBytes || !fs.ValidPath(path) {
		return false
	}
	if _, err := filepath.Localize(path); err != nil {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if len(part) > 255 || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") ||
			strings.ContainsAny(part, `\:*?"<>|`) || strings.IndexFunc(part, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

// Resolve walks one validated path component at a time, checking each before
// traversing it. The caller must first validate relative with ValidRelative.
// A linked or special leaf is not a valid evidence input.
func Resolve(root, relative string) (string, fs.FileInfo, error) {
	path := root
	parts := strings.Split(relative, "/")
	var info fs.FileInfo
	for i, part := range parts {
		path = filepath.Join(path, part)
		var err error
		info, err = os.Lstat(path)
		if err != nil {
			return "", nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return "", nil, ErrUnsafePath
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", nil, fs.ErrNotExist
		}
	}
	return path, info, nil
}
