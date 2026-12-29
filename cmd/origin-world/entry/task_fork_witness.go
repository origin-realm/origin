package entry

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

// LocalTaskForkWitness dates same-law records on the work book's clock. The
// fork's verified source, not this comparison, identifies the grounds for it.
type LocalTaskForkWitness struct {
	Parent                string                     `json:"parent"`
	At                    int                        `json:"at"`
	ForkPosition          int                        `json:"forkPosition"`
	WorkCutoff            int                        `json:"workCutoff"`
	RecordedWorkDigest    string                     `json:"recordedWorkDigest"`
	RecordedQuestion      oh.Ref                     `json:"recordedQuestion"`
	RecordedSubmission    oh.Ref                     `json:"recordedSubmission"`
	RecordedReview        oh.Ref                     `json:"recordedReview"`
	SideRecordsUnverified bool                       `json:"sideRecordsUnverified,omitempty"`
	Lines                 []string                   `json:"lines"`
	Through               []LocalTaskForkWitnessFact `json:"through"`
	Later                 []LocalTaskForkWitnessFact `json:"later"`
}

type LocalTaskForkWitnessFact struct {
	Step               int                         `json:"step"`
	QuestionStep       int                         `json:"questionStep"`
	SubmissionStep     int                         `json:"submissionStep"`
	Submission         oh.Ref                      `json:"submission"`
	RecordedSubmission bool                        `json:"recordedSubmission,omitempty"`
	Review             *LocalTaskForkWitnessReview `json:"review,omitempty"`
}

type LocalTaskForkWitnessReview struct {
	Ref          oh.Ref               `json:"ref"`
	Status       oh.Status            `json:"status"`
	Approved     bool                 `json:"approved"`
	Recorded     bool                 `json:"recorded,omitempty"`
	ReportedNote *LocalTaskReviewNote `json:"reportedNote,omitempty"`
}

func taskForkWitness(ctx context.Context, workDir string, work oh.Snapshot, offer ResidentOffer, selected []byte, source residentForkReview) *LocalTaskForkWitness {
	var comparison LocalTaskProposalComparison
	var witness *LocalTaskForkWitness
	if err := comparison.compareTaskProposals(ctx, workDir, work, offer, selected); err == nil {
		witness = projectTaskForkWitness(work, source, comparison.Matches)
	}
	return finishTaskForkWitness(source, witness)
}

func finishTaskForkWitness(source residentForkReview, witness *LocalTaskForkWitness) *LocalTaskForkWitness {
	if witness == nil {
		witness = &LocalTaskForkWitness{WorkCutoff: source.workCutoff, SideRecordsUnverified: true}
	}
	witness.RecordedWorkDigest = source.ref.WorkDigest
	witness.RecordedQuestion = source.ref.QuestionRef
	witness.RecordedSubmission = source.ref.Submission
	witness.RecordedReview = source.ref.ReviewRef
	return witness
}

