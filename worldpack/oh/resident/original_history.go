package resident

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

// OriginalMatch is the opening and the admitted submission history of one
// matched question. Status describes the supplied snapshot's current row.
type OriginalMatch struct {
	Task         string               `json:"task"`
	QuestionRef  oh.Ref               `json:"questionRef"`
	QuestionStep int                  `json:"questionStep"`
	Status       oh.Status            `json:"status"`
	Submissions  []OriginalSubmission `json:"submissions"`
}

type OriginalSubmission struct {
	Submission     oh.Ref           `json:"submission"`
	SubmissionStep int              `json:"submissionStep"`
	SameSubmission bool             `json:"sameSubmission"`
	Reviewed       bool             `json:"reviewed"`
	Reviews        []OriginalReview `json:"reviews"`
}

type OriginalReview struct {
	Step     int       `json:"step"`
	Ref      oh.Ref    `json:"ref"`
	Approved bool      `json:"approved"`
	Status   oh.Status `json:"status"`
}

// OriginalMatchError locates a matcher failure without echoing its details.
type OriginalMatchError struct {
	Step  int
	Cause error
}

func (e *OriginalMatchError) Error() string {
	return fmt.Sprintf("Could not verify the original filed with the question at step %d", e.Step)
}

func (e *OriginalMatchError) Unwrap() error { return e.Cause }

// ProjectOriginalHistory scans an already verified, whole-volume snapshot in
// journal order. The matcher sees each admitted opening and supplies the
// caller's matching rule. It is not an authorization check: only use this
// whole-volume projection where the caller may read the entire volume.
func ProjectOriginalHistory(ctx context.Context, s oh.Snapshot, match func(oh.Question) (bool, error)) ([]OriginalMatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.HistoricalRefusal() != "" || match == nil {
		return nil, errors.New("To project the question's filing history, use a fully verified ledger and matching rules")
	}

	type ticketIndex struct{ question, submission int }
	result := []OriginalMatch{}
	questions := make(map[string]int)
	tickets := make(map[oh.Ref]ticketIndex)
	for _, record := range s.Log {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if record.Rejection != "" {
			continue
		}
		entry := record.Entry
		if q := entry.Question; q != nil {
			matched, err := match(*q)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				return nil, &OriginalMatchError{Step: record.Step, Cause: err}
			}
			if !matched {
				continue
			}
			current, ok := s.RowAt(len(s.Log), entry.Task)
			if !ok || current.Question.Material != q.Material || !rules.ValidRef(record.Ref) {
				return nil, &OriginalMatchError{Step: record.Step}
			}
			questions[entry.Task] = len(result)
			result = append(result, OriginalMatch{
				Task: entry.Task, QuestionRef: record.Ref, QuestionStep: record.Step, Status: current.Status,
				Submissions: []OriginalSubmission{},
			})
			continue
		}

		i, matched := questions[entry.Task]
		if !matched {
			continue
		}
		item := &result[i]
		switch {
		case entry.Submission != nil:
			submission, _, err := ProjectHistorySubmission(s, record.Step)
			if err != nil {
				return nil, fmt.Errorf("Could not verify the submission ticket at step %d", record.Step)
			}
			tickets[submission.Submission] = ticketIndex{i, len(item.Submissions)}
			item.Submissions = append(item.Submissions, submission)
		case entry.Verification != nil:
			pos, ok := tickets[entry.Verification.Submission]
			if !ok || pos.question != i {
				return nil, fmt.Errorf("Could not verify the historical review of the submission ticket at step %d", record.Step)
			}
			review, _, err := ProjectHistoryReview(s, record.Step)
			if err != nil {
				return nil, fmt.Errorf("Could not verify the historical review of the submission ticket at step %d", record.Step)
			}
			submission := &item.Submissions[pos.submission]
			submission.Reviews = append(submission.Reviews, review)
			submission.Reviewed = len(submission.Reviews) > 0
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// ProjectHistorySubmission takes the admitted record from the supplied
// snapshot, matches its actual ticket at that step, and returns the current row.
func ProjectHistorySubmission(s oh.Snapshot, step int) (OriginalSubmission, oh.Row, error) {
	record, valid := originalHistoryRecordAt(s, step)
	entry := record.Entry
	then, ok := s.RowAt(step, entry.Task)
	current, present := s.RowAt(len(s.Log), entry.Task)
	if !valid || entry.Submission == nil || !ok || !rules.ValidRef(then.Ticket) ||
		then.Submission == nil || *then.Submission != *entry.Submission || then.Status != oh.Pending ||
		!present || s.PrefixDigest(step) == "" || s.Digest == "" {
		return OriginalSubmission{}, oh.Row{}, errors.New("This submission ticket lacks a verifiable submission record or ledger head")
	}
	return OriginalSubmission{
		Submission: then.Ticket, SubmissionStep: step, SameSubmission: current.Ticket == then.Ticket,
		Reviews: []OriginalReview{},
	}, current, nil
}

// ProjectHistoryReview uses the admitted record and row at the supplied step,
// never an external record or today's row, for the original review status.
func ProjectHistoryReview(s oh.Snapshot, step int) (OriginalReview, oh.Row, error) {
	record, valid := originalHistoryRecordAt(s, step)
	v := record.Entry.Verification
	after, ok := s.RowAt(step, record.Entry.Task)
	if !valid || v == nil || !ok || after.Ticket != v.Submission || after.Reviewer != v.By ||
		s.PrefixDigest(step) == "" || (after.Status != oh.Passed && after.Status != oh.Failed) ||
		!v.Approved && after.Status == oh.Passed {
		return OriginalReview{}, oh.Row{}, errors.New("Could not verify this ticket's historical review record or its status at the time")
	}
	return OriginalReview{Step: step, Ref: record.Ref, Approved: v.Approved, Status: after.Status}, after, nil
}

func originalHistoryRecordAt(s oh.Snapshot, step int) (oh.Record, bool) {
	if step < 1 || step > len(s.Log) {
		return oh.Record{}, false
	}
	record := s.Log[step-1]
	return record, record.Step == step && record.Rejection == ""
}
