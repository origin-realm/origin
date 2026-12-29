package resident

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

// PortableReviewBook is detached, in-memory display data from one verified
// local head. It contains neither an archive handle nor any parent body.
type PortableReviewBook struct {
	Digest string
	Steps  int
	Tasks  []PortableReviewTask
}

type PortableReviewTask struct {
	ID, Question             string
	Status                   oh.Status
	Because                  string
	Claimed                  bool
	Original                 string
	QuestionRef, OriginalRef oh.Ref
	Ticket, BodyRef          oh.Ref
	VerdictOutputRef         oh.Ref
	EvidenceEligible         bool // ordinary attachment question in a standalone local book
	Body, VerdictOutput      string
	Contract, NativeChecker  string
	EvidenceBoundary         string
	Filings                  []PortableReviewFiling // oldest first; no old body text
	Comparison               *PortableReviewComparison
	Returns                  []PortableReviewReturn // admitted returns, oldest first
	Upstream                 []PortableReviewUpstream
	Parent                   *ParentEvidence
}

type PortableReviewFiling struct {
	Step    int
	Ticket  oh.Ref
	Input   oh.Ref
	Verdict *PortableReviewVerdict
}

type PortableReviewVerdict struct {
	PrefixDigest       string `json:"-"` // verified journal prefix at Step; empty means not addressable
	Step               int
	Status             oh.Status // reducer status at the time of the review
	Ref, ReceiptRef    oh.Ref
	Exit               int
	Reason             string
	ReviewerApproved   bool
	NativeProofPresent bool
}

type PortableReviewReturn struct {
	Step      int
	Ref       oh.Ref
	Reason    string
	DraftNote bool // note on an unfiled draft, not a submission or verdict
}

type PortableReviewUpstream struct {
	ID                     string
	Ticket, Input, BodyRef oh.Ref
	Parent                 *ParentEvidence
}

// CurrentVerdict never borrows an earlier ticket's verdict, or treats a
// verdict on an expired or returned ticket as the current decision.
func (t PortableReviewTask) CurrentVerdict() (PortableReviewVerdict, bool) {
	if (t.Status == oh.Passed || t.Status == oh.Failed) && len(t.Filings) != 0 {
		latest := t.Filings[len(t.Filings)-1]
		if latest.Ticket == t.Ticket && latest.Verdict != nil {
			return *latest.Verdict, true
		}
	}
	return PortableReviewVerdict{}, false
}

// ReadPortableReviewBundle verifies the same head, local material and bound
// parent proof as ReadPortableMaterial. On any failure it returns no display
// data. Selection in the returned book requires no further filesystem access.
func ReadPortableReviewBundle(ctx context.Context, root string) (PortableReviewBook, error) {
	if err := ctx.Err(); err != nil {
		return PortableReviewBook{}, err
	}
	ledger, err := PortableBundleLedger(root)
	if err != nil {
		return PortableReviewBook{}, err
	}
	return ReadMaterialReview(ctx, ledger)
}

// ReadMaterialReview verifies a selected ledger and its bound parent without writing either.
func ReadMaterialReview(ctx context.Context, ledger *oh.Ledger) (PortableReviewBook, error) {
	review := portableReviewCapture{draftNotes: make(map[int]string)}
	s, err := readPortableMaterial(ctx, ledger, &materialCapture{review: &review})
	if err != nil {
		return PortableReviewBook{}, err
	}
	_ = review.collectHistory(s, false) // Keep the portable pane's existing fallback on an unbound verdict.
	if err := ctx.Err(); err != nil {
		return PortableReviewBook{}, err
	}
	return PortableReviewBook{Digest: s.Digest, Steps: len(s.Log), Tasks: review.tasks}, nil
}

var errMaterialVerdictProjection = errors.New("Could not verify this question's original verdict against the specified ledger step")

// ProjectMaterialVerdictsAt projects one already audited Detail. The prefix
// limits the projection, not the caller's existing archive read permission.
func ProjectMaterialVerdictsAt(s oh.Snapshot, detail Detail, step int, prefix string) (PortableReviewTask, error) {
	if _, continued := s.Continuation(); continued || s.HistoricalRefusal() != "" || detail.Parent != nil ||
		!OnlyMaterial(detail.Task.Question) || detail.Task.Question.Material == "" || prefix == "" || s.PrefixDigest(step) != prefix {
		return PortableReviewTask{}, errMaterialVerdictProjection
	}
	anchor := s.Log[step-1]
	if anchor.Step != step || anchor.Rejection != "" || anchor.Entry.Task != detail.Task.Task || anchor.Entry.Verification == nil {
		return PortableReviewTask{}, errMaterialVerdictProjection
	}
	s.Log = s.Log[:step]
	capture := portableReviewCapture{tasks: []PortableReviewTask{{ID: detail.Task.Task}}}
	if err := capture.collectHistory(s, true); err != nil {
		return PortableReviewTask{}, err
	}
	task := capture.tasks[0]
	if len(task.Filings) == 0 {
		return PortableReviewTask{}, errMaterialVerdictProjection
	}
	last := task.Filings[len(task.Filings)-1].Verdict
	if last == nil || last.Step != step {
		return PortableReviewTask{}, errMaterialVerdictProjection
	}
	return task, nil
}

