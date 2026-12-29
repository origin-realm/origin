package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const borrowActionsVersion = "borrow-actions/v1"

type borrowSelection struct {
	History    string `json:"history"`
	From       int    `json:"from"`
	To         int    `json:"to"`
	Digest     string `json:"digest"`
	BaseDigest string `json:"base_digest"`
}

type borrowedAction struct {
	Step     int    `json:"step"`
	Position int    `json:"position"`
	Intent   string `json:"intent"`
	Origin   string `json:"origin"`
}

// This is the operator's selection sealed at the fork, not a claim that
// every planned action ran. The later native steps show the actual inputs
// and outcomes. Reopening the child does not reopen or need the donor.
type recordedActionBorrow struct {
	Version      string           `json:"version"`
	Source       string           `json:"source_history"`
	SourceHead   int              `json:"source_head"`
	SourceDigest string           `json:"source_digest"`
	EndDigest    string           `json:"source_end_digest"`
	Actions      []borrowedAction `json:"actions"`
}

type recordedBorrowChange struct {
	Selection *recordedActionBorrow `json:"borrowedActions"`
}

type actionBorrow struct {
	inputReplay
	selection recordedActionBorrow
}

func prepareActionBorrow(ctx context.Context, session *timeline.Session, dir string, w pack.World, r Request) (nativeRunInput, error) {
	if err := ctx.Err(); err != nil {
		return nativeRunInput{}, err
	}
	var request borrowSelection
	if object(r.BorrowActions) != nil || strict(r.BorrowActions, &request) != nil ||
		!valid(request.History) || request.From < 1 || request.To < request.From || request.To > w.Steps ||
		!nativeRootPattern.MatchString(request.Digest) || !nativeRootPattern.MatchString(request.BaseDigest) {
		return nativeRunInput{}, bad("borrow_actions must specify a source history in the same store, a closed from/to interval, and the two full-history root digests and base_digest shown by inspect")
	}
	if r.Name == r.History || r.Name == request.History {
		return nativeRunInput{}, bad("Borrowed actions accept only a new history name; do not set the source or direct parent")
	}
	at, count := *r.At, request.To-request.From+1
	if count > w.Steps-at {
		return nativeRunInput{}, bad("Borrowed action interval extends beyond the child's last step")
	}
	donor := filepath.Join(filepath.Dir(dir), request.History)
	if err := cleanPath(filepath.Dir(dir), request.History); err != nil {
		return nativeRunInput{}, err
	}
	donorIdentity, err := localBookIdentity(donor)
	if err != nil {
		return nativeRunInput{}, err
	}
	source, sourceEnd, err := session.VerifyPrefix(donor, request.To)
	if err != nil {
		return nativeRunInput{}, err
	}
	if source.Digest != request.Digest {
		return nativeRunInput{}, bad("Source full-history root has changed; inspect again before selecting actions")
	}
	steps, ok := nativeStepRange(source, request.From-1, request.To)
	if !ok {
		return nativeRunInput{}, bad("Selected source interval must be consecutive advancement steps, with no fork or gaps")
	}
	parentIdentity, err := localBookIdentity(dir)
	if err != nil {
		return nativeRunInput{}, err
	}
	parent, prefix, err := session.VerifyPrefix(dir, at)
	if err != nil {
		return nativeRunInput{}, err
	}
	if parent.Digest != request.BaseDigest {
		return nativeRunInput{}, bad("Direct parent's full-history root has changed; inspect again before selecting the cut point")
	}
	base := parent.States[at]
	plan := &actionBorrow{
		inputReplay: inputReplay{
			at: at, to: at + count, base: base,
			inputs: make([][]byte, count), intents: make([]string, count),
		},
		selection: recordedActionBorrow{
			Version: borrowActionsVersion, Source: request.History, SourceHead: len(source.States) - 1,
			SourceDigest: source.Digest, EndDigest: sourceEnd, Actions: make([]borrowedAction, count),
		},
	}
	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			return nativeRunInput{}, err
		}
		if object(step.Payload) != nil || !ordinaryInput(step.Payload) {
			return nativeRunInput{}, bad(fmt.Sprintf("Source step %d is not an ordinary action; model records and direct resident responses cannot be borrowed", step.Step))
		}
		intent, err := w.StepIntent(step.Step, source.States[step.Step-1], step.Payload)
		if err != nil {
			return nativeRunInput{}, fmt.Errorf("Could not verify the action at source step %d: %w", step.Step, err)
		}
		if intent.Identity == "" || intent.SingleUse {
			return nativeRunInput{}, bad(fmt.Sprintf("Source step %d has no borrowable action or contains one-time input", step.Step))
		}
		plan.inputs[i], err = encodedBorrowInput(w, intent.Identity)
		if err != nil {
			return nativeRunInput{}, err
		}
		plan.intents[i] = intent.Identity
		origin := "world_default"
		if intent.Explicit {
			origin = "step_input"
		} else if intent.FromOverride {
			origin = "earlier_override"
		}
		plan.selection.Actions[i] = borrowedAction{step.Step, step.Position, intent.Identity, origin}
	}
	change, err := json.Marshal(recordedBorrowChange{Selection: &plan.selection})
	if err != nil {
		return nativeRunInput{}, err
	}
	neutral, err := w.Change(at, bytes.Clone(base), bytes.Clone(r.Change))
	if err != nil || !bytes.Equal(base, neutral) {
		return nativeRunInput{}, bad("An empty change at this cut point is not accepted or would change the state; actions cannot be borrowed alone")
	}
	if _, err = plan.input(w, at+1, base); err != nil {
		if errors.Is(err, finished) {
			return nativeRunInput{}, bad("No available actions remain after the selected cut point")
		}
		return nativeRunInput{}, err
	}
	if err := localSameBook(donor, donorIdentity); err != nil {
		return nativeRunInput{}, err
	}
	return nativeRunInput{expectedForkPrefix: prefix, forkChange: change, forkParent: parentIdentity, borrow: plan}, nil
}

