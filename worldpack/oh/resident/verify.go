package resident

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

// Check verifies the materials of every admitted manual-resident record,
// including superseded claims, submissions and receipts. It does not write,
// open an archive in an ordinary-only volume, or rerun an external verifier.
func Check(ctx context.Context, dir string, s oh.Snapshot) (string, error) {
	return check(ctx, dir, s, nil)
}

func check(ctx context.Context, dir string, s oh.Snapshot, copyArchive *materialCapture) (string, error) {
	var openParent archiveOpener
	if copyArchive != nil {
		openParent = copyArchive.openParent
	}
	if err := checkContinuationMaterialFrom(ctx, s, openParent); err != nil {
		return "", err
	}
	var archive Archive
	var native, external, prefix bool
	for _, row := range s.Rows() {
		if !IsQuestion(row.Question) {
			continue
		}
		native = native || row.Question.MaterialChecker != ""
		external = external || row.Question.MaterialChecker == ""
		prefix = prefix || isSegmentPrefix(row.Question.MaterialChecker)
		if archive.objects == nil {
			var err error
			if copyArchive == nil {
				archive, err = Open(dir)
			} else {
				archive, err = copyArchive.open(dir)
			}
			if err != nil {
				return "", fmt.Errorf("Resident question %q needs review: %w", row.Task, err)
			}
		}
		var revision *portableDiffCapture
		if copyArchive != nil && copyArchive.review != nil && residentDiffEligible(row) {
			revision = &portableDiffCapture{}
		}
		// This is the current row from s.Rows(), not a historical row
		// supplied through Archive.Detail's public boundary.
		detail, err := archive.detail(ctx, s, row, revision)
		if err != nil {
			return "", fmt.Errorf("Resident question %q needs review: %w", row.Task, err)
		}
		if copyArchive != nil {
			var comparison *PortableReviewComparison
			if revision != nil {
				comparison = revision.comparison(s, detail)
			}
			if err := copyArchive.collectDetail(detail, comparison); err != nil {
				return "", err
			}
		}
	}
	if copyArchive != nil {
		for _, record := range s.Log {
			if record.Rejection != "" || record.Entry.Waste == nil || !IsReturnedDraftReason(record.Entry.Waste.Reason) {
				continue
			}
			if archive.objects == nil {
				return "", fmt.Errorf("Resident ledger step %d: %w", record.Step, errReturnedDraftMissing)
			}
			draft, _, err := archive.draftAtReturn(ctx, s, record)
			if err != nil {
				return "", fmt.Errorf("Resident ledger step %d: %w", record.Step, err)
			}
			if copyArchive.review != nil {
				copyArchive.review.draftNotes[record.Step] = draft.Note
			}
		}
	}
	if archive.objects == nil {
		return "", nil
	}
	if native {
		boundary := NativeBoundary
		if prefix {
			boundary += " " + SegmentPrefixBoundary
		}
		if external {
			boundary += " " + Boundary
		}
		return boundary, nil
	}
	return Boundary, nil
}

// Detail returns a verified read-only handoff: exact text, latest attachments,
// and the precise upstream versions used by this claim or submission.
func (a Archive) Detail(ctx context.Context, s oh.Snapshot, row oh.Row) (Detail, error) {
	for _, current := range s.Rows() {
		if current.Task == row.Task && oh.Digest(current) == oh.Digest(row) {
			return a.detail(ctx, s, row, nil)
		}
	}
	return Detail{}, errors.New("This is not the current question row; use DetailAt with a step for a historical view")
}

// DetailAt verifies only the accepted prefix through step. The caller supplies
// that step's row, not today's row, so a past picture cannot borrow later proof.
func (a Archive) DetailAt(ctx context.Context, s oh.Snapshot, row oh.Row, step int) (Detail, error) {
	if step < 1 || len(s.Log) == 0 || step > s.Log[len(s.Log)-1].Step {
		return Detail{}, errors.New("The resident attachment step is outside the verified ledger history")
	}
	end := sort.Search(len(s.Log), func(i int) bool { return s.Log[i].Step > step })
	s.Log = s.Log[:end]
	return a.detail(ctx, s, row, nil)
}

