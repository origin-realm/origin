package main

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentNativeCalculation struct {
	input    []byte
	output   []byte
	unproved error
}

func (cmd command) calculateNativeReview(ctx context.Context, archive resident.Archive, s oh.Snapshot, row oh.Row) (residentNativeCalculation, error) {
	input, err := archive.Raw(ctx, row.Submission.CheckInput)
	if err != nil {
		return residentNativeCalculation{}, err
	}
	output, unproved := cmd.ledger.MaterialResult(s, row.Task, input)
	return residentNativeCalculation{input: input, output: output, unproved: unproved}, nil
}

type residentReviewFacts struct {
	Submission      oh.Ref                  `json:"submission"`
	CheckInput      oh.Ref                  `json:"checkInput"`
	KernelAccepted  bool                    `json:"kernelAccepted"`
	TakeBodyCommand string                  `json:"takeBodyCommand"`
	RuleInspection  *counter.RuleInspection `json:"ruleInspection,omitempty"`
	Meaning         string                  `json:"meaning"`
}

type pendingResidentReviewRead struct {
	residentReviewRead
	ReviewFacts *residentReviewFacts `json:"reviewFacts,omitempty"`
}

type residentReviewUpstreamLink struct {
	resident.UpstreamLink
	ReviewAtUse *residentUpstreamReview `json:"reviewAtUse,omitempty"`
}

type residentUpstreamReview struct {
	SubmissionStep      int       `json:"submissionStep"`
	ReviewStep          int       `json:"reviewStep"`
	Status              oh.Status `json:"status"`
	Meaning             string    `json:"meaning"`
	ReadVerdictsCommand string    `json:"readVerdictsCommand,omitempty"`
}

type residentVerdictPageLink struct {
	location            residentVerdictLocation
	ReadVerdictsCommand string `json:"readVerdictsCommand,omitempty"`
	ReadVerdictsMeaning string `json:"readVerdictsMeaning,omitempty"`
}

func (cmd command) residentVerdictPageLink(task string, step int, prefix string) residentVerdictPageLink {
	return residentVerdictPageLink{
		ReadVerdictsCommand: fmt.Sprintf("%s resident handoff --id=%s --original-verdict=%d:%s", cmd.residentLedgerCommand(), residentShellArg(task), step, prefix),
		ReadVerdictsMeaning: "Use only if authorized to see this task's verdict history through that step. The prefix locates the record and grants no permission. Original verdicts may contain private text; do not share it externally.",
	}
}

type residentVerdictLocation struct {
	step    int
	prefix  string
	ticket  oh.Ref
	status  oh.Status
	citable bool
}

func (at residentVerdictLocation) citation(task string) string {
	if !at.citable {
		return ""
	}
	return fmt.Sprintf("resident reference --id=%s --original-verdict=%d:%s", residentShellArg(task), at.step, at.prefix)
}

func (cmd command) recentResidentVerdictLocation(s oh.Snapshot, task string) residentVerdictLocation {
	if !cmd.liveVerdictScope(s) {
		return residentVerdictLocation{}
	}
	for i := len(s.Log) - 1; i >= 0; i-- {
		record := s.Log[i]
		if record.Rejection != "" || record.Entry.Task != task || record.Entry.Verification == nil {
			continue
		}
		at := residentVerdictLocationAt(s, i+1)
		if at.step != 0 {
			at.citable = residentReferenceText(record.Entry.Verification.Reason)
		}
		return at
	}
	return residentVerdictLocation{}
}

func residentVerdictLocationAt(s oh.Snapshot, step int) residentVerdictLocation {
	record := s.Log[step-1]
	prefix := s.PrefixDigest(step)
	review, row, err := projectResidentVerdictReference(s, step, prefix)
	if err != nil || record.Step != step || review.Ref != record.Ref || row.Task != record.Entry.Task {
		return residentVerdictLocation{}
	}
	return residentVerdictLocation{
		step: review.Step, prefix: prefix, ticket: row.Ticket, status: review.Status,
	}
}

