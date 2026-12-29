package entry

import (
	"context"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/pack"
)

type localTaskForkShow func(string, pack.World, Request, Emit) error

// ShowResidentTaskFork adds correspondence to the selected world view, and
// at the default head also checks the direct fork if it records a source.
func (e Engine) ShowResidentTaskFork(ctx context.Context, r Request, workRoot string, lookup func(string) ([]byte, bool), send Emit) error {
	if !valid(r.History) || e.LocalTaskRuleID == "" || r.World != e.LocalTaskRuleID || !filepath.IsAbs(workRoot) ||
		r.From != nil || r.To != nil || r.Where != "" || r.Level != "" || r.Keys != "" {
		return bad("Viewing the source or original message requires explicitly selecting a task-v1 history and an absolute path to a work ledger; ranges and filters are not accepted")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	show := func(dir string, w pack.World, r Request, emit Emit) error {
		return e.showTaskCorrespondence(ctx, dir, w, r, workRoot, lookup, emit)
	}
	return e.do(ctx, "show", r, nil, show, send)
}
