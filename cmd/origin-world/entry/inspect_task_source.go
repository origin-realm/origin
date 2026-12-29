package entry

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskSourceInspection reports evidence recorded for one native step.
// SourceHistory is omitted if the recorded offer does not bind the verified
// step's history name. Review fields require an explicit work-volume check.
type LocalTaskSourceInspection struct {
	World             string                  `json:"world"`
	History           string                  `json:"history"`
	Step              int                     `json:"step"`
	Position          int                     `json:"position"`
	Recorded          bool                    `json:"recorded"`
	Source            *RecordedResidentSource `json:"source,omitempty"`
	SourceHistory     string                  `json:"sourceHistory,omitempty"`
	Action            string                  `json:"action,omitempty"`
	BeforeDigest      string                  `json:"beforeDigest,omitempty"`
	Law               string                  `json:"law,omitempty"`
	Matched           bool                    `json:"matched,omitempty"`
	CurrentReview     *bool                   `json:"currentReview,omitempty"`
	ReportedSubmitter *oh.Actor               `json:"reportedSubmitter,omitempty"`
}

// InspectLocalTaskSource never schedules a step or reads a work volume from
// a pathname in history. The caller must explicitly select a work volume.
func (e Engine) InspectLocalTaskSource(ctx context.Context, world, history string, at int, workRoot string) (LocalTaskSourceInspection, error) {
	var result LocalTaskSourceInspection
	if e.Root == "" || !valid(history) || e.LocalTaskRuleID == "" || world != e.LocalTaskRuleID || at < 1 {
		return result, bad("inspect-source needs an explicit task world, history and committed action step")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	root, err := filepath.Abs(e.Root)
	if err != nil {
		return result, err
	}
	w, err := e.find(world)
	if err != nil {
		return result, err
	}
	if err := cleanPath(root, world, history); err != nil {
		return result, err
	}
	dir := filepath.Join(root, world, history)
	original, err := localBookIdentity(dir)
	if err != nil {
		return result, err
	}
	step, err := e.session(w).VerifyStepSource(dir, at)
	if errors.Is(err, timeline.ErrStepNotCommitted) {
		return result, bad("inspect-source needs a committed action step")
	}
	if err != nil {
		return result, err
	}
	recorded, err := decodeRecordedResidentAction(step.Event.Payload)
	if err != nil {
		return result, err
	}
	result = LocalTaskSourceInspection{
		World: world, History: history, Step: at, Position: step.Event.Position,
		Recorded: recorded != nil,
	}
	if recorded != nil {
		result.Source = &recorded.Source
		origin := step.Ancestor
		if origin == "" {
			origin = history
		}
		offer, err := recordedTaskQuestion(w, step.Previous, origin, at-1, step.BeforeDigest, recorded.action)
		if err != nil {
			return LocalTaskSourceInspection{}, err
		}
		result.Action, result.BeforeDigest, result.Law = recorded.action, step.BeforeDigest, offer.Law
		if workRoot == "" {
			if _, err := recordedResidentOffer(recorded.Source, offer); errors.Is(err, noResidentSuggestionOffer) {
				origin = ""
			} else if err != nil {
				return LocalTaskSourceInspection{}, err
			}
		} else {
			match, err := verifyResidentRecordedSource(ctx, workRoot, recorded.Source, offer, recorded.Input)
			if err != nil {
				return LocalTaskSourceInspection{}, err
			}
			result.Matched, result.CurrentReview, result.ReportedSubmitter = true, &match.current, match.by
		}
		result.SourceHistory = origin
	}
	if err := ctx.Err(); err != nil {
		return LocalTaskSourceInspection{}, err
	}
	if err := localSameBook(dir, original); err != nil {
		return LocalTaskSourceInspection{}, err
	}
	return result, nil
}

// Check the already decoded action against the separately verified prior state.
func recordedTaskQuestion(w pack.World, previous []byte, history string, at int, before, action string) (ResidentSuggestionQuestion, error) {
	_, offer, err := taskLocalQuestion(w, previous, history, at, before)
	if err != nil {
		return ResidentSuggestionQuestion{}, err
	}
	if !slices.Contains(offer.Actions, action) {
		return ResidentSuggestionQuestion{}, bad("recorded action is not an offered action at the verified prior head")
	}
	return offer, nil
}
