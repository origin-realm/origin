package entry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/internal/bundleview"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const worldBundleVersion = "origin-world-bundle/v1"
const maxWorldBundleManifest = 8192

var worldBundleReceiptPattern = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

type worldBundleManifest struct {
	Version   string        `json:"version"`
	World     string        `json:"world"`
	Histories []bundleStamp `json:"histories"`
}

type bundleStamp struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	Scope  string `json:"scope"`
	Head   int    `json:"head"`
	Digest string `json:"digest"`
}

func bundleManifest(world string, receipt CarriedWorld) worldBundleManifest {
	result := worldBundleManifest{Version: worldBundleVersion, World: world, Histories: make([]bundleStamp, len(receipt.Histories))}
	for i, h := range receipt.Histories {
		result.Histories[i] = bundleStamp{Name: h.History, Role: h.Role, Scope: h.Scope, Head: h.Head, Digest: h.Digest}
	}
	return result
}

func encodeWorldBundleManifest(manifest worldBundleManifest) ([]byte, error) {
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func writeWorldBundleManifest(stage, world string, receipt CarriedWorld) error {
	data, err := encodeWorldBundleManifest(bundleManifest(world, receipt))
	if err != nil {
		return err
	}
	return writeCarryFile(filepath.Join(stage, bundleview.WorldManifest), data)
}

// WorldBundle is a detached view of either a native carry or a text excerpt.
// Only a native carry verifies history; an excerpt verifies its copy format.
type WorldBundle struct {
	excerpt *excerptBundle
	world   pack.World
	leaf    worldBundleBook
	parent  *worldBundleBook
	cut     int
	receipt *verifiedWorldBundleReceipt
}

type verifiedWorldBundleReceipt struct {
	manifest worldBundleManifest
	digest   string
}

type worldBundleBook struct {
	stamp     bundleStamp
	committed *timeline.Committed
	states    [][]byte
}

func bundleUnreadable() error {
	return bad("Could not verify this world bundle. Select the full bundle directory containing the world manifest. No workspace or external material was opened.")
}

// OpenWorldBundle reads the fixed manifest and only the files allowed by
// its format. A manifest describes the copy, not author authorization.
func OpenWorldBundle(ctx context.Context, e Engine, root string) (*WorldBundle, error) {
	return openWorldBundle(ctx, e, root, false)
}

// OpenWorldBundleReceipt verifies a native bundle without serving it.
// A sender checks an independently chosen selection before issuing a digest;
// a recipient checks the digest received separately from the bundle.
func OpenWorldBundleReceipt(ctx context.Context, e Engine, root, receiptFor, expectReceipt string) (Row, error) {
	switch {
	case (receiptFor == "") == (expectReceipt == ""):
		return nil, bad("Provide exactly one non-empty bundle receipt option.")
	case expectReceipt != "" && !worldBundleReceiptPattern.MatchString(expectReceipt):
		return nil, bad("Expected receipt must be sha256: followed by 64 lowercase hexadecimal digits.")
	case strings.IndexFunc(receiptFor, func(r rune) bool { return r > 127 }) >= 0:
		return nil, bad("The intended bundle selection must use exact ASCII names, heads, and scopes.")
	}

	book, err := openWorldBundle(ctx, e, root, true)
	if err != nil {
		return nil, err
	}
	proof := book.receipt
	kind := "world-bundle-receipt-issued"
	if receiptFor != "" {
		if !proof.manifest.matchesReceiptSelection(receiptFor) {
			return nil, bad("Verified bundle does not match the intended world and ordered history names, heads, and scopes. Use explicit scopes if carrying a full parent head. No receipt was issued.")
		}
	} else {
		if expectReceipt != proof.digest {
			return nil, bad("Verified bundle does not match the expected receipt.")
		}
		kind = "world-bundle-receipt-matched"
	}
	return Row{
		"v": 1, "ok": true, "type": kind, "world": proof.manifest.World,
		"histories": proof.manifest.Histories, "receipt_digest": proof.digest,
	}, nil
}

func (m worldBundleManifest) matchesReceiptSelection(intent string) bool {
	var full, short strings.Builder
	full.WriteString(m.World)
	short.WriteString(m.World)
	shortAllowed := true
	for i, history := range m.Histories {
		part := fmt.Sprintf("/%s:%d", history.Name, history.Head)
		full.WriteString(part)
		full.WriteByte(':')
		full.WriteString(history.Scope)
		short.WriteString(part)
		if i > 0 && history.Scope != "dependency-prefix" {
			shortAllowed = false
		}
	}
	return intent == full.String() || shortAllowed && intent == short.String()
}

func openWorldBundle(ctx context.Context, e Engine, root string, receiptOnly bool) (*WorldBundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, installed := e.worldFactories(); !installed || len(e.WorldDirs) != 0 ||
		e.LocalWinterRuleID != "" || e.LocalTaskRuleID != "" || e.Residences.Identity() != "" {
		return nil, bundleUnreadable()
	}
	root = filepath.FromSlash(root)
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, bundleUnreadable()
	}
	file, err := timeline.OpenPortableFile(root, bundleview.WorldManifest)
	if err != nil {
		return nil, bundleUnreadable()
	}
	defer file.Close()
	if isExcerptBundle(file) {
		if receiptOnly {
			return nil, bad("Bundle receipts require a native history bundle; text excerpts are not supported.")
		}
		excerpt, err := loadExcerptBundle(ctx, root, file)
		if err != nil {
			return nil, err
		}
		return &WorldBundle{excerpt: excerpt}, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, maxWorldBundleManifest+1))
	var manifest worldBundleManifest
	if err != nil || len(data) > maxWorldBundleManifest || strict(data, &manifest) != nil {
		return nil, bundleUnreadable()
	}
	canonical, err := encodeWorldBundleManifest(manifest)
	if err != nil || !bytes.Equal(data, canonical) || manifest.Version != worldBundleVersion || !valid(manifest.World) {
		return nil, bundleUnreadable()
	}
	program, err := e.selectProgram(manifest.World)
	w := program.world
	if err != nil || w.BindSources != nil || w.Initial == nil || w.Change == nil || w.Advance == nil {
		return nil, bundleUnreadable()
	}
	selection, ok := manifest.selection(w.Steps)
	if !ok || !worldBundleLayout(root, w.ID, selection.names) {
		return nil, bundleUnreadable()
	}
	books := filepath.Join(root, "histories", w.ID)
	verified, err := selection.capture(program.newReader(), books)
	if err != nil {
		return nil, bundleUnreadable()
	}
	expected := bundleManifest(w.ID, describeCarriedWorld(w.ID, selection, verified))
	for i, history := range verified {
		if expected.Histories[i] != manifest.Histories[i] || !history.MatchesPhysicalSource(history) {
			return nil, bundleUnreadable()
		}
	}
	if err := checkWorldCarryInputs(ctx, program, selection, verified); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, bundleUnreadable()
	}
	current, err := io.ReadAll(io.NewSectionReader(file, 0, maxWorldBundleManifest+1))
	if err != nil || !bytes.Equal(current, data) || timeline.RecheckPortableFile(file) != nil ||
		!worldBundleLayout(root, w.ID, selection.names) {
		return nil, bundleUnreadable()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	leaf := verified[0].History()
	bundle := &WorldBundle{world: w, leaf: worldBundleBook{manifest.Histories[0], verified[0], leaf.States}, cut: leaf.ForkAt}
	if selection.parentHead != "" {
		bundle.parent = &worldBundleBook{manifest.Histories[1], verified[1], verified[1].History().States}
	}
	if receiptOnly {
		bundle.receipt = &verifiedWorldBundleReceipt{manifest, fmt.Sprintf("sha256:%x", sha256.Sum256(canonical))}
	}
	return bundle, nil
}

