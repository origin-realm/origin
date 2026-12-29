package resident

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

// ParentEvidence names the original records for one read-only upstream.
type ParentEvidence struct {
	Root        string `json:"root"`
	QuestionRef oh.Ref `json:"questionRef"`
	ReviewRef   oh.Ref `json:"reviewRef,omitempty"`
}

type inheritedProof struct {
	detail Detail
	origin ParentEvidence
	use    oh.Use
}

func (p inheritedProof) link() UpstreamLink {
	return UpstreamLink{Use: p.use, Body: p.detail.Submission.Body, Parent: &p.origin,
		Take: fmt.Sprintf("resident extract --id %q --kind parent-body --ref %s --out <new-file>", p.use.Task, p.detail.Submission.Body)}
}

// parentOriginal opens only the recorded original, never earlier answers.
func (a Archive) parentOriginal(ctx context.Context, parent oh.Snapshot, row oh.Row) (Detail, error) {
	d := Detail{Task: row}
	q := questionRecord(parent, row.Task)
	if q.Entry.Question == nil || !ordinaryMaterialQuestion(row.Question) ||
		oh.Digest(row.Question) != oh.Digest(*q.Entry.Question) {
		return d, errors.New("The parent ledger does not contain the same original ordinary material question")
	}
	contract, err := QuestionContract(row.Question)
	if err != nil || oh.Ref(row.Question.Check[1]) != row.Question.Material {
		return d, errors.New("The original parent question does not match the original material's fingerprint")
	}
	raw, err := a.Raw(ctx, row.Question.Material)
	if err != nil {
		return d, err
	}
	if err := validateMaterialOriginal(raw, contract); err != nil {
		return d, err
	}
	d.QuestionRef, d.OriginalRef, d.Original, d.Contract = q.Ref, row.Question.Material, string(raw), contract
	return d, nil
}

// checkedParentProof opens only the active passed submission and its own
// packet, receipt and stdout. The parent journal has already been replayed.
func (a Archive) checkedParentProof(ctx context.Context, parent oh.Snapshot, row oh.Row) (inheritedProof, error) {
	const broken = "Could not verify the original claim ticket, submission ticket, or verdict for a verified parent prerequisite"
	if row.Status != oh.Passed || row.Submission == nil || row.Ticket == "" {
		return inheritedProof{}, errors.New(broken)
	}
	d, err := a.parentOriginal(ctx, parent, row)
	if err != nil {
		return inheritedProof{}, err
	}
	var sub, review oh.Record
	for _, record := range parent.Log {
		e := record.Entry
		if record.Rejection != "" || e.Task != row.Task {
			continue
		}
		if e.Submission != nil && rules.SubmissionTicket(record.Step, d.QuestionRef, record.Ref) == row.Ticket {
			sub = record
		}
		if e.Verification != nil && e.Verification.Submission == row.Ticket {
			review = record
		}
	}
	if sub.Entry.Submission == nil || review.Entry.Verification == nil || review.Step <= sub.Step ||
		*sub.Entry.Submission != *row.Submission || !review.Entry.Verification.Approved ||
		review.Entry.Verification.By != row.Reviewer {
		return inheritedProof{}, errors.New(broken)
	}
	before, ok := parent.RowAt(sub.Step-1, row.Task)
	if !ok || before.Claim == nil || before.ClaimRef != sub.Entry.Submission.Claim {
		return inheritedProof{}, errors.New(broken)
	}
	d.Packet, err = a.packet(ctx, d, before.Claim.Packet)
	if err != nil {
		return inheritedProof{}, err
	}
	if d.Packet.PriorSubmission != before.Ticket || d.Packet.PriorReceipt != priorExternalReceipt(parent, before, sub.Step) {
		return inheritedProof{}, errors.New(broken)
	}
	d.Submission, d.Body, err = a.submission(ctx, d, sub, before.Claim.Packet)
	if err != nil {
		return inheritedProof{}, err
	}
	d.Receipt, d.Stdout, err = a.receipt(ctx, row.Task, row.Ticket, row.Submission.CheckInput, d.Contract, review.Entry.Verification)
	if err != nil {
		return inheritedProof{}, err
	}
	d.ReceiptRef = review.Entry.Verification.After.Predicate.Output
	p := inheritedProof{detail: d, origin: ParentEvidence{Root: parent.Digest, QuestionRef: d.QuestionRef, ReviewRef: review.Ref},
		use: oh.Use{Task: row.Task, Submission: row.Ticket, Tree: row.Submission.Tree, CheckInput: row.Submission.CheckInput}}
	return p, nil
}

func priorExternalReceipt(s oh.Snapshot, before oh.Row, step int) oh.Ref {
	if before.Ticket != "" {
		for n := step - 2; n >= 0; n-- {
			record := s.Log[n]
			if record.Rejection == "" && record.Entry.Task == before.Task {
				if v := record.Entry.Verification; v != nil && v.Submission == before.Ticket && v.After != nil {
					return v.After.Predicate.Output
				}
			}
		}
	}
	return ""
}
