package main

import (
	"context"
	"io"
	"path/filepath"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const comparisonOriginalUsage = "Read an original in reverse: compare --root <absolute history-store path> --original <absolute UTF-8 original path> [--json]. Local read-only; do not supply a world, direct parent, direct child, or step number. If the direct parent has earlier ancestors, explicitly specify each with one --allow-parent <history-name>, from nearest to farthest."

func compareOriginal(ctx context.Context, root, path string, ancestors []string, seen selectedFlags, emit entry.Emit) error {
	path = filepath.FromSlash(path)
	if !seen["root"] || !seen["original"] || !seen.only("root", "original", "allow-parent", "json") ||
		!filepath.IsAbs(root) || !filepath.IsAbs(path) || filepath.Clean(path) != path ||
		filepath.Dir(path) == path {
		return entry.Invalid(comparisonOriginalUsage)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := timeline.OpenPortableFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return entry.Invalid("The original must be an ordinary local file at the explicitly selected absolute path; links and directories are not accepted.")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, entry.ComparisonOriginalLimit+1))
	if err != nil || timeline.RecheckPortableFile(file) != nil {
		return entry.Invalid("Could not safely read the entire original; verify that the selected file is complete.")
	}
	return installedWorldEngine(root, entry.Residences{}).CompareOriginal(ctx, raw, ancestors, emit)
}
