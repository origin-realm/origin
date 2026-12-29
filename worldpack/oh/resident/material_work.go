package resident

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type MaterialClaim struct {
	Snapshot oh.Snapshot
	Record   oh.Record
	Row      oh.Row
	Packet   *Packet
}

type MaterialSubmission struct {
	Snapshot oh.Snapshot
	Record   oh.Record
	Row      oh.Row
	BodyRef  oh.Ref
}

// MaterialWork binds ordinary material operations to a directory and an
// optional explicit continuation mount. It retains no opened snapshot.
type MaterialWork struct {
	dir, parentDir string
	mounted        *oh.Ledger
}

// NewMaterialWork uses the existing mount's parent verification session for
// continued work. An ordinary volume needs neither a parentDir nor a mount.
func NewMaterialWork(dir, parentDir string, mounted *oh.Ledger) MaterialWork {
	return MaterialWork{dir: dir, parentDir: parentDir, mounted: mounted}
}

// OrdinaryMaterialWork reports whether the snapshot contains only ordinary
// material rows. It does not authorize access or replace checking the volume.
func OrdinaryMaterialWork(s oh.Snapshot) bool {
	for _, row := range s.Rows() {
		q := row.Question
		if q.Material == "" || q.MaterialChecker != "" || !IsQuestion(q) {
			return false
		}
	}
	return true
}

// ClaimMaterial issues a claim in a mounted ordinary material volume, only
// against base. The caller supplies the human-authorized seat and model label.
func ClaimMaterial(ctx context.Context, dir string, base oh.Snapshot, by oh.Actor, model, task string) (MaterialClaim, error) {
	return MaterialWork{dir: dir}.Claim(ctx, base, by, model, task)
}

// Claim issues an ordinary material claim against the exact supplied head.
func (m MaterialWork) Claim(ctx context.Context, base oh.Snapshot, by oh.Actor, model, task string) (MaterialClaim, error) {
	if strings.TrimSpace(model) == "" {
		return MaterialClaim{}, errors.New("Report your current model version")
	}
	work, err := m.open(ctx, base, by, task)
	if err != nil {
		return MaterialClaim{}, err
	}
	if why := work.snapshot.ClaimRefusal(task, by); why != "" {
		return MaterialClaim{}, fmt.Errorf("Cannot claim the current material question: %s", why)
	}
	d, err := work.archive.Detail(ctx, work.snapshot, work.row)
	if err != nil {
		return MaterialClaim{}, err
	}
	upstream, err := work.archive.CurrentUpstream(ctx, work.snapshot, work.row)
	if err != nil {
		return MaterialClaim{}, err
	}
	ref, packet, err := work.archive.WriteClaimPacket(ctx, d, upstream, "", "")
	if err != nil {
		return MaterialClaim{}, err
	}
	claim := oh.Claim{By: by, Model: model, Packet: ref}
	updated, record, row, err := work.append(ctx, base, oh.Entry{Task: task, Claim: &claim})
	result := MaterialClaim{Snapshot: updated, Record: record, Row: row}
	if err != nil {
		return result, err
	}
	if row.ClaimRef != rules.Ticket(record.Step, record.Ref) || row.Claim == nil || *row.Claim != claim {
		return result, errors.New("Could not confirm the newly issued claim ticket")
	}
	result.Packet = packet
	return result, nil
}

// ResumeMaterial returns only the caller's live claim; it never creates a
// claim, opens a seat, or reads a newer head on the caller's behalf.
func ResumeMaterial(ctx context.Context, dir string, base oh.Snapshot, by oh.Actor, task string) (Detail, error) {
	work, err := MaterialWork{dir: dir}.open(ctx, base, by, task)
	if err != nil {
		return Detail{}, err
	}
	d, upstream, err := work.liveClaim(ctx, by, work.row.ClaimRef)
	if err != nil {
		return Detail{}, err
	}
	d.Upstream, err = work.archive.Links(ctx, work.snapshot, upstream)
	if err != nil {
		return Detail{}, err
	}
	return d, nil
}

// SubmitMaterial accepts the original UTF-8 body bytes for this exact live
// claim. It never reads a user-supplied file path or retries at a different head.
func SubmitMaterial(ctx context.Context, dir string, base oh.Snapshot, by oh.Actor, task string, claim oh.Ref, body []byte) (MaterialSubmission, error) {
	return MaterialWork{dir: dir}.Submit(ctx, base, by, task, claim, body)
}

// Submit accepts the original body for the exact supplied head and live claim.
func (m MaterialWork) Submit(ctx context.Context, base oh.Snapshot, by oh.Actor, task string, claim oh.Ref, body []byte) (MaterialSubmission, error) {
	if !utf8.Valid(body) || len(body) > maxMaterial || strings.TrimSpace(string(body)) == "" {
		return MaterialSubmission{}, errors.New("The submission body must be nonempty UTF-8 and at most 2 MiB")
	}
	work, err := m.open(ctx, base, by, task)
	if err != nil {
		return MaterialSubmission{}, err
	}
	d, upstream, err := work.liveClaim(ctx, by, claim)
	if err != nil {
		return MaterialSubmission{}, err
	}
	if err := work.archive.CheckAmendmentBody(ctx, work.snapshot, d, body); err != nil {
		return MaterialSubmission{}, err
	}
	input, bodyRef, err := work.archive.WriteSubmissionMaterials(ctx, d, upstream, body)
	if err != nil {
		return MaterialSubmission{}, err
	}
	updated, record, row, err := work.append(ctx, base, oh.Entry{Task: task, Submission: &oh.Submission{
		By: by, Scope: d.Task.Question.Material, Claim: claim, CheckInput: input,
	}})
	result := MaterialSubmission{Snapshot: updated, Record: record, Row: row}
	if err != nil {
		return result, err
	}
	if row.Status != oh.Pending || row.Ticket == "" || row.Submission == nil || row.Submission.CheckInput != input {
		return result, errors.New("Could not confirm the pending-review ticket generated by this submission")
	}
	result.BodyRef = bodyRef
	return result, nil
}

