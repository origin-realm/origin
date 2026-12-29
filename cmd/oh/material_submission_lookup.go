package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type replayedSubmission struct {
	Summary                string                 `json:"summary"`
	Task                   string                 `json:"task"`
	Submission             oh.Ref                 `json:"submission"`
	SubmissionStep         int                    `json:"submissionStep"`
	SubmissionPrefixDigest string                 `json:"submissionPrefixDigest"`
	SubmittedBy            *oh.Actor              `json:"submittedBy,omitempty"`
	QuestionRef            oh.Ref                 `json:"questionRef,omitempty"`
	Materials              *replayedMaterials     `json:"materials,omitempty"`
	Reviewed               bool                   `json:"reviewed"`
	Review                 *replayedReview        `json:"review,omitempty"`
	Current                currentSubmissionState `json:"current"`
	FilesDir               string                 `json:"filesDir,omitempty"`

	SameLedgerLocateVerdictArgs []string `json:"sameLedgerLocateVerdictArgs,omitempty"`
	VerdictLocatorMeaning       string   `json:"verdictLocatorMeaning,omitempty"`
	ordinaryVerdictSource       bool
}

type replayedMaterials struct {
	Original oh.Ref `json:"original"`
	Body     oh.Ref `json:"body"`
	Receipt  oh.Ref `json:"receipt,omitempty"`
}

type replayedReview struct {
	Step         int       `json:"step"`
	Ref          oh.Ref    `json:"ref"`
	Approved     bool      `json:"approved"`
	Status       oh.Status `json:"status"`
	PrefixDigest string    `json:"prefixDigest"`
	By           oh.Actor  `json:"by"`
}

type currentSubmissionState struct {
	Digest         string    `json:"digest"`
	Steps          int       `json:"steps"`
	Status         oh.Status `json:"status"`
	SameSubmission bool      `json:"sameSubmission"`
}

type materialTicketRecords struct {
	filed    *oh.Record
	reviewed *oh.Record
}

// Find only the requested local material tickets and their first admitted
// review, if any. A blank task allows lookup by a ticket alone. Match the
// actual ticket at the filing step, not the entry ref or today's row. Known
// filings only narrow candidates whose complete submission is already known.
// Leave projection and its errors to the consumers of the exact records.
func findMaterialTicketRecords(s oh.Snapshot, wanted map[oh.Ref]string, knownFilings map[string]oh.Row) map[oh.Ref]materialTicketRecords {
	tasks := make(map[string]bool, len(wanted))
	for _, task := range wanted {
		tasks[task] = true
	}
	found := make(map[oh.Ref]materialTicketRecords, len(wanted))
	remaining := len(wanted)
	for i := range s.Log {
		record := &s.Log[i]
		task := record.Entry.Task
		if record.Rejection != "" || (!tasks[""] && !tasks[task]) {
			continue
		}
		switch {
		case record.Entry.Submission != nil:
			if known, ok := knownFilings[task]; ok && *record.Entry.Submission != *known.Submission {
				continue
			}
			then, ok := s.RowAt(record.Step, task)
			if !ok || then.Question.Material == "" {
				continue
			}
			expected, tracked := wanted[then.Ticket]
			if tracked && (expected == "" || expected == task) && found[then.Ticket].filed == nil {
				found[then.Ticket] = materialTicketRecords{filed: record}
			}
		case record.Entry.Verification != nil:
			ticket := record.Entry.Verification.Submission
			match := found[ticket]
			if match.filed == nil || match.filed.Entry.Task != task || match.reviewed != nil {
				continue
			}
			match.reviewed = record
			found[ticket] = match
			remaining--
			if remaining == 0 {
				return found
			}
		}
	}
	return found
}

func (r materialTicketRecords) passage(s oh.Snapshot) (resident.OriginalReview, bool) {
	if r.reviewed == nil {
		return resident.OriginalReview{}, false
	}
	if _, _, err := resident.ProjectHistorySubmission(s, r.filed.Step); err != nil {
		return resident.OriginalReview{}, false
	}
	review, _, err := resident.ProjectHistoryReview(s, r.reviewed.Step)
	return review, err == nil && review.Approved && review.Status == oh.Passed
}

