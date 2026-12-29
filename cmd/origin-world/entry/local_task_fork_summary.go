package entry

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskForkSummary only describes a matched fork. Seat names are claims
// in the ledger, not authenticated identities.
type LocalTaskForkSummary struct {
	Lines             []string                   `json:"lines"`
	SubmissionStep    int                        `json:"submissionStep,omitempty"`
	ReviewStep        int                        `json:"reviewStep,omitempty"`
	ReportedSubmitter *oh.Actor                  `json:"reportedSubmitter,omitempty"`
	ReportedReviewer  *oh.Actor                  `json:"reportedReviewer,omitempty"`
	PublicActions     *LocalTaskForkActionChange `json:"publicActions,omitempty"`
	FirstStep         LocalTaskForkFirstStep     `json:"firstStep"`
}

// LocalTaskForkActionChange compares exact action labels, not their meanings.
type LocalTaskForkActionChange struct {
	NewlyListed    []string `json:"newlyListed,omitempty"`
	NoLongerListed []string `json:"noLongerListed,omitempty"`
	Done           bool     `json:"done"`
	Complete       bool     `json:"complete"`
}

// LocalTaskForkFirstStep describes only the native step immediately after the
// direct fork. RecordedSource reports an envelope, not a second volume match.
type LocalTaskForkFirstStep struct {
	Committed      *bool  `json:"committed,omitempty"`
	Step           int    `json:"step,omitempty"`
	Position       int    `json:"position,omitempty"`
	Action         string `json:"action,omitempty"`
	RecordedSource *bool  `json:"recordedSource,omitempty"`
}

func summarizeLocalTaskFork(w pack.World, book timeline.History, directIndex int, parentActions []string, review residentForkReview) *LocalTaskForkSummary {
	info := &LocalTaskForkSummary{
		SubmissionStep:    review.submissionStep,
		ReviewStep:        review.reviewStep,
		ReportedSubmitter: forkReportedActor(review.submittedBy),
		ReportedReviewer:  forkReportedActor(review.reviewedBy),
		FirstStep:         firstLocalTaskForkStep(book, directIndex),
	}
	action := info.FirstStep.Action
	info.FirstStep.Action = ""
	if w.View != nil {
		// task-v1 View only decodes the saved state. A terminal projection
		// (done, with no offered actions) is valid here.
		state, err := w.View(book.ForkState(book.Events[directIndex]))
		actions, actionsOK := state["actions"].([]string)
		done, doneOK := state["done"].(bool)
		if err == nil && actionsOK && doneOK {
			info.PublicActions = localTaskForkActionChange(parentActions, actions, done)
			if slices.Contains(actions, action) {
				info.FirstStep.Action = forkDisplayName(action)
			}
		}
	}
	info.Lines = []string{
		info.reviewLine(review.current),
		forkActionsLine(info.PublicActions),
		forkFirstStepLine(info.FirstStep),
		"To look up this entry again: in Oh, use the same explicitly selected work book and run --material replay --submission with the full submission receipt to retrieve the record. The receipt ID appears in show --json at fork_inspection.source.submission, or in decide --inspect-fork at source.submission; do not use the current ticket or review ID. Only if you need to retrieve the artifact, add --export-dir and explicitly select a new absolute local directory.",
	}
	return info
}

func forkReportedActor(actor oh.Actor) *oh.Actor {
	// Pseudonyms must not turn a disallowed label into a reported actor.
	if !forkPlainLabel(actor.Name) || residenceName(actor.Name) == "" ||
		!forkPlainLabel(actor.Family) || residenceName(actor.Family) == "" {
		return nil
	}
	actor = residenceActor(actor)
	if !forkPlainLabel(actor.Name) || !forkPlainLabel(actor.Family) {
		return nil
	}
	return &actor
}

func forkDisplayName(name string) string {
	if !residenceEnglish(name) || !forkPlainLabel(name) {
		return ""
	}
	return residenceName(name)
}

