package resident

import (
	"fmt"
	"reflect"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

// A diff starts from a current filing, not from an expired ticket, a returned
// claim, or a claim that has not filed yet.
func residentDiffEligible(row oh.Row) bool {
	if row.Claim != nil || row.ClaimRef != "" || row.Submission == nil || row.Ticket == "" {
		return false
	}
	return row.Status == oh.Pending || row.Status == oh.Failed || row.Status == oh.Passed
}

type residentDiffRecords struct {
	previous, current oh.Record
}

// Add an admitted filing into the latest pair regardless of walk direction.
// The CLI walks backwards; the book's material check visits them in order.
func (p *residentDiffRecords) add(task string, record oh.Record) {
	if record.Entry.Task != task || record.Rejection != "" || record.Entry.Submission == nil {
		return
	}
	switch {
	case record.Step > p.current.Step:
		p.previous, p.current = p.current, record
	case record.Step < p.current.Step && record.Step > p.previous.Step:
		p.previous = record
	}
}

type ResidentDiffFiling struct {
	Step int
	Row  oh.Row
}

// ResidentDiffSubmissions selects the exact neighboring filings for an already
// verified detail. A zero previous step means there is no eligible pair.
func ResidentDiffSubmissions(s oh.Snapshot, detail Detail) (previous, current ResidentDiffFiling, err error) {
	if !residentDiffEligible(detail.Task) || detail.Submission == nil {
		return previous, current, nil
	}
	var pair residentDiffRecords
	for i := len(s.Log) - 1; i >= 0 && pair.previous.Step == 0; i-- {
		pair.add(detail.Task.Task, s.Log[i])
	}
	return pair.bind(s, detail)
}

func (p residentDiffRecords) bind(s oh.Snapshot, detail Detail) (previous, current ResidentDiffFiling, err error) {
	if p.previous.Step == 0 {
		return previous, current, nil
	}
	current, err = bindResidentDiffSubmission(s, detail, p.current)
	if err != nil {
		return previous, current, err
	}
	if current.Row.Ticket != detail.Task.Ticket {
		return previous, current, fmt.Errorf("The current submission ticket for question %q does not match step %d", detail.Task.Task, current.Step)
	}
	previous, err = bindResidentDiffSubmission(s, detail, p.previous)
	return previous, current, err
}

func bindResidentDiffSubmission(s oh.Snapshot, detail Detail, record oh.Record) (ResidentDiffFiling, error) {
	task := detail.Task.Task
	row, ok := s.RowAt(record.Step, task)
	ticket := rules.SubmissionTicket(record.Step, detail.QuestionRef, record.Ref)
	if !ok || row.Ticket != ticket || row.Submission == nil || *row.Submission != *record.Entry.Submission {
		return ResidentDiffFiling{}, fmt.Errorf("Could not verify the submission ticket for question %q at step %d", task, record.Step)
	}
	return ResidentDiffFiling{Step: record.Step, Row: row}, nil
}

// LatestResidentDiffVerdict accepts only the verdict on the selected ticket
// within the caller's filing window. A zero step means no verdict there.
func LatestResidentDiffVerdict(s oh.Snapshot, records []oh.Record, submitted oh.Row) (PortableReviewVerdict, error) {
	for i := len(records) - 1; i >= 0; i-- {
		record := records[i]
		if verdictOnFiling(record, submitted.Task, submitted.Ticket) {
			return bindResidentDiffVerdict(s, record, submitted.Task, submitted.Ticket)
		}
	}
	return PortableReviewVerdict{}, nil
}

func verdictOnFiling(record oh.Record, task string, ticket oh.Ref) bool {
	v := record.Entry.Verification
	return record.Rejection == "" && record.Entry.Task == task && v != nil && v.Submission == ticket
}

// Adoption is a reducer fact at the verdict step, not the approval word or
// the task's present status. A native verdict's exact receipt is its record.
func bindResidentDiffVerdict(s oh.Snapshot, record oh.Record, task string, ticket oh.Ref) (PortableReviewVerdict, error) {
	v := record.Entry.Verification
	review, row, err := ProjectHistoryReview(s, record.Step)
	// A filing window can contain a detached record. Its receipt and words
	// must come from the same admitted entry as the journal decision.
	if err != nil || review.Ref != record.Ref || row.Task != task || row.Ticket != ticket ||
		v == nil || v.After == nil || !reflect.DeepEqual(record.Entry, s.Log[review.Step-1].Entry) {
		return PortableReviewVerdict{}, fmt.Errorf("Could not verify the verdict or acceptance status for question %q at step %d", task, record.Step)
	}
	native := row.Question.MaterialChecker != ""
	receipt := v.After.Predicate.Output
	if native {
		receipt = review.Ref
	}
	return PortableReviewVerdict{
		Step: review.Step, Status: review.Status, Ref: review.Ref, ReceiptRef: receipt,
		Exit: v.After.Predicate.ExitCode, Reason: v.Reason, ReviewerApproved: review.Approved,
		NativeProofPresent: native && v.Proof != nil,
	}, nil
}