func lookupReplayedSubmission(ctx context.Context, dir string, s oh.Snapshot, ticket oh.Ref, ordinaryOnly bool) (replayedSubmission, error) {
	if s.HistoricalRefusal() != "" {
		return replayedSubmission{}, errors.New("Historical replay rejected the entire volume; this submission ticket cannot be verified")
	}
	match := findMaterialTicketRecords(s, map[oh.Ref]string{ticket: ""}, nil)[ticket]
	if match.filed == nil {
		return replayedSubmission{}, errors.New("No admitted material submission matches this ticket. Use the complete submission ticket, not a body digest or a record reference")
	}
	p, err := projectReplayedSubmission(s, *match.filed)
	if err != nil {
		return replayedSubmission{}, err
	}
	materialRow, _ := s.RowAt(match.filed.Step, p.Task)
	var receiptRef oh.Ref
	if later := match.reviewed; later != nil {
		review, after, err := projectReplayedReview(s, *later)
		if err != nil {
			return replayedSubmission{}, err
		}
		p.Reviewed, p.Review = true, &review
		materialRow = after
		if v := later.Entry.Verification; v.After != nil {
			receiptRef = v.After.Predicate.Output
		}
		decision := "the review approved the submission, but the task did not pass."
		switch {
		case !review.Approved:
			decision = "the submission was rejected."
		case review.Status == oh.Passed:
			decision = "the review approved the submission and the task passed."
		}
		p.Summary = fmt.Sprintf("At step %d, %s", later.Step, decision)
	}
	if err := p.readMaterialRefs(ctx, dir, s, materialRow, *match.filed.Entry.Submission, receiptRef, ordinaryOnly); err != nil {
		return replayedSubmission{}, err
	}
	switch {
	case !p.Current.SameSubmission:
		p.Summary += " This is no longer the current submission."
	case p.Current.Status == oh.Expired:
		p.Summary += " This ticket is now invalid."
	case p.Current.Status == oh.Blocked:
		p.Summary += " This ticket is currently blocked."
	}
	p.Summary += " This is a ledger record only. It does not prove identity or grant review authority."
	return p, nil
}

func projectReplayedSubmission(s oh.Snapshot, record oh.Record) (replayedSubmission, error) {
	ticket, current, err := resident.ProjectHistorySubmission(s, record.Step)
	if err != nil {
		return replayedSubmission{}, err
	}
	return replayedSubmission{
		Task: record.Entry.Task, Submission: ticket.Submission, SubmissionStep: ticket.SubmissionStep,
		SubmissionPrefixDigest: s.PrefixDigest(ticket.SubmissionStep),
		Current: currentSubmissionState{
			Digest: s.Digest, Steps: len(s.Log), Status: current.Status, SameSubmission: ticket.SameSubmission,
		},
		Summary: "This ticket has not been reviewed.",
	}, nil
}

func projectReplayedReview(s oh.Snapshot, record oh.Record) (replayedReview, oh.Row, error) {
	review, after, err := resident.ProjectHistoryReview(s, record.Step)
	if err != nil {
		return replayedReview{}, oh.Row{}, err
	}
	return replayedReview{Step: review.Step, Ref: review.Ref, Approved: review.Approved,
		Status: review.Status, PrefixDigest: s.PrefixDigest(review.Step), By: after.Reviewer}, after, nil
}

func (p *replayedSubmission) readMaterialRefs(ctx context.Context, dir string, snapshot oh.Snapshot, row oh.Row, submitted oh.Submission, receiptRef oh.Ref, ordinaryOnly bool) error {
	// Keep the existing status query for native, typed, or continued work.
	// Only ordinary manual materials have the same three object kinds as
	// a recorded world action; DetailAt must not follow a continuation here.
	_, continued := snapshot.Continuation()
	if continued || !resident.OnlyMaterial(row.Question) || row.Question.MaterialChecker != "" {
		return nil
	}
	contract, err := resident.QuestionContract(row.Question)
	if err != nil {
		return err
	}
	if contract != "" {
		return nil
	}

	archive, err := resident.Open(dir)
	if err != nil {
		return errors.New("Could not open the resident material for this ticket; no verified digest is available for export")
	}
	at := p.SubmissionStep
	if p.Review != nil {
		at = p.Review.Step
	}
	detail, err := archive.DetailAt(ctx, snapshot, row, at)
	if err != nil {
		return errors.New("Could not verify this ticket's material at its original submission or review step")
	}
	if detail.Task.Ticket != p.Submission || detail.Task.Submission == nil || *detail.Task.Submission != submitted ||
		detail.Submission == nil || detail.OriginalRef != row.Question.Material ||
		!rules.ValidRef(detail.QuestionRef) || !rules.ValidRef(detail.OriginalRef) || !rules.ValidRef(detail.Submission.Body) {
		return errors.New("This ticket has no verifiable question record, original, or submission body")
	}
	ordinary := resident.EvidenceQuestion(row.Question, detail.Original)
	if ordinaryOnly && !ordinary {
		return errTicketFilesUnavailable
	}
	materials := replayedMaterials{Original: detail.OriginalRef, Body: detail.Submission.Body}
	if p.Review != nil {
		if detail.Receipt == nil || detail.Receipt.Submission != p.Submission || detail.Receipt.By != p.Review.By ||
			detail.Receipt.Approved != p.Review.Approved || detail.ReceiptRef != receiptRef ||
			!rules.ValidRef(receiptRef) || receiptRef == p.Review.Ref {
			return errors.New("This ticket has no external receipt bound to the historical review record")
		}
		if detail.Receipt.Contract != "" {
			return nil
		}
		materials.Receipt = receiptRef
		p.ordinaryVerdictSource = ordinary && residentReferenceText(detail.Receipt.Reason)
	}
	p.SubmittedBy, p.QuestionRef, p.Materials = &submitted.By, detail.QuestionRef, &materials
	return nil
}

