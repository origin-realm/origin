package main

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var errReadResidentSummary = errors.New("Could not complete the summary. No tasks or materials displayed. For the source volume, use --ledger <local-absolute-path> --material resident summary, with --ledger and the path as separate arguments. For a bundle, use read-bundle <bundle-absolute-path> summary. To select a task, append --id=<task-id>.")

type residentBundleSummaryTask struct {
	ID               string                         `json:"id"`
	Status           oh.Status                      `json:"status"`
	QuestionRef      oh.Ref                         `json:"questionRef"`
	OriginalRef      oh.Ref                         `json:"originalRef"`
	OriginalBytes    int                            `json:"originalBytes"`
	SubmissionRef    oh.Ref                         `json:"submissionRef,omitempty"`
	BodyRef          oh.Ref                         `json:"bodyRef,omitempty"`
	BodyBytes        *int                           `json:"bodyBytes,omitempty"`
	Review           *residentBundleSummaryReview   `json:"review,omitempty"`
	EvidenceEligible bool                           `json:"evidenceEligible"`
	Evidence         *residentBundleSummaryEvidence `json:"evidence,omitempty"`
}

type residentBundleSummaryReview struct {
	Step       int       `json:"step"`
	Ref        oh.Ref    `json:"ref"`
	Approved   bool      `json:"approved"`
	Status     oh.Status `json:"status"`
	ReceiptRef oh.Ref    `json:"receiptRef,omitempty"`
}

type residentBundleSummaryEvidence struct {
	AnswerBytes  int                          `json:"answerBytes"`
	AnswerSHA256 oh.Ref                       `json:"answerSha256"`
	Files        []residentBundleEvidenceFile `json:"files"`
}

type residentBundleEvidenceFile struct {
	Bytes  int    `json:"bytes"`
	SHA256 oh.Ref `json:"sha256"`
}

func readResidentLedgerSummary(ctx context.Context, globals, options []string, output io.Writer) error {
	return readResidentSummary(ctx, "ledger", options, output, func() (resident.PortableReviewBook, error) {
		cmd, ok := parseResidentMaterialGlobals(globals, output)
		if !ok {
			return resident.PortableReviewBook{}, errReadResidentSummary
		}
		for _, path := range []string{cmd.dir, cmd.parentDir} {
			if path != "" {
				if _, info := residentScopeDirectory(path); info == nil {
					return resident.PortableReviewBook{}, errReadResidentSummary
				}
			}
		}
		cmd.initializeLedgerWithChecks(nil, nil)
		return resident.ReadMaterialReview(ctx, cmd.ledger)
	})
}

func readResidentSummary(ctx context.Context, source string, options []string, output io.Writer, read func() (resident.PortableReviewBook, error)) error {
	var id string
	if len(options) != 0 {
		if len(options) != 1 {
			return errReadResidentSummary
		}
		var ok bool
		id, ok = strings.CutPrefix(options[0], "--id=")
		if !ok || strings.TrimSpace(id) == "" {
			return errReadResidentSummary
		}
	}
	book, err := read()
	if err != nil {
		return errReadResidentSummary
	}
	tasks := make([]residentBundleSummaryTask, 0, len(book.Tasks))
	for _, task := range book.Tasks {
		if id != "" && task.ID != id {
			continue
		}
		summary := residentBundleSummaryTask{
			ID: task.ID, Status: task.Status, QuestionRef: task.QuestionRef,
			OriginalRef: task.OriginalRef, OriginalBytes: len(task.Original), EvidenceEligible: task.EvidenceEligible,
		}
		if task.Ticket != "" {
			bodyBytes := len(task.Body)
			summary.SubmissionRef, summary.BodyRef, summary.BodyBytes = task.Ticket, task.BodyRef, &bodyBytes
		}
		if v, ok := task.CurrentVerdict(); ok {
			summary.Review = &residentBundleSummaryReview{Step: v.Step, Ref: v.Ref, Approved: v.ReviewerApproved, Status: v.Status}
			// The existing audit binds external ReceiptRef to the receipt object.
			// For a native verdict the internal field instead refers to the event.
			if task.NativeChecker == "" {
				summary.Review.ReceiptRef = v.ReceiptRef
			}
		}
		if task.EvidenceEligible && task.Ticket != "" {
			if _, appendix, err := splitEvidenceBody([]byte(task.Body)); err == nil {
				evidence := &residentBundleSummaryEvidence{
					AnswerBytes: appendix.AnswerBytes, AnswerSHA256: appendix.AnswerSHA256,
					Files: make([]residentBundleEvidenceFile, 0, len(appendix.Files)),
				}
				for _, item := range appendix.Files {
					evidence.Files = append(evidence.Files, residentBundleEvidenceFile{Bytes: item.Bytes, SHA256: item.SHA256})
				}
				summary.Evidence = evidence
			}
		}
		tasks = append(tasks, summary)
	}
	if id != "" && len(tasks) != 1 {
		return errReadResidentSummary
	}
	if ctx.Err() != nil {
		return errReadResidentSummary
	}
	if err := (command{stdout: output}).write(struct {
		Source string                      `json:"source"`
		Steps  int                         `json:"steps"`
		Digest string                      `json:"digest"`
		Count  int                         `json:"count"`
		Tasks  []residentBundleSummaryTask `json:"tasks"`
	}{source, book.Steps, book.Digest, len(tasks), tasks}); err != nil {
		return errReadResidentSummary
	}
	return nil
}
