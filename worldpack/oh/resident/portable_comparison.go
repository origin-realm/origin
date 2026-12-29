package resident

import "github.com/origin-realm/origin/worldpack/oh"

// PortableReviewComparison contains only bounded changes to the two answers.
// A same-answer comparison still has two independent filings and verdicts,
// looked up by these tickets in PortableReviewTask.Filings.
type PortableReviewComparison struct {
	PreviousTicket, CurrentTicket oh.Ref
	Same, Truncated               bool
	Changes                       []ResidentDiffChange
}

// The audit already retains the latest body in Detail. Keep only the rolling
// previous body while checking this one task, then detach the bounded changes.
type portableDiffCapture struct {
	filings      residentDiffRecords
	previousBody string
}

func (c *portableDiffCapture) filed(task string, record oh.Record, supersededBody string) {
	c.filings.add(task, record)
	c.previousBody = supersededBody
}

func (c *portableDiffCapture) comparison(s oh.Snapshot, detail Detail) *PortableReviewComparison {
	previous, current, err := c.filings.bind(s, detail)
	if err != nil || previous.Step == 0 || detail.Submission == nil {
		return nil
	}
	before, ok := portableAnswer(c.previousBody)
	if !ok {
		return nil
	}
	after, ok := portableAnswer(detail.Body)
	if !ok {
		return nil
	}
	budget := residentDiffMaxWork
	difference := compareResidentText(before, after, true, &budget)
	return &PortableReviewComparison{
		PreviousTicket: previous.Row.Ticket, CurrentTicket: current.Row.Ticket,
		Same: difference.Same, Truncated: difference.Truncated, Changes: difference.Changes,
	}
}
