package main

import (
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentRetryRead struct {
	residentReviewRead
	RetryGuide *residentRetryGuide `json:"retryGuide,omitempty"`
}

type residentRetryGuide struct {
	Submission   oh.Ref `json:"submissionRef"`
	Review       oh.Ref `json:"reviewRef"`
	Body         oh.Ref `json:"bodySha256"`
	TakeBody     string `json:"takeBody"`
	TakeReview   string `json:"takeReview"`
	Next         string `json:"nextCommand,omitempty"`
	Instructions string `json:"instructions"`
}

func (cmd command) residentRetryGuide(s oh.Snapshot, d resident.Detail) *residentRetryGuide {
	row := d.Task
	if !cmd.materialOnly || row.Status != oh.Failed || row.Ticket == "" || d.Submission == nil ||
		d.Submission.Body == "" || d.Native == nil || d.Native.Approved || d.Native.ReceiptRef == "" {
		return nil
	}
	base := cmd.residentLedgerCommand() + " resident "
	id := residentPickShellFlag("--id", row.Task)
	const by = " --by <your-seat> --family <your-family>"
	var next string
	if row.ClaimRef != "" {
		next = base + "submit" + id + by + residentPickShellFlag("--claim", string(row.ClaimRef)) + " --body <original-body-file-path>"
	} else if !s.IntakeClosed() {
		next = base + "claim" + id + by + " --model <version>"
	}
	take := base + "extract --id " + residentShellArg(row.Task)
	return &residentRetryGuide{
		Submission: row.Ticket,
		Review:     d.Native.ReceiptRef,
		Body:       d.Submission.Body,
		TakeBody:   take + " --kind body --ref " + residentShellArg(string(d.Submission.Body)) + " --out <new-file-outside-volume>",
		TakeReview: take + " --kind receipt --ref " + residentShellArg(string(d.Native.ReceiptRef)) + " --out <new-file-outside-volume>",
		Next:       next,
		Instructions: "A rejection does not require a revision. You can extract the last submitted body first. If the volume still accepts claims, the original author can reclaim the task and resubmit the identical file as a dissent. " +
			"Only the current holder may use the claim ticket. Do not borrow someone else's. The prior verdict remains on record. A different reviewer from a different family must independently review the new ticket. Reclaiming or changing holders does not remove the independence restrictions for any previous submitter or family on this task.",
	}
}
