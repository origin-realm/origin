package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

type residentHandoffRead struct {
	Recovery        *residentRecovery        `json:"recovery,omitempty"`
	PreviousVerdict *residentPreviousVerdict `json:"previousVerdict,omitempty"`

	residentRetryRead
	residentDraftRead
	residentVerdictPageLink
	SubmitGuide           *residentSubmitGuide   `json:"submitGuide,omitempty"`
	PageAnchor            oh.Ref                 `json:"pageAnchor,omitempty"`
	PreviousReturn        *residentReturnHandoff `json:"previousReturn,omitempty"`
	PageNotes             []resident.PageNote    `json:"pageNotes,omitempty"`
	PageNotesMeaning      string                 `json:"pageNotesMeaning,omitempty"`
	PageNotesWarning      string                 `json:"pageNotesWarning,omitempty"`
	LocalPageKeeps        []residentKeptItem     `json:"localPageKeeps,omitempty"`
	LocalPageKeepsWarning string                 `json:"localPageKeepsWarning,omitempty"`
}

type residentDraftRead struct {
	TakeDraft string `json:"takeFailedDraft,omitempty"`
	Meaning   string `json:"failedDraftMeaning,omitempty"`
}

func (cmd command) residentReturnDraft(ctx context.Context, archive resident.Archive, s oh.Snapshot, d resident.Detail, o residentOptions) error {
	row := d.Task
	if row.Claim == nil || d.Packet == nil || row.ClaimRef != oh.Ref(o.claim) || !sameResidentActor(row.Claim.By, o.by) {
		return errors.New("A draft may be returned only with your own current claim for that task. The claim was not returned")
	}
	if s.IntakeClosedAfterClaimReturn(row.Task) {
		return errors.New("This volume cannot issue a new claim after a return, so it will not release the current claim without a handoff")
	}
	body, err := readResidentFlagInput(o.body, residentBodyFileGuide)
	if err != nil {
		return fmt.Errorf("Could not read the entire draft; the claim was not returned: %w", err)
	}
	if err := resident.CheckReturnedDraftInput(body, o.reason); err != nil {
		return fmt.Errorf("Could not return the entire draft; the claim was not returned: %w", err)
	}
	failure, err := cmd.residentDraftFailure(ctx, archive, s, d, body)
	if err != nil {
		return err
	}
	if err := cmd.checkResidentDraftHead(ctx, s); err != nil {
		return err
	}
	reason, err := archive.SaveReturnedDraft(ctx, s, row.Task, row.ClaimRef, o.by, body, o.reason, failure)
	if err != nil {
		return fmt.Errorf("Could not archive the entire draft; the return was not recorded: %w", err)
	}
	entry := oh.Entry{Task: row.Task, Waste: &oh.Waste{By: o.by, Claim: row.ClaimRef, Reason: reason}}
	if _, err := cmd.append(ctx, s, entry); err != nil {
		if errors.Is(err, oh.ErrLedgerChanged) {
			return errors.New("The volume head changed; the return was not appended. Reopen this volume and check the claim ticket. No automatic retry")
		}
		return fmt.Errorf("Could not confirm the draft return receipt; it may already be recorded. Reopen the volume and check the original claim before doing anything else. Do not return it again: %w", err)
	}
	return nil
}

func (cmd command) residentDraftFailure(ctx context.Context, archive resident.Archive, s oh.Snapshot, d resident.Detail, body []byte) (resident.DraftFailure, error) {
	if !resident.IsProblem(d.Task.Question) && !countercheck.IsSegment(d.Task.Question.MaterialChecker) {
		return resident.DraftFailure{}, errors.New("This task has no native preflight verifier that supports returning a failed draft")
	}
	// A problem parser refusal concerns the registered question, not this draft.
	if _, err := counter.ProblemMachine([]byte(d.Original)); err != nil {
		return resident.DraftFailure{}, errors.New("The registered question cannot be replayed, so this does not count as a draft failure")
	}
	result, err := cmd.runResidentPreview(ctx, archive, s, d.Task, func() ([]byte, error) { return body, nil })
	if err != nil {
		return resident.DraftFailure{}, err
	}
	if err := ctx.Err(); err != nil {
		return resident.DraftFailure{}, err
	}
	rejected := errors.Is(result.checkerErr, counter.ErrRejected)
	unfinished := errors.Is(result.checkerErr, counter.ErrUnfinished)
	switch {
	case result.checkerErr == nil:
		return resident.DraftFailure{}, errors.New("The body already passed preflight; it cannot be returned as a failed draft")
	case rejected && !unfinished:
		return resident.DraftFailure{Diagnostic: "Not established: " + result.checkerErr.Error()}, nil
	case unfinished && !rejected:
		return resident.DraftFailure{
			Diagnostic: "Verification incomplete: " + result.checkerErr.Error(), InputBytesLimit: counter.IsResidentInputLimit(result.checkerErr),
		}, nil
	default:
		return resident.DraftFailure{}, errors.New("No reproducible native failure diagnostic was obtained")
	}
}

func (cmd command) residentDraftGuide(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row) residentDraftRead {
	if !cmd.materialOnly || row.Claim == nil || row.ClaimRef == "" ||
		!archive.HasReturnedDraft(ctx, s, row.Task, row.ClaimRef, row.Claim.By) {
		return residentDraftRead{}
	}
	take := cmd.residentLedgerCommand() + " resident extract --kind draft --id " + residentShellArg(row.Task) +
		" --by <your-public-seat> --family <your-family> --claim " + residentShellArg(string(row.ClaimRef)) + " --out <new-file-outside-volume>"
	return residentDraftRead{TakeDraft: take,
		Meaning: "The previous holder explicitly allowed only the immediate next claimant for this task to extract the failed draft. With a new claim in place, blocked describes the previous return and does not stop current work. You can skip the draft if you want to work independently first. Replaying the check requires explicit extraction, and the draft is not a reviewed basis."}
}

func (cmd command) residentTakeDraft(ctx context.Context, archive resident.Archive, s oh.Snapshot, d resident.Detail, o residentOptions) error {
	draft, err := archive.ReturnedDraft(ctx, s, d.Task.Task, oh.Ref(o.claim), o.by)
	if err != nil {
		return err
	}
	body := []byte(draft.Body)
	failure, err := cmd.residentDraftFailure(ctx, archive, s, d, body)
	if err != nil || failure.Diagnostic != draft.Diagnostic || draft.InputBytesLimit && !failure.InputBytesLimit {
		return errors.New("Could not reproduce the same failure diagnostic; no draft saved")
	}
	if err := cmd.checkResidentDraftHead(ctx, s); err != nil {
		return err
	}
	if err := saveResidentBytes(o.out, body); err != nil {
		return errors.New("No draft saved. Check that --out names a new file in a writable directory")
	}
	return cmd.write(map[string]any{"file": o.out, "sha256": draft.BodySha256, "bytes": len(body),
		"note": draft.Note, "diagnostic": draft.Diagnostic, "status": draft.Status, "meaning": draft.Meaning})
}

func (cmd command) checkResidentDraftHead(ctx context.Context, base oh.Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := cmd.ledger.Open()
	if err != nil || len(current.Log) != len(base.Log) || current.Digest != base.Digest {
		return errors.New("Could not verify the source volume head. Reopen the volume and check it; do not retry automatically")
	}
	return ctx.Err()
}
