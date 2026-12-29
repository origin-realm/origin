package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

var (
	errBundleExtractUsage = errors.New("Usage: oh read-bundle <absolute-bundle-root> extract --id <task-id> --sha256 <original-sha256> --bytes <positive-byte-count> --out <absolute-new-file>")
	errBundleExtractRead  = errors.New("Could not verify the bundle. Select the intact local bundle directory containing this-ledger.")
	errBundleExtractScope = errors.New("Expected one ordinary materials task in a standalone bundle.")
	errBundleExtractMatch = errors.New("The bundled original does not match the supplied task ID, byte count, and SHA-256.")
	errBundleExtractPath  = errors.New("Choose a new file in an existing, link-free local directory outside the bundle.")
	errBundleExtractSave  = errors.New("Could not save the verified original without overwriting. Check that the output directory is writable and supports hard links.")
)

type bundleExtractOptions struct {
	id     string
	digest oh.Ref
	size   int64
	out    string
}

func parseBundleExtractOptions(args []string) (bundleExtractOptions, error) {
	flags := flag.NewFlagSet("extract", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	values := make(map[string]string)
	for _, name := range []string{"id", "sha256", "bytes", "out"} {
		flags.Func(name, "", func(value string) error {
			if _, duplicate := values[name]; duplicate {
				return errBundleExtractUsage
			}
			values[name] = value
			return nil
		})
	}
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || len(values) != 4 {
		return bundleExtractOptions{}, errBundleExtractUsage
	}
	digest := oh.Ref(strings.ToLower(strings.TrimSpace(values["sha256"])))
	size, err := strconv.ParseInt(values["bytes"], 10, 64)
	if err != nil || size <= 0 || !rules.ValidRef(digest) || strings.TrimSpace(values["id"]) == "" {
		return bundleExtractOptions{}, errBundleExtractUsage
	}
	return bundleExtractOptions{id: values["id"], digest: digest, size: size, out: values["out"]}, nil
}

func runReadBundleExtract(ctx context.Context, root string, args []string) error {
	opts, err := parseBundleExtractOptions(args)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	root = filepath.FromSlash(root)
	if len(root) > len(filepath.VolumeName(root))+1 {
		root = strings.TrimSuffix(root, string(filepath.Separator))
	}
	root = bundleExtractLocalPath(root)
	if root == "" {
		return errBundleExtractRead
	}
	out := bundleExtractLocalPath(opts.out)
	if out == "" {
		return errBundleExtractPath
	}
	ledger, err := resident.PortableBundleLedger(root)
	if err != nil {
		return errBundleExtractRead
	}
	bundle, err := os.Lstat(root)
	if err != nil || !bundle.IsDir() {
		return errBundleExtractRead
	}
	parent := bundleExtractOutputDirectory(out, bundle)
	if parent == nil {
		return errBundleExtractPath
	}

	// Use the same strict portable replay as read-bundle handoff. Take only
	// the original bytes it already verified, without reopening the archive.
	snapshot, detail, err := resident.ReadPortableMaterial(ctx, ledger, opts.id)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err != nil {
		return errBundleExtractRead
	}
	rows := snapshot.Rows()
	if _, continued := snapshot.Continuation(); continued || len(rows) != 1 ||
		!resident.OnlyMaterial(rows[0].Question) || rows[0].Question.MaterialChecker != "" || detail.Contract != "" {
		return errBundleExtractScope
	}
	raw := []byte(detail.Original)
	if detail.Task.Task != opts.id || detail.OriginalRef != opts.digest ||
		int64(len(raw)) != opts.size || oh.BytesDigest(raw) != opts.digest {
		return errBundleExtractMatch
	}

	current := bundleExtractOutputDirectory(out, bundle)
	if current == nil || !os.SameFile(parent, current) {
		return errBundleExtractPath
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Save through the existing atomic, no-overwrite publisher. Until its
	// final link succeeds, there is no file at the requested output name.
	if err := saveResidentBytes(out, raw); err != nil {
		return errBundleExtractSave
	}
	return nil
}

func bundleExtractLocalPath(path string) string {
	path = filepath.FromSlash(path)
	if !resident.ScopeLocalPath(path) || filepath.Clean(path) != path || strings.ContainsFunc(path, unicode.IsControl) {
		return ""
	}
	relative := path[len(filepath.VolumeName(path)):]
	for _, part := range strings.Split(filepath.ToSlash(relative), "/") {
		if part == "" {
			continue
		}
		if !filepath.IsLocal(part) {
			return ""
		}
		if filepath.Separator == '\\' {
			if strings.ContainsAny(part, `<>"|?*`) || strings.TrimRight(part, " .") != part {
				return ""
			}
			// Windows versions differ on device names with an extension.
			// Check the bare name too, while allowing ordinary dotfiles.
			stem, _, _ := strings.Cut(part, ".")
			stem = strings.TrimRight(stem, " ")
			if stem != "" && !filepath.IsLocal(stem) {
				return ""
			}
		}
	}
	return path
}

// Callers supply an existing directory they control. Check its identity as
// well as the spelling: a short path alias can still name part of the bundle.
func bundleExtractOutputDirectory(out string, bundle os.FileInfo) os.FileInfo {
	parent := filepath.Dir(out)
	if timeline.CheckPortableDirectory(parent) != nil {
		return nil
	}
	if _, err := os.Lstat(out); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var parentInfo os.FileInfo
	for dir := parent; ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || os.SameFile(bundle, info) {
			return nil
		}
		if dir == parent {
			parentInfo = info
		}
		if dir == filepath.Dir(dir) {
			return parentInfo
		}
	}
}