// Restore the review refs from the same snapshot and compare the exact three
// recorded refs. Any ambiguity discards the comparison, not the original match.
func projectTaskForkWitness(work oh.Snapshot, source residentForkReview, matches []LocalTaskProposalMatch) *LocalTaskForkWitness {
	cutoff := source.workCutoff
	if cutoff < 1 || work.PrefixDigest(cutoff) != source.ref.WorkDigest || source.reviewStep > cutoff {
		return nil
	}
	result := &LocalTaskForkWitness{WorkCutoff: cutoff, Through: []LocalTaskForkWitnessFact{}, Later: []LocalTaskForkWitnessFact{}}
	var foundReview bool
	for _, match := range matches {
		if match.QuestionStep < 1 || match.QuestionStep > len(work.Log) || match.SubmissionStep <= match.QuestionStep {
			return nil
		}
		question := work.Log[match.QuestionStep-1]
		submission, row, err := resident.ProjectHistorySubmission(work, match.SubmissionStep)
		if err != nil || question.Step != match.QuestionStep || question.Rejection != "" || question.Entry.Question == nil ||
			question.Entry.Task != row.Task || submission.Submission != match.Submission {
			return nil
		}
		recorded := question.Ref == source.ref.QuestionRef && match.Submission == source.ref.Submission
		if recorded && (match.SubmissionStep != source.submissionStep || match.SubmissionStep > cutoff) {
			return nil
		}
		fact := LocalTaskForkWitnessFact{Step: match.SubmissionStep, QuestionStep: match.QuestionStep,
			SubmissionStep: match.SubmissionStep, Submission: match.Submission, RecordedSubmission: recorded}
		result.append(fact)
		for _, shown := range match.Reviews {
			review, then, err := resident.ProjectHistoryReview(work, shown.Step)
			if err != nil || shown.Step <= match.SubmissionStep || then.Task != row.Task || then.Ticket != match.Submission ||
				shown.Approved != review.Approved || shown.Status != review.Status {
				return nil
			}
			used := review.Ref == source.ref.ReviewRef
			if used && (foundReview || !recorded || review.Step != source.reviewStep || !review.Approved || review.Status != oh.Passed) {
				return nil
			}
			foundReview = foundReview || used
			fact.Step, fact.Review = review.Step, &LocalTaskForkWitnessReview{Ref: review.Ref, Status: review.Status,
				Approved: review.Approved, Recorded: used}
			if note := taskCorrespondenceNote(work, row.Task, match.Submission, review); note != (LocalTaskReviewNote{}) {
				fact.Review.ReportedNote = &note
			}
			result.append(fact)
		}
	}
	if !foundReview {
		return nil
	}
	for _, group := range [][]LocalTaskForkWitnessFact{result.Through, result.Later} {
		slices.SortFunc(group, func(a, b LocalTaskForkWitnessFact) int { return cmp.Compare(a.Step, b.Step) })
		for i := 1; i < len(group); i++ {
			if group[i-1].Step == group[i].Step {
				return nil
			}
		}
	}
	return result
}

func (w *LocalTaskForkWitness) append(fact LocalTaskForkWitnessFact) {
	if fact.Step <= w.WorkCutoff {
		w.Through = append(w.Through, fact)
	} else {
		w.Later = append(w.Later, fact)
	}
}

func (w *LocalTaskForkWitness) lines() []string {
	if w.SideRecordsUnverified {
		return []string{"Side materials were not checked; this cannot determine whether there were other proposals using the same method."}
	}
	lines := []string{fmt.Sprintf("At the time, the recorded work ledger ended at entry %d; “later” below means entries after entry %d in this ledger, and does not imply when the world received them.", w.WorkCutoff, w.WorkCutoff), fmt.Sprintf("Compared with source history %s at step %d; same-method records through that entry:", w.Parent, w.At)}
	for _, fact := range w.Through {
		lines = append(lines, fact.line(false))
	}
	if len(w.Later) == 0 {
		return append(lines, "Later: no further same-method submissions or review records appear in this ledger.")
	}
	lines = append(lines, "Later same-method records:")
	for _, fact := range w.Later {
		lines = append(lines, fact.line(true))
	}
	return lines
}

func (fact LocalTaskForkWitnessFact) line(later bool) string {
	review := fact.Review
	if review == nil {
		if later {
			return fmt.Sprintf("Entry %d contains a separate submission using the same method (question opened at entry %d).", fact.Step, fact.QuestionStep)
		}
		if fact.RecordedSubmission {
			return fmt.Sprintf("Submission at entry %d (question opened at entry %d) is the submission referenced by the fork record.", fact.Step, fact.QuestionStep)
		}
		return fmt.Sprintf("Submission at entry %d (question opened at entry %d) uses the same method but is not the submission referenced by the fork record.", fact.Step, fact.QuestionStep)
	}
	line := fmt.Sprintf("At review entry %d, the submission from entry %d was recorded as %s.", fact.Step, fact.SubmissionStep,
		taskCorrespondenceVerdict(review.Approved, review.Status))
	if review.Recorded {
		line += " This branch was created from this submission's passing review."
	}
	if review.ReportedNote != nil {
		line += review.ReportedNote.line()
	}
	return line
}
