package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const ruleFuturesMarkerName = "rule-futures.json"
const ruleFuturesMarkerLimit = 4096
const ruleFuturesReadMeName = "READ-ME.txt"

var ruleFuturesRuleNames = [2]string{"original.star", "revision.star"}

type ruleFuturesDirectory struct {
	path string
	info os.FileInfo
}

type ruleFuturesFile struct {
	data []byte
	info os.FileInfo
}

func (f ruleFuturesFile) same(other ruleFuturesFile) bool {
	return os.SameFile(f.info, other.info) && bytes.Equal(f.data, other.data)
}

func ruleFuturesAbsolutePath(path string) (string, error) {
	path = filepath.FromSlash(path)
	volume := filepath.VolumeName(path)
	if !filepath.IsAbs(path) && !filepath.IsLocal(path) {
		return "", entry.Invalid("Select a clean local rule-futures path.")
	}
	for _, part := range strings.Split(filepath.ToSlash(path[len(volume):]), "/") {
		if part == "" {
			continue
		}
		if part == "." || part == ".." || !filepath.IsLocal(part) ||
			volume != "" && strings.TrimRight(part, ". ") != part {
			return "", entry.Invalid("Select a clean local rule-futures path with no traversal or alias components.")
		}
	}
	return filepath.Abs(path)
}

func inspectRuleFuturesDirectory(path string) (ruleFuturesDirectory, error) {
	if err := timeline.CheckPortableDirectory(path); err != nil {
		return ruleFuturesDirectory{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return ruleFuturesDirectory{}, err
	}
	if !info.IsDir() {
		return ruleFuturesDirectory{}, entry.Invalid("A rule-futures path must be an ordinary local directory.")
	}
	return ruleFuturesDirectory{path, info}, nil
}

func (dir ruleFuturesDirectory) check() error {
	current, err := inspectRuleFuturesDirectory(dir.path)
	if err != nil {
		return err
	}
	if !os.SameFile(dir.info, current.info) {
		return entry.Invalid("The selected rule-futures directory changed.")
	}
	return nil
}

func newRuleFuturesDirectory(output string) (ruleFuturesDirectory, error) {
	path, err := ruleFuturesAbsolutePath(output)
	if err != nil {
		return ruleFuturesDirectory{}, err
	}
	parent, err := inspectRuleFuturesDirectory(filepath.Dir(path))
	if err != nil {
		return ruleFuturesDirectory{}, fmt.Errorf("The output parent must be an existing ordinary local directory: %w", err)
	}
	// Do not create new output within an existing history, an installation
	// slot, or another completed pair. Look only at fixed markers, not data.
	for dir := parent.path; ; dir = filepath.Dir(dir) {
		for _, name := range []string{"history.jsonl", "owner.lock", "local-install.txt", ruleFuturesMarkerName} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				return ruleFuturesDirectory{}, entry.Invalid("Select an output location outside existing histories, installations, and rule-futures pairs.")
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if err := parent.check(); err != nil {
		return ruleFuturesDirectory{}, err
	}
	if err := os.Mkdir(path, 0700); err != nil {
		return ruleFuturesDirectory{}, fmt.Errorf("Could not exclusively create the new rule-futures directory; nothing was overwritten: %w", err)
	}
	if err := parent.check(); err != nil {
		return ruleFuturesDirectory{}, err
	}
	return inspectRuleFuturesDirectory(path)
}

func (dir ruleFuturesDirectory) write(name string, data []byte) error {
	if err := dir.check(); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir.path, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	return errors.Join(file.Sync(), file.Close(), dir.check())
}

func readRuleFuturesSources(dir ruleFuturesDirectory) ([2]ruleFuturesFile, error) {
	var files [2]ruleFuturesFile
	if err := dir.check(); err != nil {
		return files, err
	}
	for i, name := range ruleFuturesRuleNames {
		var err error
		files[i], err = readRuleFuturesSource(filepath.Join(dir.path, name))
		if err != nil {
			return files, err
		}
	}
	return files, dir.check()
}

func readRuleFuturesSource(path string) (ruleFuturesFile, error) {
	if filepath.Ext(path) != ".star" {
		return ruleFuturesFile{}, entry.Invalid("Rule futures require two explicit .star files.")
	}
	return readRuleFuturesFile(path, trustedRuleSourceLimit)
}

func readRuleFuturesFile(path string, limit int) (ruleFuturesFile, error) {
	file, err := timeline.OpenPortableFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return ruleFuturesFile{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ruleFuturesFile{}, err
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return ruleFuturesFile{}, err
	}
	if len(data) > limit {
		return ruleFuturesFile{}, entry.Invalid("A rule-futures file exceeds its size limit.")
	}
	if err := timeline.RecheckPortableFile(file); err != nil {
		return ruleFuturesFile{}, err
	}
	return ruleFuturesFile{data, info}, nil
}

func ruleFuturesReadMe(evidence ruleFuturesEvidence) []byte {
	var text strings.Builder
	fmt.Fprintf(&text, "ORIGIN task-v1 rule futures\n\nWorld: %s\nCut: step %d, prefix %s\nOriginal: main, step %d, digest %s\nRevision: changed, step %d, digest %s\n\n",
		evidence.OriginalLaw, evidence.At, evidence.Prefix, evidence.OriginalHead, evidence.OriginalDigest, evidence.ChangedHead, evidence.ChangedDigest)
	fmt.Fprintln(&text, "Review original.star and revision.star. Only if you trust both local files, run your own trusted origin-world executable from this directory:")
	fmt.Fprintf(&text, "  origin-world verify-rules --trust-local-rules --at %d \"$PWD\"\n\n", evidence.At)
	fmt.Fprintln(&text, "Preserve this directory unchanged. To continue an active history, copy the entire directory without links to a new local directory and run from the copy. Use either command as appropriate:")
	base := fmt.Sprintf("  origin-world run --root histories --world %s --trusted-rule original.star", evidence.OriginalLaw)
	if evidence.OriginalHead < taskMaxSteps {
		fmt.Fprintf(&text, "%s --history main --to %d\n", base, evidence.OriginalHead+1)
	}
	if evidence.ChangedHead < taskMaxSteps {
		fmt.Fprintf(&text, "%s --history changed --trusted-fork revision.star --to %d\n", base, evidence.ChangedHead+1)
	}
	if evidence.OriginalHead == taskMaxSteps || evidence.ChangedHead == taskMaxSteps {
		fmt.Fprintln(&text, "A history at the task-v1 step limit cannot take another step.")
	}
	fmt.Fprintln(&text, "These commands cannot continue a rule that has marked itself done. A continued copy no longer matches this pair's delivered heads; use ordinary verify with the corresponding rules to verify the continued history.")
	fmt.Fprintln(&text, "\nThe pair contains local rule source and native history data. It is unsigned and grants no permissions. Replay checks the supplied rules and histories together; it does not prove their authorship or origin. Only share with someone authorized to read the complete pair.")
	return []byte(text.String())
}
