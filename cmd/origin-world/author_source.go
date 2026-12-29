package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
)

//go:embed author-template/*.txt
var authorTemplate embed.FS

const authorBridge = "origin_author_bridge.go"

func newAuthor(dir string) (err error) {
	if err := os.Mkdir(dir, 0700); err != nil {
		return fmt.Errorf("Could not create new world (existing directories will not be overwritten): %w", err)
	}
	created := make(map[string]os.FileInfo)
	defer func() {
		if err == nil {
			return
		}
		for path, original := range created {
			if current, statErr := os.Lstat(path); statErr == nil && os.SameFile(original, current) {
				_ = os.Remove(path)
			}
		}
		_ = os.Remove(dir) // Non-recursive: leave any concurrently added files alone.
	}()
	for _, name := range []string{"world.json", "world.go"} {
		raw, err := authorTemplate.ReadFile("author-template/" + name + ".txt")
		if err != nil {
			return err
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		info, err := f.Stat()
		if err != nil {
			return errors.Join(err, f.Close())
		}
		created[path] = info
		_, err = f.Write(raw)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

type authorSnapshot struct {
	files map[string][]byte
	sum   [sha256.Size]byte
}

func readAuthorSnapshot(dir string) (authorSnapshot, error) {
	files := make(map[string][]byte)
	var total int
	add := func(name string) error {
		name = filepath.Clean(name)
		if _, exists := files[name]; exists {
			return nil
		}
		data, err := readAuthorFile(dir, name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		total += len(data)
		if total > 32<<20 {
			return errors.New("Combined world source files exceed 32 MiB")
		}
		files[name] = data
		return nil
	}
	if err := add("world.json"); err != nil {
		return authorSnapshot{}, err
	}
	var references struct {
		Space   struct{ Nodes, Links json.RawMessage }
		Sources []struct{ File string }
	}
	raw := files["world.json"]
	if !utf8.Valid(raw) {
		return authorSnapshot{}, errors.New("world.json:1: declaration must be UTF-8 encoded")
	}
	if err := json.Unmarshal(raw, &references); err != nil {
		return authorSnapshot{}, authorJSONError(raw, err)
	}
	addReference := func(name, field string, path ...any) error {
		if !strings.EqualFold(filepath.Ext(name), ".json") {
			return pack.DeclarationFieldError(raw, fmt.Errorf("%s: data file %q must be JSON inside the world directory", field, name), path...)
		}
		if err := add(name); err != nil {
			return pack.DeclarationFieldError(raw, fmt.Errorf("%s: %w", field, err), path...)
		}
		return nil
	}
	for _, field := range []struct {
		key string
		raw json.RawMessage
	}{{"nodes", references.Space.Nodes}, {"links", references.Space.Links}} {
		if len(field.raw) > 0 && field.raw[0] == '"' {
			var name string
			if err := json.Unmarshal(field.raw, &name); err != nil {
				return authorSnapshot{}, authorJSONError(raw, err)
			}
			if err := addReference(name, "space."+field.key, "space", field.key); err != nil {
				return authorSnapshot{}, err
			}
		}
	}
	for index, source := range references.Sources {
		if source.File != "" {
			if err := addReference(source.File, fmt.Sprintf("sources[%d].file", index), "sources", index, "file"); err != nil {
				return authorSnapshot{}, err
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return authorSnapshot{}, err
	}
	for _, item := range entries {
		name := item.Name()
		if item.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if strings.EqualFold(name, authorBridge) {
			return authorSnapshot{}, fmt.Errorf("%s:1: this filename is reserved by origin-world", name)
		}
		if err := add(name); err != nil {
			return authorSnapshot{}, err
		}
	}
	for _, path := range pack.UIBlockFiles {
		if err := add(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return authorSnapshot{}, err
		}
	}
	// Use logical path order for the digest, keeping native keys for file access.
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, filepath.ToSlash(name))
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		data := files[filepath.FromSlash(name)]
		fmt.Fprintf(h, "%d:%s%d:", len(name), name, len(data))
		h.Write(data)
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return authorSnapshot{files: files, sum: sum}, nil
}

func readAuthorFile(dir, name string) ([]byte, error) {
	if !filepath.IsLocal(name) || strings.EqualFold(filepath.Base(name), "auth.json") {
		return nil, errors.New("Only ordinary files inside the bundle may be read")
	}
	path := filepath.Join(dir, name)
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	if resolved != path {
		return nil, errors.New("Bundle files cannot be links")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 8 << 20
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("An ordinary file no larger than 8 MiB is required")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(raw) > limit {
		return nil, errors.New("File exceeds 8 MiB")
	}
	return raw, err
}

func authorJSONError(raw []byte, err error) error {
	var offset int64
	var syntax *json.SyntaxError
	var field *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntax):
		offset = syntax.Offset
	case errors.As(err, &field):
		offset = field.Offset
	}
	line := 1 + bytes.Count(raw[:max(0, offset-1)], []byte{'\n'})
	return fmt.Errorf("world.json:%d: %w", line, err)
}

func (s authorSnapshot) copyTo(dir string) error {
	for name, contents := range s.files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, contents, 0600); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module origin-author\n\ngo 1.23\n"), 0600); err != nil {
		return err
	}
	bridge, err := authorTemplate.ReadFile("author-template/bridge.go.txt")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, authorBridge), bridge, 0600)
}