func (a Archive) detail(ctx context.Context, s oh.Snapshot, row oh.Row, revision *portableDiffCapture) (Detail, error) {
	detail := Detail{Task: row, Boundary: Boundary, Answer: AnswerInstructions(row.Question)}
	if row.Question.MaterialChecker != "" {
		detail.Boundary = NativeBoundary
		if isSegmentPrefix(row.Question.MaterialChecker) {
			detail.Boundary += " " + SegmentPrefixBoundary
		}
	}
	q := questionRecord(s, row.Task)
	if q.Entry.Question == nil || !IsQuestion(*q.Entry.Question) ||
		!slices.Equal(row.Question.Check, q.Entry.Question.Check) {
		return detail, errors.New("The manual resident question lacks an original fingerprint")
	}
	var err error
	detail.Contract, err = QuestionContract(*q.Entry.Question)
	if err != nil {
		return detail, err
	}
	detail.QuestionRef = q.Ref
	if _, continued := s.Continuation(); continued {
		parent, mounted := s.Parent()
		origin := questionRecord(parent, row.Task)
		if !mounted || origin.Entry.Question == nil || oh.Digest(*origin.Entry.Question) != oh.Digest(row.Question) {
			return detail, errors.New("A remaining question in the new ledger does not match its original question in the bound parent ledger")
		}
		detail.Parent = &ParentEvidence{Root: parent.Digest, QuestionRef: origin.Ref}
	}
	detail.OriginalRef = oh.Ref(q.Entry.Question.Check[1])
	original, err := a.Raw(ctx, detail.OriginalRef)
	if err != nil {
		return detail, errors.Join(errors.New("Question original could not be verified"), err)
	}
	if q.Entry.Question.Material != "" {
		if q.Entry.Question.Material != detail.OriginalRef {
			return detail, errors.New("The material question does not match the archived original's fingerprint")
		}
		if err := validateMaterialOriginal(original, detail.Contract); err != nil {
			return detail, err
		}
		if q.Entry.Question.MaterialChecker != "" && !JSONObject(original) {
			return detail, errors.New("The native verification question has no single-object JSON original")
		}
	} else if !JSONObject(original) {
		return detail, errors.New("The original for the Git resident question is not a UTF-8 JSON object")
	}
	detail.Original = string(original)

	var activeClaim, activePacket, lastTicket, lastInput oh.Ref
	for _, record := range s.Log {
		if record.Rejection != "" {
			continue
		}
		if record.Entry.Task != row.Task {
			// An upstream change can clear a claim with no submission to
			// expire. Trust the accepted row transition, not the final row.
			if activeClaim != "" {
				before, hadRow := s.RowAt(record.Step-1, row.Task)
				after, hasRow := s.RowAt(record.Step, row.Task)
				if hadRow && hasRow && before.ClaimRef == activeClaim && after.ClaimRef == "" {
					activeClaim, activePacket, detail.Packet = "", "", nil
				}
			}
			continue
		}
		entry := record.Entry
		switch {
		case entry.Claim != nil:
			packet, err := a.packet(ctx, detail, entry.Claim.Packet)
			if err != nil {
				return detail, fmt.Errorf("Resident ledger step %d: %w", record.Step, err)
			}
			if packet.PriorSubmission != lastTicket || packet.PriorReceipt != detail.ReceiptID() {
				return detail, fmt.Errorf("Resident ledger step %d: the claim packet does not bind the previous submission and verdict", record.Step)
			}
			activeClaim, activePacket = rules.Ticket(record.Step, record.Ref), entry.Claim.Packet
			detail.Packet = packet
		case entry.Submission != nil:
			if detail.Packet == nil || activeClaim != entry.Submission.Claim {
				return detail, fmt.Errorf("Resident ledger step %d: the submission has no active claim packet", record.Step)
			}
			material, body, err := a.submission(ctx, detail, record, activePacket)
			if err != nil {
				return detail, fmt.Errorf("Resident ledger step %d: %w", record.Step, err)
			}
			if revision != nil {
				revision.filed(row.Task, record, detail.Body)
			}
			detail.Submission, detail.Body = material, body
			detail.Receipt, detail.ReceiptRef, detail.Stdout, detail.Native = nil, "", "", nil
			activeClaim, activePacket, detail.Packet = "", "", nil
			lastTicket = rules.SubmissionTicket(record.Step, q.Ref, record.Ref)
			lastInput = entry.Submission.CheckInput
		case entry.Verification != nil:
			if row.Question.MaterialChecker != "" {
				native, err := a.nativeReceipt(ctx, row, record, lastTicket, lastInput)
				if err != nil {
					return detail, fmt.Errorf("Resident ledger step %d: %w", record.Step, err)
				}
				detail.Native = native
				continue
			}
			receipt, stdout, err := a.receipt(ctx, row.Task, lastTicket, lastInput, detail.Contract, entry.Verification)
			if err != nil {
				return detail, fmt.Errorf("Resident ledger step %d: %w", record.Step, err)
			}
			detail.Receipt, detail.ReceiptRef, detail.Stdout = receipt, entry.Verification.After.Predicate.Output, stdout
		case entry.Waste != nil && entry.Waste.Claim != "":
			activeClaim, activePacket, detail.Packet = "", "", nil
		}
	}
	reviewer := oh.Actor{}
	if detail.Receipt != nil {
		reviewer = detail.Receipt.By
	}
	if detail.Native != nil {
		reviewer = detail.Native.By
	}
	if row.ClaimRef != activeClaim || row.Ticket != lastTicket || row.Reviewer != reviewer {
		return detail, errors.New("The question row does not match the claim ticket, submission ticket, or verdict at this step")
	}
	uses := detail.Uses()
	if detail.Packet == nil && detail.Submission == nil {
		for _, id := range row.Question.Needs {
			if inherited, ok := inheritedRow(s, id); ok && inherited.Submission != nil {
				uses = append(uses, inheritedUse(inherited))
			}
		}
	}
	detail.Upstream, err = a.Links(ctx, s, uses)
	return detail, err
}