func encodedBorrowInput(w pack.World, intent string) ([]byte, error) {
	input, err := w.BorrowInput(intent)
	if err != nil {
		return nil, err
	}
	if !ordinaryInput(input) || w.Allows(input) != nil {
		return nil, bad("The world did not provide ordinary input for the borrowed action")
	}
	return input, nil
}

// decodeActionBorrow is for native fork replay and readback, not admission of
// a public change. A borrowed selection can never supply an arbitrary change.
func decodeActionBorrow(w pack.World, at int, raw []byte) (*recordedActionBorrow, error) {
	if w.BorrowInput == nil {
		return nil, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields["borrowedActions"] == nil {
		return nil, nil
	}
	var record recordedBorrowChange
	if len(raw) > 64<<10 || strict(raw, &record) != nil || record.Selection == nil {
		return nil, bad("Borrowed action's native record has the wrong format")
	}
	selection := record.Selection
	if !validBorrowRecord(w, at, selection) {
		return nil, bad("Borrowed action's native record has the wrong content")
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, bad("Borrowed action's native record is not uniquely encoded")
	}
	return selection, nil
}

func validBorrowRecord(w pack.World, at int, selection *recordedActionBorrow) bool {
	if selection.Version != borrowActionsVersion || !valid(selection.Source) ||
		selection.SourceHead < 1 || selection.SourceHead > w.Steps ||
		!nativeRootPattern.MatchString(selection.SourceDigest) || !nativeRootPattern.MatchString(selection.EndDigest) ||
		len(selection.Actions) == 0 || len(selection.Actions) > w.Steps-at {
		return false
	}
	first, precedingPosition := selection.Actions[0].Step, 1
	if first < 1 || first > selection.SourceHead || len(selection.Actions) > selection.SourceHead-first+1 {
		return false
	}
	for i, action := range selection.Actions {
		if action.Step != first+i || action.Position <= precedingPosition ||
			(action.Origin != "step_input" && action.Origin != "world_default" && action.Origin != "earlier_override") {
			return false
		}
		if _, err := encodedBorrowInput(w, action.Intent); err != nil {
			return false
		}
		precedingPosition = action.Position
	}
	return true
}