// EvidenceQuestion is the question-level requirement for ordinary material attachments.
func EvidenceQuestion(q oh.Question, original string) bool {
	if q.Kind != oh.Research || !OnlyMaterial(q) || q.Material == "" || q.MaterialChecker != "" {
		return false
	}
	contract, err := QuestionContract(q)
	if err != nil || contract != "" {
		return false
	}
	// The existing reserved original kinds are not ordinary research
	// submissions, even if their rows carry no fixed checker.
	var marker struct{ Kind string }
	_ = json.Unmarshal([]byte(original), &marker)
	switch marker.Kind {
	case "oh-material-amendment/v1", "oh-material-amendment-review/v1", "oh-review-question/v1":
		return false
	}
	return true
}

type portableReviewCapture struct {
	tasks      []PortableReviewTask
	draftNotes map[int]string
	continued  bool
}

func (c *portableReviewCapture) collectDetail(d Detail) *PortableReviewTask {
	row := d.Task
	task := PortableReviewTask{
		ID: row.Task, Question: row.Question.Words, Status: row.Status, Because: row.Because, Claimed: row.ClaimRef != "",
		Original: d.Original, QuestionRef: d.QuestionRef, OriginalRef: d.OriginalRef,
		Ticket: row.Ticket, Body: d.Body, Contract: d.Contract, NativeChecker: row.Question.MaterialChecker,
		EvidenceBoundary: d.Boundary, Parent: d.Parent,
		EvidenceEligible: !c.continued && EvidenceQuestion(row.Question, d.Original),
	}
	if d.Submission != nil {
		task.BodyRef = d.Submission.Body
	}
	if row.Status == oh.Passed || row.Status == oh.Failed {
		switch {
		case d.Receipt != nil:
			task.VerdictOutput, task.VerdictOutputRef = d.Stdout, d.Receipt.Stdout
		case d.Native != nil:
			task.VerdictOutput, task.VerdictOutputRef = d.Native.Output, d.Native.OutputRef
		}
	}
	for _, link := range d.Upstream {
		task.Upstream = append(task.Upstream, PortableReviewUpstream{
			ID: link.Task, Ticket: link.Submission, Input: link.CheckInput, BodyRef: link.Body, Parent: link.Parent,
		})
	}
	c.tasks = append(c.tasks, task)
	return &c.tasks[len(c.tasks)-1]
}

// Project facts from the admitted journal, using the reducer's row at each
// step. This does not replay rules or read another archive.
func (c *portableReviewCapture) collectHistory(s oh.Snapshot, strict bool) error {
	tasks := make(map[string]*PortableReviewTask, len(c.tasks))
	for i := range c.tasks {
		tasks[c.tasks[i].ID] = &c.tasks[i]
	}
	for _, r := range s.Log {
		entry := r.Entry
		task := tasks[entry.Task]
		if r.Rejection != "" || task == nil {
			continue
		}
		switch {
		case entry.Submission != nil:
			var ticket oh.Ref
			if strict {
				filing, _, err := ProjectHistorySubmission(s, r.Step)
				if err != nil {
					return errMaterialVerdictProjection
				}
				ticket = filing.Submission
			} else {
				row, _ := s.RowAt(r.Step, task.ID)
				ticket = row.Ticket
			}
			task.Filings = append(task.Filings, PortableReviewFiling{
				Step: r.Step, Ticket: ticket, Input: entry.Submission.CheckInput,
			})
		case entry.Verification != nil:
			if err := task.collectVerdict(s, r, strict); err != nil && strict {
				return err
			}
		case !strict && entry.Waste != nil && entry.Waste.Claim != "":
			reason, draft := entry.Waste.Reason, false
			if note, ok := c.draftNotes[r.Step]; ok {
				reason, draft = note, true
				if s.BlockingWasteRef(task.ID) == r.Ref {
					task.Because = note
				}
			}
			task.Returns = append(task.Returns, PortableReviewReturn{Step: r.Step, Ref: r.Ref, Reason: reason, DraftNote: draft})
		}
	}
	for i := range c.tasks {
		c.tasks[i].checkComparisonFilings()
	}
	return nil
}

func (t *PortableReviewTask) collectVerdict(s oh.Snapshot, record oh.Record, strict bool) error {
	// The whole-book audit has already read and verified the receipt; only
	// attach its journal facts inside the window of its exact filing.
	if len(t.Filings) == 0 {
		return errMaterialVerdictProjection
	}
	filing := &t.Filings[len(t.Filings)-1]
	if !verdictOnFiling(record, t.ID, filing.Ticket) {
		return errMaterialVerdictProjection
	}
	verdict, err := bindResidentDiffVerdict(s, record, t.ID, filing.Ticket)
	if err != nil {
		t.Comparison = nil
		return err
	}
	verdict.PrefixDigest = s.PrefixDigest(record.Step)
	if strict && (filing.Verdict != nil || verdict.PrefixDigest == "" || !rules.ValidRef(verdict.ReceiptRef)) {
		return errMaterialVerdictProjection
	}
	filing.Verdict = &verdict
	return nil
}

func (t *PortableReviewTask) checkComparisonFilings() {
	comparison := t.Comparison
	if comparison == nil {
		return
	}
	if len(t.Filings) < 2 {
		t.Comparison = nil
		return
	}
	previous, current := t.Filings[len(t.Filings)-2], t.Filings[len(t.Filings)-1]
	if previous.Ticket != comparison.PreviousTicket || current.Ticket != comparison.CurrentTicket ||
		(current.Verdict != nil && current.Verdict.Status != t.Status) ||
		(current.Verdict == nil && (t.Status == oh.Passed || t.Status == oh.Failed)) {
		t.Comparison = nil
	}
}
