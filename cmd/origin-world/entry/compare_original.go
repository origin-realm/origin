package entry

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// ComparisonOriginalLimit matches the shell's maximum comparison original.
const ComparisonOriginalLimit = 2 * 1024 * 1024

var comparisonOriginalLocator = regexp.MustCompile("^" + regexp.QuoteMeta(comparisonProposalVersion) +
	` ([0-9a-f]{16}) ([0-9a-f]{16}) ([0-9a-f]{16}) (0|[1-9][0-9]*) (0|[1-9][0-9]*)$`)

type originalLocator struct {
	world, parent, child string
	from, to             int
}

func parseComparisonOriginal(raw []byte) (originalLocator, error) {
	last := bytes.LastIndexByte(raw, '\n')
	if len(raw) > ComparisonOriginalLimit || last < 1 || !utf8.Valid(raw) ||
		bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}) || bytes.ContainsAny(raw, "\r\x00") {
		return originalLocator{}, comparisonUnavailable("Only the byte-exact complete v2 UTF-8 comparison original is accepted (up to 2 MiB, without a BOM or newline).")
	}
	parts := comparisonOriginalLocator.FindSubmatch(raw[last+1:])
	if parts == nil {
		return originalLocator{}, comparisonUnavailable("The comparison original is missing the strict v2 locator trailer; a short ID alone cannot verify it.")
	}
	from, fromErr := strconv.Atoi(string(parts[4]))
	to, toErr := strconv.Atoi(string(parts[5]))
	if fromErr != nil || toErr != nil || from >= to || uint64(to) > 1<<53-1 || bytes.Equal(parts[2], parts[3]) {
		return originalLocator{}, comparisonUnavailable("The comparison original has invalid short IDs for the two histories or an invalid step interval.")
	}
	return originalLocator{string(parts[1]), string(parts[2]), string(parts[3]), from, to}, nil
}

// CompareOriginal is the offline CLI inverse of compare --at. No result is
// published until its complete regenerated proposal matches the original.
func (e Engine) CompareOriginal(ctx context.Context, raw []byte, ancestors []string, emit Emit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	locator, err := parseComparisonOriginal(raw)
	if err != nil {
		return err
	}
	program, err := e.originalComparisonWorld(locator.world)
	if err != nil {
		return err
	}
	w := program.world
	if locator.to > w.Steps {
		return comparisonUnavailable("The target step in the comparison original exceeds the locally registered world's steps.")
	}
	for _, name := range ancestors {
		if !valid(name) {
			return bad("--allow-parent accepts only ordinary history names in the same store; specify each ancestor from the direct parent's parent, nearest first.")
		}
	}
	root := filepath.FromSlash(e.Root)
	if err := timeline.CheckPortableDirectory(root); err != nil {
		return comparisonUnavailable("The history store must be an explicitly selected ordinary local absolute directory; links are not accepted.")
	}
	books := filepath.Join(root, w.ID)
	parent, child, err := originalComparisonHistories(books, w.ID, locator)
	if err != nil {
		return err
	}
	session := program.newReader()
	chain := append([]string{parent}, ancestors...)
	captures, err := session.CaptureLineageWithParentHead(filepath.Join(books, child), parent, chain...)
	if err != nil {
		return comparisonUnavailable("Direct parent and direct child not verified against the original: " + err.Error() +
			". If the direct parent has earlier ancestors, explicitly specify each with --allow-parent in the same store, from nearest to farthest.")
	}

	selected := map[string]*timeline.Committed{child: captures[0], parent: captures[1]}
	read := func(name string, at int) (timeline.History, string, error) {
		capture := selected[name]
		if capture == nil {
			return timeline.History{}, "", comparisonUnavailable("This history is not the selected direct parent or direct child.")
		}
		digest, err := capture.PrefixDigest(at)
		return capture.History(), digest, err
	}
	r := Request{World: w.ID, History: parent, Other: child, At: &locator.to}
	return compareNativeProposal(w, r, true, read, func(row Row, _ []string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		proposal, _ := row["proposal"].(string)
		if !bytes.Equal([]byte(proposal), raw) {
			return comparisonUnavailable("Regenerated bundle bytes do not match the original; this comparison cannot be verified.")
		}
		row["v"], row["ok"], row["world"], row["history"] = 1, true, w.ID, parent
		row["original_verified"], row["fork_at"] = true, locator.from
		return emit(row)
	})
}

func (e Engine) originalComparisonWorld(code string) (worldProgram, error) {
	if e.Worlds != nil || len(e.WorldDirs) != 0 || e.LocalTaskRuleID != "" ||
		e.LocalWinterRuleID != "" || e.Residences.Identity() != "" {
		return worldProgram{}, comparisonUnavailable("Only the local built-in public registry is accepted; local or override sources are not.")
	}
	var found worldProgram
	for _, registered := range e.installedWorlds {
		program := registered.program()
		id := program.world.ID
		if !valid(id) || comparisonShort("world\n"+id) != code {
			continue
		}
		if found.world.ID != "" {
			return worldProgram{}, comparisonUnavailable("World short ID is not unique in the local public registry.")
		}
		found = program
	}
	if found.world.ID == "" || found.world.BindSources != nil {
		return worldProgram{}, comparisonUnavailable("No available built-in public registration matches the original's world short ID.")
	}
	return found, nil
}

func originalComparisonHistories(dir, world string, locator originalLocator) (string, string, error) {
	names, err := originalComparisonHistoryNames(dir)
	if err != nil {
		return "", "", err
	}
	found := make(map[string]string, 2)
	for _, name := range names {
		if !valid(name) {
			continue
		}
		code := comparisonShort("history\n" + world + "\n" + name)
		if code != locator.parent && code != locator.child {
			continue
		}
		if found[code] != "" {
			return "", "", comparisonUnavailable("Direct-parent or direct-child short ID is not unique in the selected world directory.")
		}
		found[code] = name
	}
	parent, child := found[locator.parent], found[locator.child]
	if parent == "" || child == "" {
		missing := "direct parent"
		if child == "" {
			missing = "direct child"
			if parent == "" {
				missing = "direct parent and direct child"
			}
		}
		return "", "", comparisonUnavailable("The selected world directory is missing the original's " + missing + " history; comparison cannot be verified.")
	}
	for _, name := range []string{parent, child} {
		if err := timeline.CheckPortableDirectory(filepath.Join(dir, name)); err != nil {
			return "", "", comparisonUnavailable("The resolved history name is not an available ordinary directory inside the selected world; links are not followed.")
		}
	}
	return parent, child, nil
}

// Only list immediate names. Do not probe ledger files to resolve a locator.
func originalComparisonHistoryNames(dir string) ([]string, error) {
	unavailable := comparisonUnavailable("No ordinary built-in world directories are available for safe listing in the selected store.")
	if timeline.CheckPortableDirectory(dir) != nil {
		return nil, unavailable
	}
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() {
		return nil, unavailable
	}
	file, err := os.Open(dir)
	if err != nil {
		return nil, unavailable
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(before, actual) || timeline.CheckPortableDirectory(dir) != nil {
		return nil, unavailable
	}
	names, err := file.Readdirnames(-1)
	if err != nil || timeline.CheckPortableDirectory(dir) != nil {
		return nil, unavailable
	}
	after, err := os.Lstat(dir)
	if err != nil || !os.SameFile(actual, after) {
		return nil, unavailable
	}
	return names, nil
}
