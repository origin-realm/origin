package main

import (
	"errors"
	"io"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// loadResidentForkHost reads only CLI-selected local sources. Work and
// history paths are excluded before reading or compiling a law.
func loadResidentForkHost(root, workRoot, ruleFile, forkFile string, nextFiles []string) (taskHost, error) {
	if ruleFile == "" || (forkFile == "" && len(nextFiles) != 0) {
		return taskHost{}, entry.Invalid("A resident fork must explicitly select a task-v1 root law; --trusted-next must follow --trusted-fork.")
	}
	histories, err := filepath.Abs(root)
	if err != nil || timeline.CheckPortableDirectory(histories) != nil {
		return taskHost{}, entry.Invalid("A resident fork requires an existing local history store with no links.")
	}
	var work string
	if workRoot != "" {
		work = filepath.Clean(workRoot)
		if !filepath.IsAbs(work) || timeline.CheckPortableDirectory(work) != nil ||
			pathWithinRoot(histories, work) || pathWithinRoot(work, histories) {
			return taskHost{}, entry.Invalid("The local work volume must be an absolute directory that does not overlap the history store.")
		}
	}
	read := func(path string) ([]byte, error) {
		local, err := filepath.Abs(path)
		if err != nil || pathWithinRoot(histories, local) || (work != "" && pathWithinRoot(work, local)) {
			return nil, entry.Invalid("The source law must be explicitly selected by the operator outside both the work volume and history store.")
		}
		return readResidentForkLaw(local)
	}
	rootSource, err := read(ruleFile)
	if err != nil {
		return taskHost{}, err
	}
	return loadTaskHost(rootSource, forkFile, nextFiles, read)
}

func pathWithinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func readResidentForkLaw(path string) ([]byte, error) {
	if filepath.Ext(path) != ".star" {
		return nil, entry.Invalid("--trusted-rule needs a .star file")
	}
	file, err := timeline.OpenPortableFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, err
	}
	source, readErr := io.ReadAll(io.LimitReader(file, trustedRuleSourceLimit+1))
	if err := errors.Join(readErr, timeline.RecheckPortableFile(file), file.Close()); err != nil {
		return nil, err
	}
	if len(source) > trustedRuleSourceLimit || !utf8.Valid(source) {
		return nil, entry.Invalid("The locally selected source law must be UTF-8 and at most 16 KiB.")
	}
	return source, nil
}