func (a Archive) submission(ctx context.Context, d Detail, record oh.Record, packet oh.Ref) (*Submission, string, error) {
	if d.Task.Question.MaterialChecker != "" {
		return a.nativeSubmission(ctx, d, record, packet)
	}
	sub := record.Entry.Submission
	var material Submission
	if err := a.decode(ctx, sub.CheckInput, &material); err != nil {
		return nil, "", err
	}
	badScope := OnlyMaterial(d.Task.Question) && sub.Scope != sub.CheckInput
	if d.Task.Question.Material != "" {
		badScope = sub.Scope != d.Task.Question.Material
		// The native claim ref already ties this filing to its packet.
		// Keep a material manifest stable across authors and retries.
		packet = ""
	}
	if material.Original != d.OriginalRef || material.Packet != packet || d.Packet.Commit != sub.Commit ||
		d.Packet.Tree != sub.Tree || !slices.Equal(material.Upstream, d.Packet.Upstream) ||
		!slices.Equal(material.Upstream, record.Uses) || badScope {
		return nil, "", errors.New("The submission body, claim packet, Git revision, or prerequisite bindings do not match")
	}
	body, err := a.submissionBody(ctx, material.Body)
	if err != nil {
		return nil, "", err
	}
	return &material, body, nil
}

func (a Archive) submissionBody(ctx context.Context, ref oh.Ref) (string, error) {
	body, err := a.Raw(ctx, ref)
	if err != nil {
		return "", err
	}
	text := string(body)
	if strings.TrimSpace(text) == "" {
		return "", errors.New("The submission body is empty")
	}
	return text, nil
}

func (a Archive) receipt(ctx context.Context, id string, ticket, input oh.Ref, contract string, v *oh.Verification) (*Receipt, string, error) {
	if input == "" || ticket != v.Submission || v.After == nil {
		return nil, "", errors.New("The external verdict lacks the current submission or receipt")
	}
	var receipt Receipt
	if err := a.decode(ctx, v.After.Predicate.Output, &receipt); err != nil {
		return nil, "", err
	}
	want := Receipt{Task: id, Submission: v.Submission, Commit: v.Commit, Tree: v.Tree, Input: input,
		Stdout: receipt.Stdout, Exit: v.After.Predicate.ExitCode, Approved: v.Approved, By: v.By, Reason: v.Reason,
		Contract: receipt.Contract}
	if receipt != want {
		return nil, "", errors.New("The external verdict does not match its binding to the submission, revision, or review ledger")
	}
	if contract != "" && receipt.Contract != contract {
		return nil, "", errors.New("The verdict's external verification contract does not match the original question")
	}
	stdout, err := a.Raw(ctx, receipt.Stdout)
	if err != nil {
		return nil, "", err
	}
	if err := CheckReport(stdout, receipt.Exit, receipt.Approved, receipt.Contract); err != nil {
		return nil, "", fmt.Errorf("Could not verify the external verdict: %w", err)
	}
	return &receipt, string(stdout), nil
}
