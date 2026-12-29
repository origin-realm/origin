package main

import (
	"context"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentDiff struct {
	Task      string               `json:"task"`
	Previous  residentDiffDraft    `json:"previous"`
	Current   residentDiffDraft    `json:"current"`
	Summary   string               `json:"summary"`
	Changes   []residentDiffChange `json:"changes,omitempty"`
	Truncated bool                 `json:"truncated,omitempty"`
}

type residentDiffDraft struct {
	Step   int                `json:"step"`
	Ticket oh.Ref             `json:"submissionRef"`
	Body   oh.Ref             `json:"bodySha256"`
	Review residentDiffReview `json:"review"`
}

type residentDiffReview struct {
	Status  string `json:"status"`
	Step    int    `json:"step,omitempty"`
	Ref     oh.Ref `json:"verificationRef,omitempty"`
	Receipt oh.Ref `json:"receiptRef,omitempty"`
}

// readResidentDiff compares the two neighboring accepted submissions of one
// question. detail must have been verified by Archive.Detail at this head.
func readResidentDiff(ctx context.Context, archive resident.Archive, s oh.Snapshot, detail resident.Detail, show bool) (*residentDiff, error) {
	previous, current, err := resident.ResidentDiffSubmissions(s, detail)
	if err != nil || previous.Step == 0 {
		return nil, err
	}
	task := detail.Task.Task
	before, err := archive.DetailAt(ctx, s, previous.Row, previous.Step)
	if err != nil {
		return nil, fmt.Errorf("Cannot verify the previous submission for task %q at step %d: %w", task, previous.Step, err)
	}
	if before.QuestionRef != detail.QuestionRef || before.Submission == nil {
		return nil, fmt.Errorf("Task %q at step %d lacks a submission body for that task", task, previous.Step)
	}

	oldReview, err := residentDiffVerdict(s, s.Log[previous.Step:current.Step-1], previous.Row)
	if err != nil {
		return nil, err
	}
	newReview, err := residentDiffVerdict(s, s.Log[current.Step:], current.Row)
	if err != nil {
		return nil, err
	}
	if newReview.Receipt != detail.ReceiptID() {
		return nil, fmt.Errorf("The current submission for task %q does not match the verdict receipt", task)
	}
	diff := &residentDiff{
		Task:     task,
		Previous: residentDiffDraft{Step: previous.Step, Ticket: previous.Row.Ticket, Body: before.Submission.Body, Review: oldReview},
		Current:  residentDiffDraft{Step: current.Step, Ticket: current.Row.Ticket, Body: detail.Submission.Body, Review: newReview},
	}
	diff.compare(before.Body, detail.Body, show)
	return diff, nil
}

func residentDiffVerdict(s oh.Snapshot, records []oh.Record, submitted oh.Row) (residentDiffReview, error) {
	verdict, err := resident.LatestResidentDiffVerdict(s, records, submitted)
	if err != nil {
		return residentDiffReview{}, err
	}
	if verdict.Step == 0 {
		return residentDiffReview{Status: "not-reviewed"}, nil
	}
	review := residentDiffReview{Status: "rejected", Step: verdict.Step, Ref: verdict.Ref, Receipt: verdict.ReceiptRef}
	if verdict.Status == oh.Passed {
		review.Status = "adopted"
	} else if verdict.ReviewerApproved {
		review.Status = "approved-not-adopted"
	}
	return review, nil
}
