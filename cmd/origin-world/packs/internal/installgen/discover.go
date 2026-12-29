// Package installgen checks and renders the compiled catalogue without
// running world code or modifying the source checkout.
package installgen

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func packRoot(path string) (root, checkout string, err error) {
	if path == "" {
		return "", "", errors.New("select the cmd/origin-world/packs directory")
	}
	root, err = filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	host := filepath.Dir(root)
	commands := filepath.Dir(host)
	if filepath.Base(root) != "packs" || filepath.Base(host) != "origin-world" || filepath.Base(commands) != "cmd" {
		return "", "", fmt.Errorf("%s: select the cmd/origin-world/packs directory", root)
	}
	if err := requirePlainDirectory(root); err != nil {
		return "", "", err
	}
	return root, filepath.Dir(commands), nil
}

// Walk from the volume root so we never descend through a linked ancestor.
func requirePlainDirectory(path string) error {
	if strings.HasPrefix(filepath.VolumeName(path), `\\`) {
		return fmt.Errorf("%s: network and device paths are not supported", path)
	}
	var parents []string
	for {
		parents = append(parents, path)
		parent := filepath.Dir(path)
		if parent == path {
			break
		}
		path = parent
	}
	for index := len(parents) - 1; index >= 0; index-- {
		parent := parents[index]
		info, err := os.Lstat(parent)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s: expected an ordinary directory, not a link", parent)
		}
	}
	return nil
}

func discover(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}

	// ReadDir orders by actual directory name. The reserved directories
	// support packs but never supply factories of their own.
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		switch name {
		case "internal", "testdata", "vendor":
			continue
		}
		dir := filepath.Join(root, name)
		if entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil, fmt.Errorf("%s: linked or irregular entry in pack root", dir)
		}
		if !entry.IsDir() {
			continue
		}
		found, err := hasProductionSource(dir)
		if err != nil {
			return nil, err
		}
		if found {
			if !validDir(name) {
				return nil, fmt.Errorf("%s: invalid world pack directory name", dir)
			}
			names = append(names, name)
		}
	}
	return names, nil
}

func hasProductionSource(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	var hasSource, nestedModule bool
	for _, entry := range entries {
		name := entry.Name()
		if name == "go.mod" {
			nestedModule = true
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") ||
			strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		if !entry.Type().IsRegular() {
			return false, fmt.Errorf("%s: Go source must be a regular file", filepath.Join(dir, name))
		}
		hasSource = true
	}
	if hasSource && nestedModule {
		return false, fmt.Errorf("%s: a world pack must not be a separate module", dir)
	}
	return hasSource, nil
}

func validDir(name string) bool {
	for i, c := range name {
		if 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || i > 0 && (c == '-' || c == '_') {
			continue
		}
		return false
	}
	return name != ""
}
