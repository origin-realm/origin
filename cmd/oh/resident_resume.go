package main

import (
	"context"
	"errors"
	"flag"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const residentShortOption = " --view short"
const residentShortMeaning = "A short receipt does not include the source material. The task wording may be excerpted; use fullHandoff for the original wording and complete claim packet. Each prerequisite is the approved version bound to the claim packet or submission. Use its fingerprint to retrieve the exact bytes."

var errResidentShortNative = errors.New("--view short is only for ordinary material tasks; use the full view for tasks with a native verifier")

func registerResidentShortView(f *flag.FlagSet, short *bool) {
	f.Func("view", "short: Show the short receipt for an ordinary material task without printing source material. Omit this option for the full output", func(value string) error {
		if value != "short" || *short {
			return errors.New("Specify --view short only once")
		}
		*short = true
		return nil
	})
}

type residentResumeMatch struct {
	Task    string `json:"task"`
	State   string `json:"state"`
	Because string `json:"because,omitempty"`
}

type residentResumeWork struct {
	Task           string                  `json:"task"`
	Words          string                  `json:"words"`
	Original       string                  `json:"original,omitempty"`
	OriginalRef    oh.Ref                  `json:"originalSha256"`
	Scope          []string                `json:"ledgerScope"`
	Claim          oh.Ref                  `json:"claimRef,omitempty"`
	Packet         oh.Ref                  `json:"claimPacketSha256,omitempty"`
	Ticket         oh.Ref                  `json:"submissionRef,omitempty"`
	Body           oh.Ref                  `json:"bodySha256,omitempty"`
	Receipt        oh.Ref                  `json:"receiptSha256,omitempty"`
	Because        string                  `json:"because,omitempty"`
	Next           string                  `json:"next"`
	NextCommand    string                  `json:"nextCommand,omitempty"`
	ReviewGuide    *residentReviewGuide    `json:"reviewGuide,omitempty"`
	SubmitGuide    *residentSubmitGuide    `json:"submitGuide,omitempty"`
	PreviousReturn *residentReturnHandoff  `json:"previousReturn,omitempty"`
	Avoid          string                  `json:"doNotRepeat"`
	Take           string                  `json:"takeOriginal"`
	QuestionRef    oh.Ref                  `json:"questionRef,omitempty"`
	Contract       string                  `json:"contract,omitempty"`
	FullHandoff    string                  `json:"fullHandoff,omitempty"`
	ResumeCommand  string                  `json:"resumeCommand,omitempty"`
	ReturnCommand  string                  `json:"returnCommand,omitempty"`
	BodyGuide      string                  `json:"bodyGuide,omitempty"`
	Upstream       []residentUpstreamReply `json:"upstreamMaterials,omitempty"`
}

type residentResumeView struct {
	State   string                `json:"state"`
	Meaning string                `json:"meaning"`
	Matches []residentResumeMatch `json:"matches,omitempty"`
	Work    *residentResumeWork   `json:"work,omitempty"`
}

type residentResumeCandidate struct {
	volume int
	row    oh.Row
}

type residentResumeSelection struct {
	families           map[string]bool
	matches            []residentResumeMatch
	assigned, rejected []residentResumeCandidate
}

func (pick *residentResumeSelection) scan(volume int, s oh.Snapshot, by oh.Actor) {
	rows := s.Rows()
	latest := make(map[string]oh.Actor)
	for _, row := range rows {
		if resident.IsQuestion(row.Question) && row.Question.Material != "" {
			latest[row.Task] = oh.Actor{}
		}
	}
	matching := make(map[string]bool)
	if pick.families == nil {
		pick.families = make(map[string]bool)
	}
	for _, record := range s.Log {
		if record.Rejection != "" {
			continue
		}
		entry := record.Entry
		actor, owns := residentResumeSigner(entry)
		sameSeat := actor.Name == by.Name && strings.TrimSpace(actor.Family) != "" &&
			(by.Family == "" || actor.Family == by.Family)
		if sameSeat {
			pick.families[actor.Family] = true
		}
		if _, manual := latest[entry.Task]; !manual || !owns {
			continue
		}
		latest[entry.Task] = actor
		if sameSeat {
			matching[entry.Task] = true
		}
	}
	for _, row := range rows {
		if !matching[row.Task] {
			continue
		}
		actor := latest[row.Task]
		match := residentResumeMatch{Task: row.Task, State: "transferred"}
		if actor.Name == by.Name && pick.families[actor.Family] {
			switch {
			case row.Status == oh.Pending:
				match.State = "waiting-for-review"
				pick.assigned = append(pick.assigned, residentResumeCandidate{volume, row})
			case row.Status == oh.Passed:
				match.State = "finished"
			case row.Claim != nil:
				match.State = "held"
				pick.assigned = append(pick.assigned, residentResumeCandidate{volume, row})
			case row.Status == oh.Blocked || row.Status == oh.Expired:
				match.State, match.Because = string(row.Status), row.Because
			case row.Status == oh.Failed:
				match.State = "rejected"
				pick.rejected = append(pick.rejected, residentResumeCandidate{volume, row})
			default:
				match.State = "not-held"
			}
		}
		pick.matches = append(pick.matches, match)
	}
}

const residentResumeMeaning = "This read-only lookup uses the public seat name recorded in the ledger. It does not authenticate identity or authorize writes. Check the original task and source material for your work scope; bodies and verdicts confer no new permission."

func (pick residentResumeSelection) choose() (residentResumeView, residentResumeCandidate) {
	view := residentResumeView{
		State:   "no-match",
		Meaning: residentResumeMeaning,
	}
	var work residentResumeCandidate
	if len(pick.families) > 1 {
		view.State = "ambiguous-name"
		view.Meaning += " This name was registered for more than one family. No match was assumed and no material was opened. If you know the registered family, retry with --family."
		return view, work
	}
	view.Matches = pick.matches
	switch {
	case len(pick.assigned) == 1:
		work = pick.assigned[0]
		view.State = "held"
		if work.row.Status == oh.Pending {
			view.State = "waiting-for-review"
		}
	case len(pick.assigned) > 1:
		view.State = "multiple"
	case len(pick.rejected) == 1:
		work = pick.rejected[0]
		view.State = "rejected"
	case len(view.Matches) == 1:
		view.State = view.Matches[0].State
	case len(view.Matches) > 1:
		view.State = "no-current-work"
	}
	return view, work
}

func (cmd command) residentResume(ctx context.Context, s oh.Snapshot, by oh.Actor, short bool) error {
	var selection residentResumeSelection
	selection.scan(0, s, by)
	view, chosen := selection.choose()
	if chosen.row.Task != "" {
		work, err := cmd.readResidentResume(ctx, s, chosen.row, short)
		if err != nil {
			return err
		}
		view.Work = &work
		if short {
			view.Meaning += " " + residentShortMeaning
			if cmd.addResidentUpstreamArgv(s, chosen.row, work.Upstream) {
				view.Meaning += " " + residentUpstreamArgvMeaning
			}
		}
	}
	var blocked []oh.Row
	for _, match := range view.Matches {
		if match.State == string(oh.Blocked) {
			if row, ok := s.RowAt(len(s.Log), match.Task); ok {
				blocked = append(blocked, row)
			}
		}
	}
	returned := residentPreviewReturns(s, blocked)
	for i := range view.Matches {
		match := &view.Matches[i]
		match.Because = residentReturnPreviewBecause(match.Because, returned[match.Task])
		if short {
			match.Because = resident.ClaimHint(match.Because)
		}
	}
	if short {
		return cmd.publishResidentShort(ctx, s, view)
	}
	return cmd.write(view)
}

func (cmd command) publishResidentShort(ctx context.Context, head oh.Snapshot, view residentResumeView) error {
	if !cmd.residentHeadUnchanged(head) || ctx.Err() != nil {
		return errors.New("Could not confirm that the short receipt still matches the current ledger head; no receipt was returned. Resume read-only with the original seat name. Do not claim or submit again")
	}
	return cmd.write(view)
}

// All named actor signatures count against ambiguity; only holding or
// submitting work establishes whose work it is. A release has no actor family.
func residentResumeSigner(entry oh.Entry) (oh.Actor, bool) {
	switch {
	case entry.Claim != nil:
		return entry.Claim.By, true
	case entry.Submission != nil:
		return entry.Submission.By, true
	case entry.Verification != nil:
		return entry.Verification.By, false
	case entry.Waste != nil:
		return entry.Waste.By, false
	default:
		return oh.Actor{}, false
	}
}

func (cmd command) readResidentResume(ctx context.Context, s oh.Snapshot, row oh.Row, short bool) (residentResumeWork, error) {
	if short && row.Question.MaterialChecker != "" {
		return residentResumeWork{}, errResidentShortNative
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return residentResumeWork{}, err
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil {
		return residentResumeWork{}, err
	}
	return cmd.residentResumeWork(ctx, archive, s, detail, short), nil
}

// Project a checked handoff or a claim just accepted by the existing write path.
// Choosing the view never replaces archive verification or authorizes a write.
func (cmd command) residentResumeWork(ctx context.Context, archive resident.Archive, s oh.Snapshot, detail resident.Detail, short bool) residentResumeWork {
	row := detail.Task
	command := cmd.residentLedgerCommand() + " resident"
	task := " --id " + residentShellArg(row.Task)
	work := residentResumeWork{Task: row.Task, Words: row.Question.Words,
		OriginalRef: detail.OriginalRef, Scope: row.Question.Scope}
	if short {
		work.Words = resident.ClaimHint(work.Words)
		work.QuestionRef = detail.QuestionRef
		work.Contract = detail.Contract
		work.Take = cmd.residentTakeOriginalCommand(detail)
		work.FullHandoff = residentPickReadCommand(command, "handoff", row.Task)
		cmd.residentContinuationLinks(&detail)
		work.Upstream = residentUpstreamReplyLinks(detail.Upstream)
		for i := range work.Upstream {
			link := &work.Upstream[i]
			if link.Parent == nil && link.Body != "" {
				link.Take = residentPickReadCommand(command, "extract", link.Task) + " --kind body" +
					residentPickShellFlag("--ref", string(link.Body)) + " --out " + residentPromptNewFile()
			}
		}
	} else {
		ext := ".txt"
		if resident.JSONValue([]byte(detail.Original)) {
			ext = ".json"
		}
		work.Original = detail.Original
		work.Take = command + " extract" + task + " --kind original --out original-" + string(detail.OriginalRef[:12]) + ext
	}
	switch {
	case row.Claim != nil:
		work.Claim, work.Packet = row.ClaimRef, row.Claim.Packet
		work.ReturnCommand = cmd.residentReturnCommand(detail)
		work.SubmitGuide = cmd.residentSubmitGuide(ctx, archive, s, detail, true)
		if !short {
			work.PreviousReturn = cmd.residentReturnHandoff(s, detail)
		}
		work.Next = "Keep the current claim ID and work within the scope of the source material. Submit only after the body is complete."
		work.Avoid = "Do not claim again or reopen the ledger for claims."
		if short {
			work.ResumeCommand = command + " handoff" + residentPickShellFlag("--by", row.Claim.By.Name) +
				residentPickShellFlag("--family", row.Claim.By.Family) + residentShortOption
			work.BodyGuide = residentDraftFileGuide
			if work.SubmitGuide == nil {
				work.Next = "The ledger shows a claim ID, but the current submission requirements could not be verified. Check the full resume view first; do not claim again."
				work.NextCommand = work.FullHandoff
			}
		}
		if work.SubmitGuide == nil {
			for _, id := range row.Question.Needs {
				upstream, err := lookup(s, id)
				if err != nil || upstream.Status != oh.Passed {
					work.Because = "Prerequisite not currently approved: " + id
					work.Next = "Keep the current claim ID and wait for the prerequisite to pass before submitting."
					break
				}
			}
		}
		if cmd.residentRetryGuide(s, detail) != nil ||
			cmd.residentDraftGuide(ctx, archive, s, row).TakeDraft != "" {
			work.Next += " Resume by task ID for more guidance."
			work.NextCommand = command + " handoff" + task
		}
		if work.NextCommand == "" && work.SubmitGuide != nil {
			work.NextCommand = work.SubmitGuide.Command
		}
	case row.Status == oh.Pending:
		work.Next = "Wait for a reviewer from a different family. Use the next command to check the submitted version."
		work.NextCommand = cmd.residentPendingReviewCommand(s, row.Task)
		work.ReviewGuide = cmd.residentReviewGuide(s, row)
		work.Avoid = "Do not resubmit or review your own work. Pending review is not a new assignment."
	default:
		work.Because = row.Because
		work.Next = "This version was rejected. Read the original verdict; if you choose to revise, claim the task again through the normal flow."
		work.Avoid = "Do not submit with the old claim ID or treat the old submission as approved."
		if cmd.residentRetryGuide(s, detail) != nil {
			work.Next = "Check the previous body and original verdict. If the ledger is still issuing claims, you may contest the verdict by resubmitting the same text. It still requires independent review by someone from a different family."
			work.NextCommand = command + " handoff" + task
		}
	}
	if row.Claim == nil && detail.Submission != nil {
		work.Ticket, work.Body, work.Receipt = row.Ticket, detail.Submission.Body, detail.ReceiptID()
	}
	if short {
		work.Because = resident.ClaimHint(work.Because)
	}
	return work
}

// The caller only publishes this for an admitted claim or its checked resume.
func (cmd command) residentReturnCommand(detail resident.Detail) string {
	row := detail.Task
	if !cmd.materialOnly || row.Question.Material == "" || row.Claim == nil ||
		row.ClaimRef == "" || detail.Packet == nil {
		return ""
	}
	return cmd.residentLedgerCommand() + " resident return" + residentPickShellFlag("--id", row.Task) +
		residentPickShellFlag("--by", row.Claim.By.Name) + residentPickShellFlag("--family", row.Claim.By.Family) +
		residentPickShellFlag("--claim", string(row.ClaimRef)) + " --reason " +
		residentPromptPath("Only the original claimant should enter the actual reason if they intend to return the claim (recorded in the ledger; leave blank to keep the claim)")
}
