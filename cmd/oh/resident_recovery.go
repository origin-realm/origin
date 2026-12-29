package main

import (
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentRecovery struct {
	State             string                  `json:"state"`
	AsOfStep          int                     `json:"asOfStep"`
	Status            oh.Status               `json:"status"`
	Next              string                  `json:"next"`
	CurrentClaim      oh.Ref                  `json:"currentClaimRef,omitempty"`
	CurrentSubmission oh.Ref                  `json:"currentSubmissionRef,omitempty"`
	LastAccepted      *residentRecoveryAction `json:"lastAccepted,omitempty"`
	LastRefusedStep   int                     `json:"lastRefusedStep,omitempty"`
	Meaning           string                  `json:"meaning"`
}

type residentRecoveryAction struct {
	Step       int       `json:"step"`
	Action     string    `json:"action"`
	Status     oh.Status `json:"statusAfter"`
	ClaimRef   oh.Ref    `json:"claimRef,omitempty"`
	Submission oh.Ref    `json:"submissionRef,omitempty"`
	Approved   *bool     `json:"approved,omitempty"`
	By         *oh.Actor `json:"by,omitempty"`
}

// The caller already checked this detail. Only journal facts from the selected
// task are needed here; no additional material is opened.
func readResidentRecovery(s oh.Snapshot, detail resident.Detail) *residentRecovery {
	row := detail.Task
	r := &residentRecovery{
		AsOfStep: len(s.Log), Status: row.Status,
		Meaning: "This is the task's ledger state at the indicated step, not the receipt for your last command. Check the original seat name, family, and full claim ID or submission reference. A refused step is neither an accepted action nor a rejected review verdict.",
	}
	for i := len(s.Log) - 1; i >= 0; i-- {
		record := s.Log[i]
		if record.Entry.Task != row.Task {
			continue
		}
		if record.Rejection != "" {
			if r.LastRefusedStep == 0 {
				r.LastRefusedStep = record.Step
			}
		} else if r.LastAccepted == nil {
			r.LastAccepted = residentAcceptedRecovery(s, record)
		}
		if r.LastAccepted != nil && r.LastRefusedStep != 0 {
			break
		}
	}
	switch {
	case row.Claim != nil:
		// A newly issued claim can coexist with an old blocked or expired
		// submission state. Keep that status but follow the live claim.
		r.State, r.CurrentClaim = "held", row.ClaimRef
		r.Next = "Only the current claim ID is valid. Check that it belongs to your seat and family, then continue from the same claim packet without claiming again."
	case row.Status == oh.Expired || row.Status == oh.Blocked:
		r.State = "changed"
		r.Next = "The state has changed; the old claim, submission, or review cannot be repeated. Check the current task state and the original verdict or return notice. If you want to take over, use next to see whether you can claim it."
	case row.Status == oh.Pending:
		r.State, r.CurrentSubmission = "waiting-for-review", row.Ticket
		r.Next = "This submission is already filed. The submitter must wait for a reviewer from a different family and must not submit again. To check the pending submission, use the original pending-review entry point."
	case row.Status == oh.Passed || row.Status == oh.Failed:
		r.State, r.CurrentSubmission = "review-recorded", row.Ticket
		r.Next = "A verdict is already recorded for this submission. Do not review it again. Distinguish approval at that step from the current state. Use replay --submission if authorized to inspect the original submission."
	case r.LastAccepted != nil:
		r.State = "changed"
		r.Next = "A previously accepted action does not establish current eligibility. This task has no claim or submission to resume. Check the current state rather than retrying the old command."
	default:
		r.State = "unconfirmed"
		r.Next = "No accepted action matched this request. That does not prove nothing was written. If you still need to continue, first check your seat authorization and the original selection token. Do not rerun the command to find out what happened."
	}
	return r
}

func residentAcceptedRecovery(s oh.Snapshot, record oh.Record) *residentRecoveryAction {
	entry := record.Entry
	after, ok := s.RowAt(record.Step, entry.Task)
	if !ok {
		return nil
	}
	action := &residentRecoveryAction{Step: record.Step, Status: after.Status}
	switch {
	case entry.Claim != nil:
		action.Action, action.ClaimRef, action.By = "claim", after.ClaimRef, &entry.Claim.By
	case entry.Submission != nil:
		action.Action, action.ClaimRef, action.Submission, action.By = "submit", entry.Submission.Claim, after.Ticket, &entry.Submission.By
	case entry.Verification != nil:
		review := entry.Verification
		action.Action, action.Submission, action.Approved, action.By = "review", review.Submission, &review.Approved, &review.By
	case entry.Waste != nil:
		waste := entry.Waste
		action.Action, action.ClaimRef, action.Submission = "return", waste.Claim, waste.Submission
		if waste.By != (oh.Actor{}) {
			action.By = &waste.By
		}
	default:
		return nil
	}
	return action
}
