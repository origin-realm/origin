//go:build !windows

package resident

import (
	"os"
	"path/filepath"
	"slices"
)

func scopePathInfo(path string, directory bool) scopePathIdentity {
	if !directory {
		info, err := os.Lstat(path)
		if err != nil || !ScopeRegularFile(info) {
			return nil
		}
		return scopePathIdentity{info}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return nil
	}
	var identity scopePathIdentity
	for {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return nil
		}
		identity = append(identity, info)
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	slices.Reverse(identity)
	return identity
}

func ScopeRegularFile(info os.FileInfo) bool {
	return info.Mode().IsRegular()
}

func OpenScopeFile(path string) (*os.File, error) { return os.Open(path) }