const replayedVerdictLocatorMeaning = "Replay checks only the ledger binding between this ticket, its materials, and the external review receipt. It does not rerun the external check or establish that the receipt's conclusion is correct. The arguments are not executed. They can locate this ticket's particular original verdict only in the same source volume and only with existing read permission. The verdict may contain private text. Locating it does not show that it is still valid or that anyone adopted it."

func (cmd command) addReplayedVerdictLocator(s oh.Snapshot, p *replayedSubmission) {
	if !p.ordinaryVerdictSource || strings.ContainsRune(p.Task, 0) ||
		!cmd.liveVerdictScope(s) || !resident.OrdinaryMaterialWork(s) {
		return
	}
	// Check the same projection used by resident reference; do not search today's
	// judgment for the task or generate a link to all earlier judgments.
	review, row, err := projectResidentVerdictReference(s, p.Review.Step, p.Review.PrefixDigest)
	if err != nil || review.Ref != p.Review.Ref || row.Task != p.Task || row.Ticket != p.Submission {
		return
	}
	p.SameLedgerLocateVerdictArgs = []string{
		"resident", "reference", "--id=" + p.Task, fmt.Sprintf("--original-verdict=%d:%s", review.Step, p.Review.PrefixDigest),
	}
	p.VerdictLocatorMeaning = replayedVerdictLocatorMeaning
}

var (
	errTicketDirectoryUsage   = errors.New("Usage: oh --ledger <primary-material-volume> --material replay --submission <complete-submission-ticket> --export-dir <new-absolute-local-directory> [--include-evidence]. Do not combine with other options. A ticket still pending review requires --include-evidence and produces no review receipt")
	errTicketFilesUnavailable = errors.New("The original, body, and recorded review receipt did not all pass the existing extraction checks; nothing was exported")
	errTicketPairUsage        = errors.New("Usage: oh --ledger <primary-material-volume> --material replay --submission <selected-ticket> --export-dir <new-absolute-local-directory> --with-upstream <upstream-ticket>. Do not combine with other options")
	errTicketPairMissingUse   = errors.New("Could not verify that these two passed, ordinary manual submission tickets were directly linked when the selected ticket was submitted; nothing was exported")
)

func ticketDirectoryOption(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "--export-dir" || name == "-export-dir"
}

func ticketPairOption(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "--with-upstream" || name == "-with-upstream"
}

type ticketDirectory struct {
	stage    string
	evidence bool
	upstream oh.Ref
	result   replayedSubmission
}

func (cmd command) takeReplayedSubmission(ctx context.Context, ticket oh.Ref, destination string, take ticketDirectory) error {
	published, err := resident.PublishBundle(destination, []string{cmd.dir}, func(stage string) error {
		if _, info := residentScopeDirectory(cmd.dir); info == nil {
			return errTicketFilesUnavailable
		}
		cmd.initializeLedger(nil)
		take.stage = stage
		if err := cmd.showResult(ctx, false, false, "", ticket, &take, nil); err != nil {
			return err
		}
		if _, info := residentScopeDirectory(cmd.dir); info == nil {
			return errTicketFilesUnavailable
		}
		return ctx.Err()
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errEvidenceBody) {
			return errEvidenceBody
		}
		if errors.Is(err, errTicketFilesUnavailable) {
			return errTicketFilesUnavailable
		}
		if errors.Is(err, errTicketPairMissingUse) {
			return errTicketPairMissingUse
		}
		return errors.New("The selected primary material volume, submission ticket, or export directory did not pass verification; nothing was exported")
	}
	var receipt any
	if take.upstream != "" {
		receipt = map[string]string{"filesDir": published}
	} else {
		take.result.FilesDir = published
		receipt = take.result
	}
	return cmd.writePublishedBundleReceipt(receipt, published, "The submission files were exported", "under the original --export-dir destination")
}

