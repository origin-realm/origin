package entry

import (
	"context"
	"encoding/json"
	"path/filepath"
	"unicode/utf8"
)

// PreviewTaskFork is only for the explicitly selected local task-v1 adapter.
// It is not part of Engine.Do, the shared command table, or a work-volume flow.
func (e Engine) PreviewTaskFork(ctx context.Context, world, history string, at int, change []byte, emit Emit) error {
	return e.previewTaskFork(ctx, world, history, at, change, nil, emit)
}

// PreviewTaskForkWithProposals compares reviewed or unreviewed proposals in an
// explicitly selected whole work volume. lookup comes from the same local
// task host as the engine: it never opens a rule path or an attachment.
func (e Engine) PreviewTaskForkWithProposals(ctx context.Context, world, history string, at int, change []byte, workRoot string, lookup func(string) ([]byte, bool), emit Emit) error {
	if !filepath.IsAbs(workRoot) || lookup == nil {
		return bad("Proposal comparison requires an explicitly selected absolute path to a work ledger and loaded local rules")
	}
	return e.previewTaskFork(ctx, world, history, at, change, &taskProposalSelection{workRoot, lookup}, emit)
}

type taskProposalSelection struct {
	workRoot string
	lookup   func(string) ([]byte, bool)
}

func (e Engine) previewTaskFork(ctx context.Context, world, history string, at int, change []byte, proposals *taskProposalSelection, emit Emit) error {
	if history == "" {
		history = "main"
	}
	if e.Root == "" || e.LocalTaskRuleID == "" || e.LocalTaskRuleID != world || !valid(history) {
		return bad("Fork preview requires an explicitly selected local task-v1 world and a valid source history")
	}
	w, err := e.find(world)
	if err != nil || w.View == nil || w.Finished == nil {
		return bad("Fork preview supports only explicitly selected local task-v1 worlds")
	}
	if at < 0 || at > w.Steps {
		return bad("Fork preview cut point exceeds the world's step count")
	}
	var law string
	var fields map[string]json.RawMessage
	if len(change) > taskForkChangeLimit || !utf8.Valid(change) || object(change) != nil ||
		json.Unmarshal(change, &fields) != nil || len(fields) != 1 || json.Unmarshal(fields["law"], &law) != nil || !valid(law) {
		return bad("Fork preview --change must be a UTF-8 object no larger than 64 KiB containing only one nonempty law ID")
	}
	if err := w.AllowsFork(at, change); err != nil {
		return bad("Fork preview could not apply the selected rule-change request")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := cleanPath(e.Root, world, history); err != nil {
		return bad("Fork preview could not read the source history")
	}
	dir := filepath.Join(e.Root, world, history)
	session := e.session(w)
	var state []byte
	var comparison *LocalTaskProposalComparison
	if proposals == nil {
		state, err = session.PreviewBranch(dir, at, change)
		if err != nil {
			return invalidTaskPreviewCut()
		}
	} else {
		state, comparison, err = previewTaskProposals(ctx, session, w, dir, history, at, change, law, *proposals)
		if err != nil {
			return err
		}
	}
	view, err := answerState(w, state)
	if err != nil {
		return bad("Fork preview could not obtain a public view")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	row := Row{"v": 1, "ok": true, "type": "fork-preview", "committed": false, "step": at,
		"view": view["view"], "actions": view["actions"], "done": view["done"]}
	if comparison != nil {
		row["proposal_comparison"] = comparison
	}
	return emit(row)
}

func invalidTaskPreviewCut() error {
	// Native verification errors may contain paths, and a law's errors can
	// contain private state. Only the public projection is exposed.
	return bad("Fork preview did not run: the source history failed verification, the cut point is unavailable, or the selected rule cannot be applied immediately after the cut point")
}
