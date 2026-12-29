package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/cmd/origin-world/internal/bundleview"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const excerptBundleVersion = "origin-work-excerpt/v1"
const quoteBundleVersion = "origin-work-quote/v1"

// The native task has at most 32,768 steps and at most 2 KiB of result
// per application. The wire size bound also limits a hand-made bundle.
const maxExcerptStep = 32768
const maxExcerptText = 2048
const maxExcerptBundle = 4 << 20

// There is no rule, identity, source field name, or reproduction evidence
// here. The step numbers are the author's labels, not a reader verification.
type excerptBundle struct {
	Version string   `json:"version"`
	First   int      `json:"first"`
	Texts   []string `json:"texts"`
}

func encodeExcerptBundle(excerpt excerptBundle) ([]byte, error) {
	data, err := json.Marshal(excerpt)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func isExcerptBundle(file *os.File) bool {
	const excerptPrefix = `{"version":"` + excerptBundleVersion + `",`
	const quotePrefix = `{"version":"` + quoteBundleVersion + `",`
	var data [max(len(excerptPrefix), len(quotePrefix))]byte
	n, err := file.ReadAt(data[:], 0)
	return (err == nil || err == io.EOF) &&
		(bytes.HasPrefix(data[:n], []byte(excerptPrefix)) || bytes.HasPrefix(data[:n], []byte(quotePrefix)))
}

func loadExcerptBundle(ctx context.Context, root string, file *os.File) (*excerptBundle, error) {
	layout := map[string]bool{bundleview.WorldManifest: false}
	if !exactBundleDirectory(root, layout) {
		return nil, bad("An excerpt bundle must be an intact directory containing only its manifest. No other files were read.")
	}
	read := func() ([]byte, error) {
		return io.ReadAll(io.NewSectionReader(file, 0, maxExcerptBundle+1))
	}
	var excerpt excerptBundle
	data, err := read()
	if err != nil || len(data) > maxExcerptBundle || !utf8.Valid(data) || strict(data, &excerpt) != nil ||
		excerpt.First < 0 || excerpt.First > maxExcerptStep ||
		len(excerpt.Texts) == 0 || len(excerpt.Texts)-1 > maxExcerptStep-excerpt.First {
		return nil, bundleUnreadable()
	}
	switch excerpt.Version {
	case excerptBundleVersion:
	case quoteBundleVersion:
		if len(excerpt.Texts) != 1 || excerpt.Texts[0] == "" {
			return nil, bundleUnreadable()
		}
	default:
		return nil, bundleUnreadable()
	}
	for _, text := range excerpt.Texts {
		if len(text) > maxExcerptText {
			return nil, bundleUnreadable()
		}
	}
	// Require the exact writer shape. This rejects duplicate keys, null
	// strings, and unknown fields rather than accepting their decoded values.
	canonical, err := encodeExcerptBundle(excerpt)
	if err != nil || !bytes.Equal(data, canonical) {
		return nil, bundleUnreadable()
	}
	current, err := read()
	if err != nil || !bytes.Equal(current, data) || timeline.RecheckPortableFile(file) != nil ||
		!exactBundleDirectory(root, layout) {
		return nil, bundleUnreadable()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &excerpt, nil
}

func writeExcerptBundle(ctx context.Context, stage string, excerpt excerptBundle) error {
	data, err := encodeExcerptBundle(excerpt)
	if err != nil {
		return err
	}
	if len(data) > maxExcerptBundle {
		return bad("The selected versions total more than 4 MiB. Select a shorter contiguous range of steps.")
	}
	if err := writeCarryFile(filepath.Join(stage, bundleview.WorldManifest), data); err != nil {
		return err
	}
	file, err := timeline.OpenPortableFile(stage, bundleview.WorldManifest)
	if err != nil {
		return err
	}
	defer file.Close()
	staged, err := loadExcerptBundle(ctx, stage, file)
	if err != nil {
		return err
	}
	current, err := encodeExcerptBundle(*staged)
	if err != nil || !bytes.Equal(current, data) {
		return bad("The staged excerpt did not match the selected original text. No bundle was produced.")
	}
	return nil
}