type materialWork struct {
	ledger   *oh.Ledger
	snapshot oh.Snapshot
	archive  Archive
	row      oh.Row
}

func (m MaterialWork) open(ctx context.Context, base oh.Snapshot, by oh.Actor, task string) (materialWork, error) {
	dir := m.dir
	if err := ctx.Err(); err != nil {
		return materialWork{}, err
	}
	if strings.TrimSpace(by.Name) == "" || strings.TrimSpace(by.Family) == "" {
		return materialWork{}, errors.New("Report your public seat name and family")
	}
	if err := rejectHost(dir); err != nil {
		return materialWork{}, err
	}
	_, continued := base.Continuation()
	var ledger *oh.Ledger
	switch {
	case m.parentDir != "" || m.mounted != nil:
		var err error
		ledger, err = m.mounted.BindMaterialContinuation(dir, m.parentDir, base)
		if err != nil {
			return materialWork{}, err
		}
	case continued:
		ledger = oh.NewMaterialWorkContinuationLedger(dir, base)
	default:
		ledger = oh.NewLedger(dir)
	}
	// A zero-entry append validates the snapshot's directory without writing.
	// For a continuation it also reopens the ledger and verifies its parent.
	current, err := ledger.Append(base)
	if err != nil {
		return materialWork{}, errors.Join(oh.ErrLedgerChanged, err)
	}
	if !continued {
		// An ordinary zero-entry append returns the caller's snapshot, whose
		// exported records can change without changing its digest.
		current, err = ledger.Open()
		if err != nil {
			return materialWork{}, err
		}
	}
	if !sameMaterialHead(base, current) {
		return materialWork{}, oh.ErrLedgerChanged
	}
	if !OrdinaryMaterialWork(current) {
		return materialWork{}, errors.New("This entry point is for ordinary material within the same ledger; it does not accept Git or native verification volumes")
	}
	if err := CheckMaterialVolume(dir, current); err != nil {
		return materialWork{}, err
	}
	if _, _, released := materialRelease(current); !released {
		return materialWork{}, errors.New("There is no zero-dollar release authorization yet; registering a question does not open it to claims")
	}
	row, ok := current.RowAt(len(current.Log), task)
	if !ok {
		return materialWork{}, errors.New("This ledger has no current material question")
	}
	if _, err := Check(ctx, dir, current); err != nil {
		return materialWork{}, err
	}
	archive, err := Open(dir)
	if err != nil {
		return materialWork{}, err
	}
	return materialWork{ledger: ledger, snapshot: current, archive: archive, row: row}, nil
}

func (w materialWork) liveClaim(ctx context.Context, by oh.Actor, claim oh.Ref) (Detail, []oh.Use, error) {
	row := w.row
	if claim == "" || claim != row.ClaimRef || row.Claim == nil || strings.TrimSpace(row.Claim.Model) == "" {
		return Detail{}, nil, errors.New("Use the current claim ticket for this question")
	}
	seat := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	if seat(by.Name) != seat(row.Claim.By.Name) || seat(by.Family) != seat(row.Claim.By.Family) {
		return Detail{}, nil, errors.New("The current claim packet does not belong to that seat and family")
	}
	d, err := w.archive.Detail(ctx, w.snapshot, row)
	if err != nil {
		return Detail{}, nil, err
	}
	upstream, err := w.archive.CurrentUpstream(ctx, w.snapshot, row)
	if err != nil {
		return Detail{}, nil, err
	}
	if d.Packet == nil || d.Packet.Commit != "" || d.Packet.Tree != "" || !slices.Equal(upstream, d.Packet.Upstream) {
		return Detail{}, nil, errors.New("The current claim packet or its prerequisites changed; recheck the claim")
	}
	return d, upstream, nil
}

func (w materialWork) append(ctx context.Context, base oh.Snapshot, entry oh.Entry) (oh.Snapshot, oh.Record, oh.Row, error) {
	if err := ctx.Err(); err != nil {
		return base, oh.Record{}, oh.Row{}, err
	}
	// Archive evidence is separate from the ledger head. Recheck it before
	// admitting a new record; Append also reopens the bound parent journal.
	if err := checkContinuationMaterial(ctx, w.snapshot); err != nil {
		return base, oh.Record{}, oh.Row{}, err
	}
	updated, err := w.ledger.Append(base, entry)
	if err != nil {
		return updated, oh.Record{}, oh.Row{}, err
	}
	record := updated.Log[len(base.Log)]
	row, _ := updated.RowAt(record.Step, entry.Task)
	if record.Rejection != "" {
		return updated, record, row, fmt.Errorf("entry %d refused: %s", record.Step, record.Rejection)
	}
	return updated, record, row, nil
}
