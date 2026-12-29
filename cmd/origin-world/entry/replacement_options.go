package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// ReplacementOptions is for retrospective research only. It excludes the
// recorded source action, so it must not serve a blind or resident decision.
func (e Engine) ReplacementOptions(ctx context.Context, world, history string, at int, through *int, emit Emit) error {
	return e.replacementOptions(ctx, world, history, at, through, nil, emit)
}

const recentSourceHeader = "X-Origin-Recent-Source"

var recentReplacementChanged = bad("The original history is no longer at the same head. Re-read it; do not resubmit the old selection.")

func (e Engine) supportsRecentCatchment() bool {
	return e.Worlds == nil && len(e.installedWorlds) != 0 && len(e.WorldDirs) == 0 &&
		e.LocalWinterRuleID == "" && e.LocalTaskRuleID == "" && e.sharedWork == nil
}

func (e Engine) replacementOptions(ctx context.Context, world, history string, at int, through *int, recentDigest *string, emit Emit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.Root == "" || !valid(history) {
		return bad("available-actions requires the local history store and an explicitly selected parent ledger via --history")
	}
	program, err := e.selectProgram(world)
	if err != nil {
		return err
	}
	w := program.world
	if w.StepIntent == nil || w.ReplacementOptions == nil || w.ID == e.LocalTaskRuleID {
		return bad("This world has no public research-replacement menu")
	}
	if at < 0 || at >= w.Steps {
		return bad("--at is the number of completed steps before the target action and must be less than the total number of world steps")
	}
	to := at + 1
	if through != nil {
		to = *through
	}
	if to <= at || to > w.Steps {
		return bad("--to must be later than --at and no greater than the total number of world steps")
	}
	if err := cleanPath(e.Root, w.ID, history); err != nil {
		return bad("The selected parent ledger is not in the readable local library")
	}
	dir := filepath.Join(e.Root, w.ID, history)
	if kind, err := timeline.Kind(dir); err != nil || kind != w.Rule().Kind {
		return bad("available-actions reads only existing, accessible native parent ledgers")
	}
	w = program.forCommand().world
	session := scopedSession(w, nil, program.law.ReplayFactory())
	native, err := prepareReplacementSource(ctx, session, dir, w, Request{
		History: history, At: &at, To: &to, SourceDigest: recentDigest, Change: json.RawMessage("{}"),
	}, recentDigest != nil)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if known, ok := err.(problem); ok {
			return known // Only direct checks, not errors with journal or replay details.
		}
		return bad("Could not verify the selected parent-ledger range; no actions were listed")
	}
	plan := native.replacement
	offers, err := w.ReplacementOptions(at+1, bytes.Clone(plan.base))
	if err != nil {
		return bad("No research-replacement actions are available at this cut point")
	}
	options := make([]pack.ReplacementOption, 0, len(offers))
	seen := make(map[string]bool, len(offers))
	for _, offer := range offers {
		if err := ctx.Err(); err != nil {
			return err
		}
		if offer.ID == plan.oldIntent {
			continue
		}
		if seen[offer.ID] || checkReplacementObject(offer.Input) != nil {
			return bad("The action menu returned by the world does not match the native replacement-input format")
		}
		identity, err := plan.resolveReplacement(w, offer.Input)
		if err != nil || identity != offer.ID {
			return bad("The action menu returned by the world failed native replacement-input validation")
		}
		seen[offer.ID] = true
		options = append(options, offer)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	row := Row{"v": 1, "ok": true, "type": "replacement_options", "world": w.ID, "history": history,
		"at": at, "step": at + 1, "to": to, "source_digest": plan.sourceDigest, "options": options}
	if recentDigest != nil {
		row["source_match"], row["original_choice"] = plan.sourceMatch, plan.oldIntent
	}
	return emit(row)
}