type ticketPairAnchor struct {
	Task                string                  `json:"task"`
	QuestionRef         oh.Ref                  `json:"questionRef"`
	QuestionStep        int                     `json:"questionStep"`
	Submission          oh.Ref                  `json:"submission"`
	SubmissionRecordRef oh.Ref                  `json:"submissionRecordRef"`
	SubmissionStep      int                     `json:"submissionStep"`
	Review              resident.OriginalReview `json:"review"`
	Materials           replayedMaterials       `json:"materials"`
}

func pairTicketAnchor(s oh.Snapshot, ticket replayedSubmission) (ticketPairAnchor, error) {
	v := ticket.Review
	step := ticket.SubmissionStep
	if v == nil || !v.Approved || v.Status != oh.Passed || ticket.Materials == nil || ticket.Materials.Receipt == "" ||
		step < 1 || v.Step <= step || v.Step > len(s.Log) {
		return ticketPairAnchor{}, errTicketPairMissingUse
	}
	submission := s.Log[step-1]
	if submission.Step != step || submission.Rejection != "" || submission.Entry.Submission == nil ||
		submission.Entry.Submission.Claim == "" || submission.Entry.Task != ticket.Task {
		return ticketPairAnchor{}, errTicketPairMissingUse
	}
	for _, question := range s.Log[:step-1] {
		if question.Ref == ticket.QuestionRef && question.Rejection == "" && question.Entry.Question != nil && question.Entry.Task == ticket.Task {
			return ticketPairAnchor{
				Task: ticket.Task, QuestionRef: ticket.QuestionRef, QuestionStep: question.Step,
				Submission: ticket.Submission, SubmissionRecordRef: submission.Ref, SubmissionStep: step,
				Review:    resident.OriginalReview{Step: v.Step, Ref: v.Ref, Approved: v.Approved, Status: v.Status},
				Materials: *ticket.Materials,
			}, nil
		}
	}
	return ticketPairAnchor{}, errTicketPairMissingUse
}

func ticketPairUse(s oh.Snapshot, selected, upstream ticketPairAnchor) (oh.Use, error) {
	if selected.SubmissionStep < 1 || selected.SubmissionStep > len(s.Log) {
		return oh.Use{}, errTicketPairMissingUse
	}
	matched := uniqueMaterialUses(s.Log[selected.SubmissionStep-1].Uses)[upstream.Submission]
	if matched.Submission == "" || matched.Task != upstream.Task ||
		!materialUseAtFiling(s, selected.SubmissionStep, selected.Submission, upstream.Review.Step, matched) {
		return oh.Use{}, errTicketPairMissingUse
	}
	return matched, nil
}

// A repeated ticket is ambiguous even when both occurrences are identical.
func uniqueMaterialUses(uses []oh.Use) map[oh.Ref]oh.Use {
	unique := make(map[oh.Ref]oh.Use, len(uses))
	for _, use := range uses {
		if _, duplicate := unique[use.Submission]; duplicate {
			unique[use.Submission] = oh.Use{}
		} else {
			unique[use.Submission] = use
		}
	}
	return unique
}

func materialUseAtFiling(s oh.Snapshot, filingStep int, filingTicket oh.Ref, reviewStep int, use oh.Use) bool {
	if reviewStep < 1 || reviewStep >= filingStep || filingTicket == use.Submission {
		return false
	}
	row, ok := s.RowAt(filingStep-1, use.Task)
	return ok && passedRowMatchesUse(row, use)
}

func passedRowMatchesUse(row oh.Row, use oh.Use) bool {
	return row.Status == oh.Passed && row.Submission != nil &&
		use == (oh.Use{Task: row.Task, Submission: row.Ticket, Tree: row.Submission.Tree, CheckInput: row.Submission.CheckInput})
}

