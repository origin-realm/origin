package entry

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// ReadInstalledLineages verifies only explicitly selected committed histories
// of one compiled world and their ordered, same-library parent chains. All
// captures use one read-only session. Only the selected history's full cut
// is returned; any parent is projected to the inherited physical cut.
// A later chain can fail after a successful visit; callers needing an
// all-or-nothing result must stage visits privately until this returns nil.
func (e Engine) ReadInstalledLineages(ctx context.Context, world string, sources [][]string, visit func([]string, []*timeline.Committed) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, installed := e.worldFactories(); !installed || len(e.WorldDirs) != 0 ||
		e.LocalWinterRuleID != "" || e.LocalTaskRuleID != "" || e.Residences.Identity() != "" ||
		!valid(world) || len(sources) == 0 || visit == nil {
		return bad("To open a history in read-only mode, select the built-in local world, the full ordered parent lineage, and the original history store")
	}
	chains := make([][]string, 0, len(sources))
	for _, source := range sources {
		if len(source) == 0 {
			return bad("No original history was explicitly selected")
		}
		for _, name := range source {
			if !valid(name) {
				return bad("The selected history and its parents must have plain history names in the same store")
			}
		}
		chains = append(chains, slices.Clone(source))
	}

	root := filepath.FromSlash(e.Root)
	if err := timeline.CheckPortableDirectory(root); err != nil {
		return err
	}
	books := filepath.Join(root, world)
	if err := timeline.CheckPortableDirectory(books); err != nil {
		return err
	}
	w, law, err := e.selectWorld(world)
	if err != nil {
		return err
	}
	if w.BindSources != nil || w.Initial == nil || w.Change == nil || w.Advance == nil {
		return bad("This world does not use a native rule that is independent of external material")
	}
	session := scopedSession(w, nil, law.ReplayFactory())
	for _, names := range chains {
		if err := ctx.Err(); err != nil {
			return err
		}
		captured, err := session.CaptureLineage(filepath.Join(books, names[0]), names[1:]...)
		if err != nil {
			return problem{"history", fmt.Sprintf("Selected original history %s failed read-only verification: %v", names[0], err),
				"Check the authorized parent chain in the same store, the regular files, and the committed cut. No other history was repaired or opened."}
		}
		if err := visit(names, captured); err != nil {
			return err
		}
	}
	return ctx.Err()
}
