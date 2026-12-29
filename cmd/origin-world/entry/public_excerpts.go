package entry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/internal/bundleview"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const maxPublicExcerptOutlets = 8
const maxPublicExcerptLocator = 512
const maxPublicExcerptPreview = 120 // Bytes in the quoted, terminal-safe display.

// PublicExcerptNotice is a text-only local CLI supplement. It never chooses a
// world, follows a path from a manifest, or changes the ordinary world view.
func PublicExcerptNotice(ctx context.Context, directory string) string {
	const unavailable = "Public excerpts: the directory was unavailable or changed while being read. No works were listed."
	directory = filepath.FromSlash(directory)
	if ctx.Err() != nil || !filepath.IsAbs(directory) || filepath.Dir(directory) == directory ||
		!publicExcerptLocator(filepath.ToSlash(directory)) ||
		strings.HasPrefix(strings.ToLower(filepath.Base(directory)), ".origin-bundle-") {
		return unavailable
	}
	outlets, original, err := publicExcerptEntries(directory, maxPublicExcerptOutlets+1)
	if err != nil {
		return unavailable
	}
	if len(outlets) > maxPublicExcerptOutlets {
		return "Public excerpts: the directory exceeds this scan's entry limit. No bundles were read."
	}
	slices.SortFunc(outlets, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	var found []string
	var skipped int
	for _, outlet := range outlets {
		if ctx.Err() != nil {
			return unavailable
		}
		name := outlet.Name()
		if strings.HasPrefix(strings.ToLower(name), ".origin-bundle-") {
			continue // A private staging sibling is not an outlet.
		}
		if !outlet.IsDir() || !filepath.IsLocal(name) || strings.ContainsAny(name, `:/\`) ||
			!publicExcerptDirectorySame(directory, original) {
			skipped++
			continue
		}
		note, ok := publicExcerptOutlet(ctx, filepath.Join(directory, name))
		if !ok {
			skipped++
			continue
		}
		found = append(found, note)
	}
	if !publicExcerptDirectorySame(directory, original) {
		return unavailable
	}
	notice := "Public excerpts: no works to list yet."
	if len(found) != 0 {
		notice = "Public excerpts (source not verified): " + strings.Join(found, " ｜ ")
	}
	if skipped != 0 {
		notice += fmt.Sprintf(" Skipped %d entries that failed a directory layout, manifest, or read check.", skipped)
	}
	return notice
}

func publicExcerptOutlet(ctx context.Context, outlet string) (string, bool) {
	children, original, err := publicExcerptEntries(outlet, 2)
	if err != nil || len(children) != 1 || !children[0].IsDir() {
		return "", false
	}
	name := children[0].Name()
	suffix, ok := strings.CutPrefix(name, "origin-bundle-")
	number, parseErr := strconv.ParseUint(suffix, 10, 32)
	if !ok || parseErr != nil || strconv.FormatUint(number, 10) != suffix {
		return "", false
	}
	bundle := filepath.Join(outlet, name)
	locator := filepath.ToSlash(bundle)
	if !publicExcerptLocator(locator) ||
		!exactBundleDirectory(bundle, map[string]bool{bundleview.WorldManifest: false}) {
		return "", false
	}
	file, err := timeline.OpenPortableFile(bundle, bundleview.WorldManifest)
	if err != nil {
		return "", false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() > maxExcerptBundle || !isExcerptBundle(file) {
		return "", false
	}
	excerpt, err := loadExcerptBundle(ctx, bundle, file)
	if err != nil || !publicExcerptDirectorySame(outlet, original) ||
		!exactBundleDirectory(outlet, map[string]bool{name: true}) {
		return "", false
	}
	last := len(excerpt.Texts) - 1
	display, shortened := publicExcerptQuote(excerpt.Texts[last])
	mark := ""
	if excerpt.Version == quoteBundleVersion {
		mark = " (quotation without context)"
	} else if last > 0 {
		mark = " (final step shown; earlier text exists)"
	}
	if shortened {
		mark += " (partial excerpt)"
	}
	return fmt.Sprintf("Unverified step %d: %s%s; bundle directory 〈%s〉", excerpt.First+last, display, mark, locator), true
}

// Enumerate only the requested layer, on the same ordinary directory that
// passed the portable checks. Never resolve a child name supplied as text.
func publicExcerptEntries(dir string, limit int) ([]os.DirEntry, os.FileInfo, error) {
	if err := timeline.CheckPortableDirectory(dir); err != nil {
		return nil, nil, err
	}
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() {
		return nil, nil, bundleUnreadable()
	}
	file, err := os.Open(dir)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(before, actual) || !publicExcerptDirectorySame(dir, actual) {
		return nil, nil, bundleUnreadable()
	}
	names, err := file.ReadDir(limit)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	if !publicExcerptDirectorySame(dir, actual) {
		return nil, nil, bundleUnreadable()
	}
	return names, actual, nil
}

func publicExcerptDirectorySame(dir string, original os.FileInfo) bool {
	if timeline.CheckPortableDirectory(dir) != nil {
		return false
	}
	info, err := os.Lstat(dir)
	return err == nil && os.SameFile(info, original)
}

func publicExcerptLocator(path string) bool {
	return len(path) <= maxPublicExcerptLocator && utf8.ValidString(path) && !strings.ContainsFunc(path, func(r rune) bool {
		// Keep a copyable path, without terminal controls or our delimiters.
		return !strconv.IsPrint(r) || r == '〈' || r == '〉'
	})
}

// Keep the display's structure distinguishable even if an excerpt imitates
// the label or separator. These escapes survive strconv.Unquote as text.
var publicExcerptStructure = strings.NewReplacer("〈", `\u3008`, "〉", `\u3009`, "｜", `\uff5c`)

func publicExcerptQuote(text string) (string, bool) {
	end := min(len(text), maxPublicExcerptPreview)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	quoted := publicExcerptStructure.Replace(strconv.Quote(text[:end]))
	for len(quoted) > maxPublicExcerptPreview {
		_, width := utf8.DecodeLastRuneInString(text[:end])
		end -= width
		quoted = publicExcerptStructure.Replace(strconv.Quote(text[:end]))
	}
	return quoted, end != len(text)
}