func (m worldBundleManifest) selection(stepLimit int) (carrySelection, bool) {
	if len(m.Histories) == 0 || len(m.Histories) > 16 {
		return carrySelection{}, false
	}
	sel := carrySelection{lineage: true}
	seen := map[string]bool{}
	for i, h := range m.Histories {
		if !valid(h.Name) || seen[h.Name] || h.Head < 0 || h.Head > stepLimit || !nativeRootPattern.MatchString(h.Digest) {
			return carrySelection{}, false
		}
		seen[h.Name] = true
		role, scope := "ancestor", "dependency-prefix"
		switch i {
		case 0:
			role, scope = "leaf", "full-head"
		case 1:
			role = "direct-parent"
			if h.Scope == "full-head" {
				sel.parentHead, scope = h.Name, h.Scope
			}
		}
		if h.Role != role || h.Scope != scope {
			return carrySelection{}, false
		}
		sel.names = append(sel.names, h.Name)
	}
	return sel, true
}

func worldBundleLayout(root, world string, names []string) bool {
	library := filepath.Join(root, "histories")
	books := filepath.Join(library, world)
	if !exactBundleDirectory(root, map[string]bool{bundleview.WorldManifest: false, "READ-ME.txt": false, "histories": true}) ||
		!exactBundleDirectory(library, map[string]bool{world: true}) {
		return false
	}
	wanted := make(map[string]bool, len(names))
	for _, name := range names {
		wanted[name] = true
	}
	if !exactBundleDirectory(books, wanted) {
		return false
	}
	for _, name := range names {
		dir := filepath.Join(books, name)
		if !exactBundleDirectory(dir, map[string]bool{"history.jsonl": false, "cut.json": false, "owner.lock": false}) {
			return false
		}
		lock, err := os.Lstat(filepath.Join(dir, "owner.lock"))
		if err != nil || !lock.Mode().IsRegular() || lock.Size() != 0 {
			return false
		}
	}
	return true
}

// Compare names only, with a bounded read. No unexpected entry is opened;
// the portable capture later enforces the named histories' file identities.
func exactBundleDirectory(dir string, expected map[string]bool) bool {
	if timeline.CheckPortableDirectory(dir) != nil {
		return false
	}
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(before, actual) || timeline.CheckPortableDirectory(dir) != nil {
		return false
	}
	names, err := f.ReadDir(len(expected) + 1)
	if err != nil && !errors.Is(err, io.EOF) || len(names) != len(expected) {
		return false
	}
	for _, named := range names {
		directory, ok := expected[named.Name()]
		if !ok || directory != named.IsDir() || !directory && !named.Type().IsRegular() {
			return false
		}
	}
	after, err := os.Lstat(dir)
	return err == nil && os.SameFile(actual, after) && timeline.CheckPortableDirectory(dir) == nil
}