// Scan once for all visible rows whose current state is not a verdict.
// A refusal or a non-review event never substitutes for a filed verdict.
func (cmd command) residentMenuVerdictLocations(s oh.Snapshot, rows []oh.Row) map[string]residentVerdictLocation {
	if !cmd.liveVerdictScope(s) || !resident.OrdinaryMaterialWork(s) {
		return nil
	}
	wanted := make(map[string]bool)
	for _, row := range rows {
		if resident.OnlyMaterial(row.Question) && row.Question.Material != "" &&
			row.Status != oh.Passed && row.Status != oh.Failed {
			wanted[row.Task] = true
		}
	}
	locations := make(map[string]residentVerdictLocation)
	for i := len(s.Log) - 1; i >= 0 && len(wanted) > 0; i-- {
		record := s.Log[i]
		task := record.Entry.Task
		if wanted[task] && record.Rejection == "" && record.Entry.Verification != nil {
			locations[task] = residentVerdictLocationAt(s, i+1)
			delete(wanted, task)
		}
	}
	return locations
}

type residentPreviousVerdict struct {
	Submission          oh.Ref    `json:"submission"`
	ReviewStep          int       `json:"reviewStep"`
	StatusAtReview      oh.Status `json:"statusAtReview"`
	ReadVerdictsCommand string    `json:"readVerdictsCommand"`
	Meaning             string    `json:"meaning"`
}

func (cmd command) residentPreviousVerdict(row oh.Row, at residentVerdictLocation) *residentPreviousVerdict {
	if at.step == 0 || (row.Ticket == at.ticket && row.Status == at.status) {
		return nil
	}
	link := cmd.residentVerdictPageLink(row.Task, at.step, at.prefix)
	return &residentPreviousVerdict{
		Submission: at.ticket, ReviewStep: at.step, StatusAtReview: at.status,
		ReadVerdictsCommand: link.ReadVerdictsCommand,
		Meaning:             "This is the recorded outcome for the listed submission ticket at the time. It does not replace the current status or decide a new ticket. Not passing is not the same as being disproved. " + link.ReadVerdictsMeaning,
	}
}

func (cmd command) recentResidentVerdictLink(s oh.Snapshot, task string) residentVerdictPageLink {
	at := cmd.recentResidentVerdictLocation(s, task)
	if at.step == 0 {
		return residentVerdictPageLink{}
	}
	link := cmd.residentVerdictPageLink(task, at.step, at.prefix)
	link.location = at
	if citation := at.citation(task); citation != "" {
		link.ReadVerdictsMeaning += " To locate the verdict at that cutoff in the same volume, use " + citation + ". It applies only to the original ticket, not to any ticket that replaced it."
	}
	return link
}

// A plain reference must not offer a previous ticket's verdict as the current one.
func (cmd command) currentResidentVerdictCitation(s oh.Snapshot, task string) string {
	row, ok := s.RowAt(len(s.Log), task)
	if !ok || row.Ticket == "" || (row.Status != oh.Passed && row.Status != oh.Failed) {
		return ""
	}
	at := cmd.recentResidentVerdictLocation(s, task)
	if at.ticket != row.Ticket {
		return ""
	}
	return at.citation(task)
}

// Annotate only the verified takeBody links from this pending filing. An
// inherited link is a different evidence route, even if its bytes match.
func pendingUpstreamReviews(s oh.Snapshot, d resident.Detail) []residentReviewUpstreamLink {
	row := d.Task
	if row.Status != oh.Pending || row.Ticket == "" || row.Ticket != s.ReviewTicket(row.Task) ||
		d.Packet != nil || d.Submission == nil || len(d.Submission.Upstream) == 0 || s.HistoricalRefusal() != "" {
		return nil
	}
	wanted := map[oh.Ref]string{row.Ticket: row.Task}
	for _, link := range d.Upstream {
		if link.Parent == nil && link.Take != "" && link.Body != "" && link.Submission != "" && link.Submission != row.Ticket {
			wanted[link.Submission] = link.Task
		}
	}
	if len(wanted) == 1 {
		return nil
	}
	tickets := findMaterialTicketRecords(s, wanted, nil)
	filed := tickets[row.Ticket].filed
	if filed == nil || !slices.Equal(filed.Uses, d.Submission.Upstream) {
		return nil
	}
	selected, current, err := resident.ProjectHistorySubmission(s, filed.Step)
	if err != nil || !selected.SameSubmission || current.Status != oh.Pending {
		return nil
	}

	uses := uniqueMaterialUses(filed.Uses)
	links := make([]residentReviewUpstreamLink, len(d.Upstream))
	annotated := false
	for i, link := range d.Upstream {
		links[i].UpstreamLink = link
		if link.Parent != nil || link.Take == "" || link.Body == "" || link.Submission == "" || uses[link.Submission] != link.Use {
			continue
		}
		ticket := tickets[link.Submission]
		review, ok := ticket.passage(s)
		if !ok || !materialUseAtFiling(s, filed.Step, row.Ticket, review.Step, link.Use) {
			continue
		}
		links[i].ReviewAtUse = &residentUpstreamReview{
			SubmissionStep: ticket.filed.Step, ReviewStep: review.Step, Status: review.Status,
			Meaning: "This is the recorded outcome for the upstream ticket at the review step; it may no longer be effective.",
		}
		annotated = true
	}
	if !annotated {
		return nil
	}
	return links
}

