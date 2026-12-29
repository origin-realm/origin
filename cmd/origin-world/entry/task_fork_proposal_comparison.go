package entry

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalTaskProposalComparison describes the selected work volume at its own
// cutoff, not what the resident knew at the world cut or a new approval.
type LocalTaskProposalComparison struct {
	WorkStep int                      `json:"workStep"`
	Matches  []LocalTaskProposalMatch `json:"matches"`
	Lines    []string                 `json:"lines"`
}

// LocalTaskProposalMatch names a historical submission ticket, never a review
// ref, a work task name, a question original or any part of the answer.
type LocalTaskProposalMatch struct {
	QuestionStep      int                       `json:"questionStep"`
	QuestionStatus    oh.Status                 `json:"questionStatus"`
	Submission        oh.Ref                    `json:"submission"`
	SubmissionStep    int                       `json:"submissionStep"`
	SameSubmission    bool                      `json:"sameSubmission"`
	ReportedSubmitter *oh.Actor                 `json:"reportedSubmitter,omitempty"`
	Reviews           []LocalTaskProposalReview `json:"reviews"`
}

type LocalTaskProposalReview struct {
	Step     int       `json:"step"`
	Approved bool      `json:"approved"`
	Status   oh.Status `json:"status"`
}

func previewTaskProposals(ctx context.Context, session *timeline.Session, w pack.World, dir, history string, at int, change []byte, law string, selected taskProposalSelection) ([]byte, *LocalTaskProposalComparison, error) {
	original, err := localBookIdentity(dir)
	if err != nil {
		return nil, nil, invalidTaskPreviewCut()
	}
	cut, err := session.PreviewBranchAt(dir, at, change)
	if err != nil {
		return nil, nil, invalidTaskPreviewCut()
	}
	if at < cut.ForkAt {
		return nil, nil, bad("The selected child history had not forked yet at this step; explicitly select the history that was current then")
	}
	ruleSource, ok := selected.lookup(law)
	if !ok {
		return nil, nil, bad("Fork preview could not verify the local law source for this change")
	}
	workDir, work, err := openResidentForkVolume(ctx, selected.workRoot)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, bad("Fork preview could not verify the selected work ledger")
	}
	offer, err := residentForkOffer(w, cut.Before, history, at, cut.Prefix)
	info := &LocalTaskProposalComparison{
		WorkStep: len(work.Log),
		Matches:  []LocalTaskProposalMatch{},
		Lines:    []string{fmt.Sprintf("Comparison covers the selected work ledger through entry %d; this does not imply that the world had received those entries by the cut point. Preview did not run; this is not approval, submission evidence, or resource authorization.", len(work.Log))},
	}
	switch {
	case errors.Is(err, noLocalDecision):
		// Still required a valid main book. No offer can be matched here.
	case err != nil:
		return nil, nil, bad("Fork preview could not verify the public question envelope at the cut point")
	default:
		if err := info.compareTaskProposals(ctx, workDir, work, offer, ruleSource); err != nil {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			return nil, nil, bad("Fork preview could not verify the original question, submission, or review record in the selected work ledger")
		}
	}
	if len(info.Matches) == 0 {
		info.Lines = append(info.Lines, "There is no verifiable proposal using the same method in this ledger at this point; this does not mean no one proposed one.")
	}
	if err := localSameBook(dir, original); err != nil {
		return nil, nil, bad("The source history changed during fork preview; select it again")
	}
	return cut.After, info, nil
}

func (info *LocalTaskProposalComparison) compareTaskProposals(ctx context.Context, workDir string, work oh.Snapshot, offer ResidentOffer, ruleSource []byte) error {
	matches, _, err := matchTaskCorrespondence(ctx, workDir, work, offer)
	if err != nil || len(matches) == 0 {
		return err
	}
	archive, err := resident.Open(workDir)
	if err != nil {
		return err
	}
	for _, question := range matches {
		for _, submission := range question.Submissions {
			then, ok := work.RowAt(submission.SubmissionStep, question.Task)
			if !ok || then.Ticket != submission.Submission || then.Submission == nil {
				return errors.New("missing historical proposal submission")
			}
			detail, err := archive.DetailAt(ctx, work, then, submission.SubmissionStep)
			if err != nil {
				return err
			}
			if detail.QuestionRef != question.QuestionRef || detail.Submission == nil || detail.Contract != "" {
				return errors.New("historical proposal does not match its original submission")
			}
			switch err := checkResidentForkBody([]byte(detail.Body), ruleSource); {
			case errors.Is(err, noResidentForkBody), errors.Is(err, noResidentForkRule):
				continue
			case err != nil:
				return err
			}
			info.appendTaskProposal(question, submission, then.Submission.By)
		}
	}
	return nil
}

func (info *LocalTaskProposalComparison) appendTaskProposal(question resident.OriginalMatch, submission resident.OriginalSubmission, by oh.Actor) {
	proposal := LocalTaskProposalMatch{
		QuestionStep: question.QuestionStep, QuestionStatus: question.Status,
		Submission: submission.Submission, SubmissionStep: submission.SubmissionStep, SameSubmission: submission.SameSubmission,
		ReportedSubmitter: forkReportedActor(by), Reviews: make([]LocalTaskProposalReview, 0, len(submission.Reviews)),
	}
	current := "not the current submission"
	if proposal.SameSubmission {
		current = "current submission"
	}
	line := fmt.Sprintf("Work-ledger entry %d opened a question; current question status: %s; submission at entry %d, ticket %s (%s).",
		proposal.QuestionStep, taskCorrespondenceStatus(proposal.QuestionStatus),
		proposal.SubmissionStep, proposal.Submission, current)
	if actor := proposal.ReportedSubmitter; actor != nil {
		line += fmt.Sprintf(" Recorded submitting seat %q (%q); this does not prove the person's actual identity.", actor.Name, actor.Family)
	}
	info.Lines = append(info.Lines, line)
	if len(submission.Reviews) == 0 {
		info.Lines = append(info.Lines, "No review record for this submission has been seen.")
	}
	for _, review := range submission.Reviews {
		proposal.Reviews = append(proposal.Reviews, LocalTaskProposalReview{Step: review.Step, Approved: review.Approved, Status: review.Status})
		info.Lines = append(info.Lines, fmt.Sprintf("At entry %d, this submission was recorded as %s (status at the time: %s).",
			review.Step, taskCorrespondenceVerdict(review.Approved, review.Status), taskCorrespondenceStatus(review.Status)))
	}
	info.Matches = append(info.Matches, proposal)
}
