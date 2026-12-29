package main

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentShiftHint = "A claim was returned. Resume by task ID to see what the previous claimant wrote; it was neither submitted nor reviewed."
const residentShiftSendGuide = "With --handoff, the only handoff text is --reason. It is recorded in the ledger; workspaces, files, and attachments are not transferred. " +
	"Others who have not claimed this task may read it in the same ledger, so leave out private material. Write one actionable sentence, for example: I checked the first two items; next, check the original for the third."

func residentShiftQuestion(q oh.Question) bool {
	contract, err := resident.QuestionContract(q)
	return err == nil && contract == "" && q.Material != "" && q.MaterialChecker == ""
}

func (cmd command) checkResidentShift(ctx context.Context, a resident.Archive, s oh.Snapshot, d resident.Detail, o residentOptions) error {
	row := d.Task
	if !cmd.materialOnly || !residentShiftQuestion(row.Question) {
		return errors.New("--handoff is only for ordinary material tasks without a fixed verification contract; the claim was not returned")
	}
	if row.Claim == nil || d.Packet == nil || row.ClaimRef != oh.Ref(o.claim) || !sameResidentActor(row.Claim.By, o.by) {
		return errors.New("You can only hand off your own current claim; the claim was not returned")
	}
	if row.Submission != nil || row.Ticket != "" {
		return errors.New("You can only hand off work that has not been submitted. Use the existing submission and return flow for this task")
	}
	if release := residentRelease(s); release == nil || release.MaxUSDCents != 0 || s.IntakeClosedAfterClaimReturn(row.Task) {
		return errors.New("This ledger could not issue a new claim after a return. The claim was not returned; use the existing flow")
	}
	upstream, err := a.CurrentUpstream(ctx, s, row)
	if err != nil || !slices.Equal(upstream, d.Packet.Upstream) {
		return errors.New("A current prerequisite changed or could not be checked; the claim was not returned")
	}
	return ctx.Err()
}

func residentReturnUnfiled(row oh.Row) bool {
	return row.Question.Material != "" && row.Submission == nil && row.Ticket == "" &&
		(row.Claim != nil || row.Status == oh.Blocked)
}

// Use the most recent admitted same-task events. An older return cannot
// survive another filing, another return, or a change to the active claim.
func recentResidentReturn(s oh.Snapshot, row oh.Row) oh.Record {
	if !residentReturnUnfiled(row) {
		return oh.Record{}
	}
	var prior, last oh.Record
	for _, record := range s.Log {
		if record.Rejection != "" || record.Entry.Task != row.Task {
			continue
		}
		if record.Entry.Submission != nil {
			return oh.Record{}
		}
		prior, last = last, record
	}
	return residentReturnRecord(s, row, prior, last)
}

func residentReturnRecord(s oh.Snapshot, row oh.Row, prior, last oh.Record) oh.Record {
	if row.Claim != nil {
		if last.Entry.Claim == nil || *last.Entry.Claim != *row.Claim || rules.Ticket(last.Step, last.Ref) != row.ClaimRef {
			return oh.Record{}
		}
		last = prior
	}
	waste := last.Entry.Waste
	if waste == nil || last.Ref == "" || waste.Claim == "" || waste.Submission != "" || waste.At != "" || waste.Scope != "" ||
		strings.TrimSpace(waste.Reason) == "" || resident.IsReturnedDraftReason(waste.Reason) || !residentShiftQuestion(row.Question) {
		return oh.Record{}
	}
	before, ok := s.RowAt(last.Step-1, row.Task)
	after, admitted := s.RowAt(last.Step, row.Task)
	if !ok || before.Claim == nil || before.ClaimRef != waste.Claim || !sameResidentActor(before.Claim.By, waste.By) ||
		before.Question.Material != row.Question.Material || !admitted || after.Status != oh.Blocked ||
		after.ClaimRef != "" || after.Because != waste.Reason {
		return oh.Record{}
	}
	return last
}

// Index the last two admitted events for potential returns in one pass. The
// preceding event matters when the current claim is a handoff to a new seat.
func residentPreviewReturns(s oh.Snapshot, rows []oh.Row) map[string]bool {
	type recentSteps struct{ prior, last int }
	steps := make(map[string]recentSteps)
	for _, row := range rows {
		if residentReturnUnfiled(row) {
			steps[row.Task] = recentSteps{}
		}
	}
	if len(steps) == 0 {
		return nil
	}
	for i, record := range s.Log {
		task := record.Entry.Task
		previous, candidate := steps[task]
		if !candidate || record.Rejection != "" {
			continue
		}
		if record.Entry.Submission != nil {
			delete(steps, task)
			continue
		}
		steps[task] = recentSteps{prior: previous.last, last: i + 1}
	}
	returned := make(map[string]bool)
	for _, row := range rows {
		step := steps[row.Task]
		if step.last == 0 {
			continue
		}
		var prior oh.Record
		if step.prior != 0 {
			prior = s.Log[step.prior-1]
		}
		if residentReturnRecord(s, row, prior, s.Log[step.last-1]).Ref != "" {
			returned[row.Task] = true
		}
	}
	return returned
}

func residentReturnPreviewBecause(reason string, returned bool) string {
	if returned {
		return "The claim was returned and can be revisited. Resume by task ID to read why."
	}
	return reason
}

type residentReturnHandoff struct {
	By           oh.Actor `json:"by"`
	Step         int      `json:"step"`
	RecordRef    oh.Ref   `json:"recordRef"`
	ClaimRef     oh.Ref   `json:"claimRef"`
	OriginalRef  oh.Ref   `json:"originalRef"`
	TakeOriginal string   `json:"takeOriginal"`
	Reason       string   `json:"reason"`
	Meaning      string   `json:"meaning"`
}

func (cmd command) residentReturnHandoff(s oh.Snapshot, d resident.Detail) *residentReturnHandoff {
	if !cmd.materialOnly {
		return nil
	}
	record := recentResidentReturn(s, d.Task)
	waste := record.Entry.Waste
	if waste == nil {
		return nil
	}
	take := cmd.residentTakeOriginalCommand(d)
	if take == "" {
		return nil
	}
	return &residentReturnHandoff{
		By: waste.By, Step: record.Step, RecordRef: record.Ref, ClaimRef: waste.Claim,
		OriginalRef: d.OriginalRef, TakeOriginal: take, Reason: waste.Reason,
		Meaning: "This is the previous claimant's own account, neither submitted nor reviewed. It is not permission, a finished result, or a promise that someone else can claim the task.",
	}
}

func (cmd command) residentTakeOriginalCommand(d resident.Detail) string {
	if d.OriginalRef == "" || d.OriginalRef != d.Task.Question.Material {
		return ""
	}
	return cmd.residentLedgerCommand() + " resident extract" + residentPickShellFlag("--id", d.Task.Task) +
		" --kind original" + residentPickShellFlag("--ref", string(d.OriginalRef)) + " --out " + residentPromptNewFile()
}