func (cmd command) residentPendingReview(ctx context.Context, archive resident.Archive, s oh.Snapshot, read residentReviewRead) error {
	d := read.Detail
	row := d.Task
	if !cmd.materialOnly || row.Question.Material == "" {
		return cmd.write(read)
	}
	if row.Status == oh.Pending && read.ReviewGuide != nil {
		read.ReviewGuide.TakeOriginalCommand = cmd.residentTakeOriginalCommand(d)
	}
	output := pendingResidentReviewRead{residentReviewRead: read}
	if row.Question.MaterialChecker != "" {
		ticket := s.ReviewTicket(row.Task)
		if row.Submission == nil || row.Submission.CheckInput == "" || ticket == "" {
			return errors.New("The task pending review has no current submission ticket or material manifest")
		}
		check, err := cmd.calculateNativeReview(ctx, archive, s, row)
		if err != nil {
			return err
		}
		output.ReviewFacts = &residentReviewFacts{
			Submission:      ticket,
			CheckInput:      row.Submission.CheckInput,
			KernelAccepted:  check.unproved == nil,
			TakeBodyCommand: cmd.residentTakePendingBodyCommand(row.Task, ticket),
			Meaning:         "This is a read-only verification of the current submission, not a human verdict. A pure-primitive count counts only the primitives listed in that entry or macro proof, not the machine's total execution steps. null means a pure-primitive count is unavailable.",
		}
		if output.ReviewFacts.KernelAccepted && resident.IsProblemRule(row.Question) {
			if inspection, err := counter.InspectRule([]byte(d.Body)); err == nil {
				output.ReviewFacts.RuleInspection = &inspection
			}
		}
	}
	if links := pendingUpstreamReviews(s, d); len(links) > 0 {
		output.Detail.Boundary += " " + registeredMaterialUseMeaning
		if cmd.liveVerdictScope(s) {
			for i := range links {
				if review := links[i].ReviewAtUse; review != nil {
					review.ReadVerdictsCommand = cmd.residentVerdictPageLink(links[i].Task, review.ReviewStep, s.PrefixDigest(review.ReviewStep)).ReadVerdictsCommand
					review.Meaning += " Use only if authorized to see this task's original verdict history. The prefix only locates the record. Original verdicts may contain private text; do not share it externally."
				}
			}
		}
		return cmd.write(struct {
			pendingResidentReviewRead
			Upstream []residentReviewUpstreamLink `json:"upstreamMaterials"`
		}{pendingResidentReviewRead: output, Upstream: links})
	}
	return cmd.write(output)
}

func (cmd command) pendingMaterialBody(s oh.Snapshot, d resident.Detail, ticket string) ([]byte, oh.Ref, error) {
	row := d.Task
	if !cmd.materialOnly || row.Question.Material == "" || row.Status != oh.Pending ||
		row.Submission == nil || row.Submission.CheckInput == "" || d.Submission == nil ||
		ticket == "" || oh.Ref(ticket) != s.ReviewTicket(row.Task) {
		return nil, "", errors.New("--submission takes the current submission ticket pending review for this task, not the body digest. Reopen resident pending-review")
	}
	raw := []byte(d.Body)
	if ref := d.Submission.Body; ref != "" && oh.BytesDigest(raw) == ref {
		return raw, ref, nil
	}
	return nil, "", errors.New("The body digest does not match the current submission manifest")
}
