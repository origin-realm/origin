package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const (
	amendmentKind       = "oh-material-amendment/v1"
	amendmentReviewKind = "oh-material-amendment-review/v1"
	AmendmentBoundary   = "This notice follows the exact submission tickets used in bodies filed in this ledger. It does not imply that anyone has read or knows about it. The original question, body, verdict, and tickets are unchanged. Adoption records approval by a different seat and family, not identity verification."
)

type AmendmentIntent string

const (
	AmendmentChange AmendmentIntent = "change"
	AmendmentKeep   AmendmentIntent = "keep"
)

// AmendmentRequest files one ordinary material question. Without a Basis it
// asks for a correction. With a Basis it asks to change or retain a dependent
// body's content in view of that already adopted correction.
type AmendmentRequest struct {
	ID, Target, Basis, Words string
	Intent                   AmendmentIntent
	Original                 []byte // Optional additional verbatim source text.
}

// AmendmentRef identifies one exact, independently checkable material version.
// Verification is absent if the target has been filed but not yet reviewed.
type AmendmentRef struct {
	Task             string `json:"task"`
	SubmissionRef    oh.Ref `json:"submissionRef"`
	BodySHA256       oh.Ref `json:"bodySha256"`
	OriginalSHA256   oh.Ref `json:"originalSha256"`
	VerificationRef  oh.Ref `json:"verificationRef,omitempty"`
	VerificationStep int    `json:"verificationStep,omitempty"`
	TakeBody         string `json:"takeBody"`
}

type AmendmentReview struct {
	Task   string          `json:"task"`
	Intent AmendmentIntent `json:"intent"`
	Status oh.Status       `json:"status"`
}

type AmendmentNotice struct {
	Target       AmendmentRef      `json:"target"`
	Previous     AmendmentRef      `json:"previous"`
	Basis        AmendmentRef      `json:"basis"` // Empty when there is no unambiguous replacement.
	Conflicts    []AmendmentRef    `json:"conflicts,omitempty"`
	ConflictOnly bool              `json:"conflictOnly,omitempty"`
	Reviews      []AmendmentReview `json:"reviews,omitempty"`
}

type amendmentPin struct {
	Task            string `json:"task"`
	SubmissionRef   oh.Ref `json:"submissionRef"`
	BodySHA256      oh.Ref `json:"bodySha256"`
	VerificationRef oh.Ref `json:"verificationRef"`
}

func (r AmendmentRef) pin() amendmentPin {
	return amendmentPin{r.Task, r.SubmissionRef, r.BodySHA256, r.VerificationRef}
}

type amendmentOriginal struct {
	Kind     string          `json:"kind"`
	Words    string          `json:"words"`
	Target   amendmentPin    `json:"target"`
	Basis    *amendmentPin   `json:"basis,omitempty"`
	Intent   AmendmentIntent `json:"intent,omitempty"`
	Original string          `json:"original,omitempty"`
}

func (m amendmentOriginal) needs() []string {
	if m.Basis == nil {
		return []string{m.Target.Task}
	}
	return []string{m.Target.Task, m.Basis.Task}
}

// FileAmendment creates a question only; the normal claim, submit and review
// path must still admit it. It never writes against a newer volume head.
func FileAmendment(ctx context.Context, dir string, base oh.Snapshot, req AmendmentRequest) (oh.Snapshot, error) {
	if strings.TrimSpace(req.Words) == "" || !utf8.ValidString(req.Words) || !utf8.Valid(req.Original) {
		return base, errors.New("Provide the exact wording in UTF-8 and the original material")
	}
	if req.Basis == "" && req.Intent != "" || req.Basis != "" && !validAmendmentIntent(req.Intent) {
		return base, errors.New("Do not specify a review basis or disposition for a correction. For a re-review, give the basis and set the disposition to change or keep")
	}
	if err := rejectHost(dir); err != nil {
		return base, err
	}
	ledger := oh.NewLedger(dir)
	if _, err := materialIntakeBase(dir, ledger, &base); err != nil {
		return base, err
	}
	// Read authoritative records rather than relying on the caller's
	// exported copy of Log; same-head checks do not hash that copy.
	current, err := ledger.Open()
	if err != nil {
		return base, err
	}
	if !sameMaterialHead(base, current) {
		return base, ErrFileMaterialStale
	}
	base = current
	if err := CheckMaterialVolume(dir, base); err != nil {
		return base, err
	}
	archive, err := Open(dir)
	if err != nil {
		return base, err
	}
	p, err := archive.amendmentProjection(ctx, base)
	if err != nil {
		return base, err
	}
	target := p.versions[req.Target]
	targetRef, ok := p.approved(target, len(base.Log))
	if !ok {
		return base, errors.New("A correction or review must target the current submission for an ordinary material question in this ledger that a different family has verified")
	}
	original := amendmentOriginal{Kind: amendmentKind, Words: req.Words, Target: targetRef.pin(), Original: string(req.Original)}
	if req.Basis != "" {
		basis := p.versions[req.Basis]
		basisRef, ok := p.approved(basis, len(base.Log))
		if !ok || p.reviewPrevious(target, basis, len(base.Log)) == nil {
			return base, errors.New("This ticket has no matching, uncontested current correction to review; an unrelated, retained, or superseded branch will not be substituted")
		}
		pin := basisRef.pin()
		original.Kind, original.Basis, original.Intent = amendmentReviewKind, &pin, req.Intent
	}
	raw, err := json.Marshal(original)
	if err != nil {
		return base, err
	}
	q := MaterialQuestion{ID: req.ID, Words: req.Words, Original: raw, Needs: original.needs()}
	return fileCheckedMaterialQuestion(ctx, ledger, q, nil, nil, &base, materialIntakePolicy{})
}