const registeredMaterialUseMeaning = "The task definition determines which direct bindings are recorded automatically at submission. A binding does not prove that anyone opened, read through, agreed with, or changed a decision because of the upstream material. No binding does not mean the material was not consulted."

const ticketPairMeaning = "The selected directory holds the selected ticket; upstream holds its upstream ticket. Both come from the same verified volume head. Passing at review does not establish current validity. Each receipt.bin contains the verdict at the time of review, and the three files for each ticket can be checked against their digests. Ask the person presenting this bundle to replay the direct link in the source volume. Offline copies do not authenticate the source ledger or grant access."

type ticketPairIndex struct {
	Meaning  string           `json:"meaning"`
	Digest   string           `json:"digest"`
	Steps    int              `json:"steps"`
	Selected ticketPairAnchor `json:"selected"`
	Upstream ticketPairAnchor `json:"upstream"`
	Use      oh.Use           `json:"use"`
}

func (index ticketPairIndex) encode() ([]byte, error) {
	raw, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func (cmd command) stageTicketPair(ctx context.Context, s oh.Snapshot, selected replayedSubmission, upstreamRef oh.Ref, stage string) error {
	upstream, err := lookupReplayedSubmission(ctx, cmd.dir, s, upstreamRef, true)
	if err != nil {
		return err
	}
	x, err := pairTicketAnchor(s, selected)
	if err != nil {
		return err
	}
	y, err := pairTicketAnchor(s, upstream)
	if err != nil {
		return err
	}
	use, err := ticketPairUse(s, x, y)
	if err != nil {
		return err
	}
	for _, part := range []struct {
		name   string
		ticket replayedSubmission
	}{{"selected", selected}, {"upstream", upstream}} {
		dir := filepath.Join(stage, part.name)
		if err := os.Mkdir(dir, 0700); err != nil {
			return errTicketFilesUnavailable
		}
		if err := cmd.stageTicketFiles(ctx, s, part.ticket, dir, false); err != nil {
			return err
		}
	}
	index := ticketPairIndex{
		ticketPairMeaning,
		s.Digest, len(s.Log), x, y, use,
	}
	raw, err := index.encode()
	if err != nil || saveResidentBytes(filepath.Join(stage, "ticket-pair.json"), raw) != nil {
		return errTicketFilesUnavailable
	}
	return nil
}

func (cmd command) stageTicketFiles(ctx context.Context, s oh.Snapshot, ticket replayedSubmission, stage string, evidence bool) error {
	materials := ticket.Materials
	pending := evidence && !ticket.Reviewed && ticket.Current.SameSubmission && ticket.Current.Status == oh.Pending
	if materials == nil || (!pending && materials.Receipt == "") {
		return errTicketFilesUnavailable
	}

	// Apply the original current-view gate from resident extract on the same replay. Only the
	// three explicit refs are historical, so the original HistoricalRef
	// checks still govern access when the current material differs.
	row, err := lookup(s, ticket.Task)
	if err != nil || !resident.IsQuestion(row.Question) {
		return errTicketFilesUnavailable
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return errTicketFilesUnavailable
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil || evidence && !evidenceQuestion(row.Question, detail.Original) {
		return errTicketFilesUnavailable
	}
	if pending {
		_, ref, err := cmd.pendingMaterialBody(s, detail, string(ticket.Submission))
		if err != nil || ref != materials.Body || materials.Receipt != "" {
			return errTicketFilesUnavailable
		}
	}
	cmd.stdout = io.Discard
	for _, part := range []struct {
		kind string
		ref  oh.Ref
	}{{"original", materials.Original}, {"body", materials.Body}, {"receipt", materials.Receipt}} {
		if pending && part.kind == "receipt" {
			continue
		}
		if part.ref == "" {
			return errTicketFilesUnavailable
		}
		options := residentOptions{id: ticket.Task, kind: part.kind, ref: string(part.ref), out: filepath.Join(stage, part.kind+".bin")}
		if err := cmd.residentExtract(ctx, archive, s, detail, options); err != nil {
			return errTicketFilesUnavailable
		}
	}
	if evidence {
		if err := stageEvidenceFiles(ticket, stage); err != nil {
			return err
		}
	}
	if pending {
		now, _, err := cmd.stageScoped(ctx, false, false, "")
		if err != nil || now.Digest != s.Digest || now.ReviewTicket(ticket.Task) != ticket.Submission {
			return errTicketFilesUnavailable
		}
	}
	return nil
}
