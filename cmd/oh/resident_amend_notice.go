package main

import (
	"context"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentAmendEvidence struct {
	Task             string `json:"task"`
	SubmissionRef    oh.Ref `json:"submissionRef"`
	BodySHA256       oh.Ref `json:"bodySha256"`
	OriginalSHA256   oh.Ref `json:"originalSha256"`
	VerificationRef  oh.Ref `json:"verificationRef,omitempty"`
	VerificationStep int    `json:"verificationStep,omitempty"`
	TakeOriginal     string `json:"takeOriginal,omitempty"`
	TakeBody         string `json:"takeBody,omitempty"`
	TakeReview       string `json:"takeReview,omitempty"`
}

type residentAmendReview struct {
	Task    string    `json:"task"`
	Intent  string    `json:"intent"`
	Status  oh.Status `json:"status"`
	Command string    `json:"command"`
}

type residentAmendNotice struct {
	Target       residentAmendEvidence   `json:"target"`
	TargetStatus oh.Status               `json:"targetStatus"`
	Previous     residentAmendEvidence   `json:"previousBasis"`
	Basis        *residentAmendEvidence  `json:"basis,omitempty"`
	Conflicts    []residentAmendEvidence `json:"conflicts,omitempty"`
	ConflictOnly bool                    `json:"conflictOnly,omitempty"`
	Reviews      []residentAmendReview   `json:"reviews,omitempty"`
	Next         string                  `json:"next"`
	OpenChange   string                  `json:"openChange,omitempty"`
	OpenKeep     string                  `json:"openKeep,omitempty"`
	Inspect      string                  `json:"inspectCurrent,omitempty"`
}

type residentClaimBasisEvidence struct {
	Task            string `json:"task"`
	SubmissionRef   oh.Ref `json:"submissionRef"`
	VerificationRef oh.Ref `json:"verificationRef"`
	Inspect         string `json:"inspect"`
	TakeBody        string `json:"takeBody"`
}

type residentClaimBasisNotice struct {
	Bound     residentClaimBasisEvidence   `json:"bound"`
	NewBasis  *residentClaimBasisEvidence  `json:"newBasis,omitempty"`
	Conflicts []residentClaimBasisEvidence `json:"conflicts,omitempty"`
	Meaning   string                       `json:"meaning"`
}

func (cmd command) formatResidentClaimBasisNotice(notice resident.ClaimBasisNotice) residentClaimBasisNotice {
	base := cmd.residentLedgerCommand()
	evidence := func(r resident.AmendmentRef) residentClaimBasisEvidence {
		return residentClaimBasisEvidence{Task: r.Task, SubmissionRef: r.SubmissionRef, VerificationRef: r.VerificationRef,
			Inspect: base + " replay" + residentPickShellFlag("--submission", string(r.SubmissionRef)),
			TakeBody: base + " resident extract" + residentPickShellFlag("--id", r.Task) + " --kind body" +
				residentPickShellFlag("--ref", string(r.BodySHA256)) + " --out " + residentPromptNewFile()}
	}
	const bound = "If you submit, the basis is still the ticket bound to your current claim packet. Returning the claim and reclaiming the same task does not switch the basis automatically."
	out := residentClaimBasisNotice{Bound: evidence(notice.Bound)}
	if len(notice.Conflicts) != 0 {
		out.Meaning = "Several competing tickets for the same basis were adopted. This notice does not choose one for you. " + bound
		for _, conflict := range notice.Conflicts {
			out.Conflicts = append(out.Conflicts, evidence(conflict))
		}
	} else {
		newBasis := evidence(notice.NewBasis)
		out.NewBasis = &newBasis
		out.Meaning = "Another amendment to the basis has passed review in this volume. " + bound
	}
	return out
}

func (cmd command) residentAmendNotices(ctx context.Context, s oh.Snapshot) ([]residentAmendNotice, error) {
	rows := s.Rows()
	if len(rows) == 0 || !resident.OrdinaryMaterialWork(s) {
		return nil, nil
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return nil, err
	}
	notices, err := archive.Amendments(ctx, s)
	if err != nil || len(notices) == 0 {
		return nil, err
	}

	statuses := make(map[string]oh.Status, len(rows))
	for _, row := range rows {
		statuses[row.Task] = row.Status
	}
	out := make([]residentAmendNotice, 0, len(notices))
	for _, notice := range notices {
		out = append(out, cmd.formatResidentAmendNotice(s, notice, statuses[notice.Target.Task]))
	}
	return out, nil
}

func (cmd command) formatResidentAmendNotice(s oh.Snapshot, notice resident.AmendmentNotice, status oh.Status) residentAmendNotice {
	base := cmd.residentLedgerCommand() + " resident"
	view := residentAmendNotice{
		Target:       formatResidentAmendEvidence(base, s, notice.Target),
		TargetStatus: status,
		Previous:     formatResidentAmendEvidence(base, s, notice.Previous),
		ConflictOnly: notice.ConflictOnly,
	}
	if notice.Basis.Task != "" && len(notice.Conflicts) == 0 && !notice.ConflictOnly {
		basis := formatResidentAmendEvidence(base, s, notice.Basis)
		view.Basis = &basis
	}
	if notice.Target.Task != "" {
		view.Inspect = residentPickReadCommand(base, "handoff", notice.Target.Task)
		if status == oh.Pending {
			view.Inspect = cmd.residentPendingReviewCommand(s, notice.Target.Task)
		}
	}
	for _, conflict := range notice.Conflicts {
		view.Conflicts = append(view.Conflicts, formatResidentAmendEvidence(base, s, conflict))
	}
	for _, review := range notice.Reviews {
		label := "change"
		if review.Intent == resident.AmendmentKeep {
			label = "keep"
		}
		read := residentPickReadCommand(base, "handoff", review.Task)
		if review.Status == oh.Pending {
			read = cmd.residentPendingReviewCommand(s, review.Task)
		}
		view.Reviews = append(view.Reviews, residentAmendReview{
			Task: review.Task, Intent: label, Status: review.Status, Command: read,
		})
	}
	switch {
	case len(view.Conflicts) > 0 || view.ConflictOnly:
		view.Next = "Several amendments to the same prior ticket were adopted. No basis was selected automatically. Extract and check each branch first."
	case len(view.Reviews) > 0:
		view.Next = "A reconsideration task already exists. Resume it or independently review it, as its status allows. The prior ticket is unchanged."
	case view.TargetStatus == oh.Passed && view.Basis != nil:
		view.Next = "First extract the prior body and the new basis. Use the evidence to open a reconsideration with disposition change or keep, replacing the new task ID and reason in the template."
		start := base + " question --id " + residentShellArg("<new-task-id>") + " --re-review=" + residentShellArg(notice.Target.Task) +
			" --basis=" + residentShellArg(notice.Basis.Task) + " --disposition "
		why := " --words " + residentShellArg("<reason-for-reconsideration>")
		view.OpenChange, view.OpenKeep = start+"change"+why, start+"keep"+why
	default:
		view.Next = "The prior downstream ticket has not been adopted. Check the current handoff or pending review first; this notice does not invalidate the prior work."
	}
	return view
}

func formatResidentAmendEvidence(base string, s oh.Snapshot, r resident.AmendmentRef) residentAmendEvidence {
	evidence := residentAmendEvidence{Task: r.Task, SubmissionRef: r.SubmissionRef, BodySHA256: r.BodySHA256,
		OriginalSHA256: r.OriginalSHA256, VerificationRef: r.VerificationRef, VerificationStep: r.VerificationStep}
	take := base + " extract --id " + residentShellArg(r.Task) + " --kind "
	file := " --out " + residentShellArg("<new-file-outside-volume>")
	if r.OriginalSHA256 != "" {
		evidence.TakeOriginal = take + "original --ref " + residentShellArg(string(r.OriginalSHA256)) + file
	}
	if r.BodySHA256 != "" {
		evidence.TakeBody = take + "body --ref " + residentShellArg(string(r.BodySHA256)) + file
	}
	if r.VerificationStep > 0 && r.VerificationStep <= len(s.Log) {
		record := s.Log[r.VerificationStep-1]
		v := record.Entry.Verification
		if record.Step == r.VerificationStep && record.Ref == r.VerificationRef && record.Rejection == "" && record.Entry.Task == r.Task &&
			v != nil && v.Submission == r.SubmissionRef && v.After != nil && v.After.Predicate.Output != "" {
			evidence.TakeReview = take + "receipt --ref " + residentShellArg(string(v.After.Predicate.Output)) + file
		}
	}
	return evidence
}