// CheckAmendmentBody guards submit and approve, never historical replay.
// Detail must come from this same snapshot and exact live claim or filing.
func (a Archive) CheckAmendmentBody(ctx context.Context, s oh.Snapshot, detail Detail, body []byte) error {
	q := detail.Task.Question
	if !OnlyMaterial(q) || q.Material == "" || q.MaterialChecker != "" || len(q.Check) != 2 {
		return nil
	}
	m, ok := readAmendmentOriginal([]byte(detail.Original), q)
	if !ok {
		return nil
	}
	p, err := a.amendmentProjection(ctx, s)
	if err != nil {
		return err
	}
	v := p.versions[detail.Task.Task]
	if v == nil || v.question.Ref != detail.QuestionRef {
		return errors.New("The correction or review does not belong to this verified original question in the same ledger")
	}
	_, old, uses := p.markerBindings(m, v.question.Step-1)
	if uses == nil || !slices.Equal(detail.Uses(), uses) {
		return errors.New("The correction or review does not bind the exact submission and review tickets identified by the original in this ledger")
	}
	if !p.reviewStillCurrent(m, len(s.Log)) {
		return errors.New("The review target or basis has changed or has a competing replacement; do not submit or approve against the old ticket")
	}
	return checkAmendmentContent(m.Intent, old.BodySHA256, oh.BytesDigest(body))
}

func checkAmendmentContent(intent AmendmentIntent, previous, proposed oh.Ref) error {
	if intent == AmendmentKeep && proposed != previous {
		return errors.New("Keeping must preserve the original submission body byte for byte")
	}
	if intent != AmendmentKeep && proposed == previous {
		return errors.New("A correction or change must modify the original submission body. Select keep explicitly if the body is unchanged")
	}
	return nil
}

func validAmendmentIntent(intent AmendmentIntent) bool {
	return intent == AmendmentKeep || intent == AmendmentChange
}

func readAmendmentOriginal(raw []byte, q oh.Question) (amendmentOriginal, bool) {
	var m amendmentOriginal
	if !bytes.Contains(raw, []byte(amendmentKind)) && !bytes.Contains(raw, []byte(amendmentReviewKind)) {
		return m, false
	}
	if json.Unmarshal(raw, &m) != nil || m.Words != q.Words || strings.TrimSpace(m.Words) == "" {
		return m, false
	}
	// The file writer has one canonical format. Requiring its encoding rejects
	// duplicate or unknown fields, including in the nested exact-ticket pins.
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, raw) {
		return m, false
	}
	if len(q.Needs) == 0 || q.Needs[0] != m.Target.Task || !validAmendmentPin(m.Target) {
		return m, false
	}
	switch m.Kind {
	case amendmentKind:
		return m, len(q.Needs) == 1 && m.Basis == nil && m.Intent == ""
	case amendmentReviewKind:
		return m, len(q.Needs) == 2 && m.Basis != nil && q.Needs[1] == m.Basis.Task &&
			m.Basis.Task != m.Target.Task && validAmendmentPin(*m.Basis) && validAmendmentIntent(m.Intent)
	}
	return m, false
}

func validAmendmentPin(p amendmentPin) bool {
	return p.Task != "" && rules.ValidRef(p.SubmissionRef) && rules.ValidRef(p.BodySHA256) && rules.ValidRef(p.VerificationRef)
}

func amendmentTakeBody(task string, body oh.Ref) string {
	return fmt.Sprintf("resident extract --id %q --kind body --ref %s --out <new-file>", task, body)
}