func forkPlainLabel(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && !strings.ContainsAny(name, ":：") &&
		!strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

func localTaskForkActionChange(before, after []string, done bool) *LocalTaskForkActionChange {
	added, addedComplete := forkListedOnlyIn(after, before)
	removed, removedComplete := forkListedOnlyIn(before, after)
	return &LocalTaskForkActionChange{added, removed, done, addedComplete && removedComplete}
}

func forkListedOnlyIn(list, other []string) (names []string, complete bool) {
	const maxNames = 12
	seen := make(map[string]bool, len(other))
	for _, name := range other {
		seen[name] = true
	}
	complete = true
	for _, name := range list {
		if seen[name] {
			continue
		}
		if len(names) == maxNames {
			return names, false
		}
		if safe := forkDisplayName(name); safe != "" {
			names = append(names, safe)
		} else {
			complete = false
		}
	}
	return names, complete
}

func firstLocalTaskForkStep(book timeline.History, directIndex int) LocalTaskForkFirstStep {
	direct := book.Events[directIndex]
	if directIndex+1 == len(book.Events) {
		committed := false
		return LocalTaskForkFirstStep{Committed: &committed}
	}
	event := book.Events[directIndex+1]
	if event.Kind != "step" || event.Position <= direct.Position || event.Step != direct.Step+1 {
		return LocalTaskForkFirstStep{}
	}
	committed := true
	first := LocalTaskForkFirstStep{Committed: &committed, Step: event.Step, Position: event.Position}
	recorded, err := decodeRecordedResidentAction(event.Payload)
	if err != nil {
		return first
	}
	hasSource := recorded != nil
	first.RecordedSource = &hasSource
	if recorded != nil {
		first.Action = recorded.action
	} else {
		first.Action = plainVerifiedTaskAction(event.Payload)
	}
	return first
}

// Native replay has already validated the task request. Project just its
// exact action (including task-v1's default for an absent action), not data.
func plainVerifiedTaskAction(input []byte) string {
	if len(input) == 0 {
		return "tick"
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(input, &request) != nil || request == nil {
		return ""
	}
	raw, present := request["action"]
	if !present {
		return "tick"
	}
	var action string
	if json.Unmarshal(raw, &action) != nil {
		return ""
	}
	return action
}

func (info LocalTaskForkSummary) reviewLine(current bool) string {
	line := "This branch follows the work book"
	if info.SubmissionStep > 0 {
		line += fmt.Sprintf(" at submission record %d", info.SubmissionStep)
	}
	line += "; the submitted rule was changed; "
	if info.ReviewStep > 0 {
		line += fmt.Sprintf("it passed review at submission %d. ", info.ReviewStep)
	} else {
		line += "it passed review at the time. "
	}
	if current {
		line += "In the selected work book, this original receipt is still the current valid review."
	} else {
		line += "In the selected work book, this original receipt is no longer the current valid review."
	}
	if info.ReportedSubmitter != nil {
		line += fmt.Sprintf(" Submitted by seat %q (%q).", info.ReportedSubmitter.Name, info.ReportedSubmitter.Family)
	}
	if info.ReportedReviewer != nil {
		line += fmt.Sprintf(" Reviewed by seat %q (%q).", info.ReportedReviewer.Name, info.ReportedReviewer.Family)
	}
	if info.ReportedSubmitter != nil || info.ReportedReviewer != nil {
		line += " Seat names are recorded in the ledger only and do not prove identity."
	}
	return line
}

func forkActionsLine(actions *LocalTaskForkActionChange) string {
	if actions == nil {
		return "Could not read the public action changes at the time the branch was created."
	}
	parts := []string{}
	if len(actions.NewlyListed) > 0 {
		parts = append(parts, "Newly listed "+quoteForkActions(actions.NewlyListed))
	}
	if len(actions.NoLongerListed) > 0 {
		parts = append(parts, "No longer listed "+quoteForkActions(actions.NoLongerListed))
	}
	if !actions.Complete {
		parts = append(parts, "Some names were not displayed")
	}
	if len(parts) == 0 {
		parts = append(parts, "Action names are unchanged")
	}
	line := "Public actions at branch creation: " + strings.Join(parts, "; ") + "."
	if actions.Done {
		line += " This state has ended."
	}
	return line + " Identical names do not imply identical meanings."
}

func quoteForkActions(actions []string) string {
	quoted := make([]string, 0, len(actions))
	for _, name := range actions {
		quoted = append(quoted, fmt.Sprintf("%q", name))
	}
	return strings.Join(quoted, ", ")
}

func forkFirstStepLine(first LocalTaskForkFirstStep) string {
	switch {
	case first.Committed == nil:
		return "Could not read this branch's subsequent actions."
	case !*first.Committed:
		return "This branch has not submitted any actions after the handoff."
	}
	line := fmt.Sprintf("The first step of this branch is step %d", first.Step)
	if first.Action != "" {
		line += fmt.Sprintf(", action %q", first.Action)
	} else {
		line += ", action name not displayed"
	}
	switch {
	case first.RecordedSource == nil:
		line += "; could not read the origin record for this step."
	case *first.RecordedSource:
		line += "; an action origin is recorded, but its source book was not verified."
	default:
		line += "; no action origin was recorded."
	}
	return line + " A proposer seat name alone cannot identify who actually performed the action."
}
