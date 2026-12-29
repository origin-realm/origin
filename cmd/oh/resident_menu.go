package main

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentCard struct {
	ID       string    `json:"id"`
	Question string    `json:"question"`
	Contract string    `json:"contract,omitempty"`
	Native   string    `json:"nativeChecker,omitempty"`
	Baseline string    `json:"baselineCommit,omitempty"`
	Material oh.Ref    `json:"materialSha256,omitempty"`
	Upstream []string  `json:"needs,omitempty"`
	Status   oh.Status `json:"status"`
	Claim    *oh.Claim `json:"claim,omitempty"`
	ClaimRef oh.Ref    `json:"claimRef,omitempty"`
	Because  string    `json:"because,omitempty"`

	PreviousVerdict *residentPreviousVerdict `json:"previousVerdict,omitempty"`

	Next        string               `json:"next"`
	Original    string               `json:"takeOriginal"`
	Answer      string               `json:"answerInstructions,omitempty"`
	Submission  oh.Ref               `json:"submissionRef,omitempty"`
	ReviewGuide *residentReviewGuide `json:"reviewGuide,omitempty"`
}

type residentMenuEntry struct {
	residentCard
	UsedByPassed []residentMenuUse `json:"usedByPassed,omitempty"`
}

// Keep the legacy map's key order when a menu has no early wayfinding.
type residentMenuView struct {
	Digest              string              `json:"digest"`
	Domain              string              `json:"domain"`
	KeptMaterialMeaning string              `json:"keptMaterialMeaning,omitempty"`
	KeptMaterialWarning string              `json:"keptMaterialWarning,omitempty"`
	KeptMaterials       []residentKeptItem  `json:"keptMaterials,omitempty"`
	Ledger              string              `json:"ledger"`
	Meaning             string              `json:"meaning"`
	Tasks               []residentMenuEntry `json:"tasks"`
	Usage               []string            `json:"usage"`
}

type residentMenuUse struct {
	Task           string `json:"task"`
	SubmissionStep int    `json:"submissionStep"`
	ReviewStep     int    `json:"reviewStep"`
}

func (cmd command) residentMenuCard(row oh.Row, returned bool) (residentCard, bool) {
	if !resident.IsQuestion(row.Question) || (row.Question.Material != "") != cmd.materialOnly {
		return residentCard{}, false
	}
	card := residentCard{ID: row.Task, Question: row.Question.Words, Baseline: row.Question.Base, Material: row.Question.Material,
		Upstream: row.Question.Needs, Status: row.Status, Because: residentReturnPreviewBecause(row.Because, returned),
		Submission: row.Ticket, Claim: row.Claim, ClaimRef: row.ClaimRef, Native: row.Question.MaterialChecker,
		Answer: resident.AnswerInstructions(row.Question)}
	card.Contract, _ = resident.QuestionContract(row.Question)
	return card, true
}

func residentRelease(s oh.Snapshot) *oh.Release {
	if parent, inherited := s.Parent(); inherited {
		s = parent
	}
	for _, record := range s.Log {
		if record.Rejection == "" && record.Entry.Release != nil {
			return record.Entry.Release
		}
	}
	return nil
}

func (cmd command) residentMenu(ctx context.Context, s oh.Snapshot, showUses, showKept bool) error {
	rows := s.Rows()
	var returned map[string]bool
	if cmd.materialOnly {
		returned = residentPreviewReturns(s, rows)
	}
	cards := make([]residentMenuEntry, 0)
	passed := make(map[string]oh.Row)
	release := residentRelease(s)
	boundary, err := resident.Check(ctx, cmd.dir, s)
	if err != nil {
		return err
	}
	verdicts := cmd.residentMenuVerdictLocations(s, rows)
	mode, base := "git", cmd.residentLedgerCommand()
	read, write := base+" resident", base+" --repo <repo> --at <commit> resident"
	releaseCommand := base + " --repo <repo> release --file <zero-dollar-release.json>"
	if cmd.materialOnly {
		mode = "material"
		read, write = base+" resident", base+" resident"
		releaseCommand = base + " release --file <zero-dollar-release.json>"
	}
	var archive resident.Archive
	parents := make(map[string]bool)
	for _, prerequisite := range s.Prerequisites() {
		parents[prerequisite.Task] = prerequisite.Status == oh.Passed
	}
	for _, row := range rows {
		card, visible := cmd.residentMenuCard(row, returned[row.Task])
		if !visible {
			continue
		}
		if len(cards) == 0 {
			archive, err = resident.Open(cmd.dir)
			if err != nil {
				return err
			}
		}
		ref := oh.Ref(row.Question.Check[1])
		raw, err := archive.Raw(ctx, ref)
		if err != nil {
			return err
		}
		extension := ".txt"
		if resident.JSONValue(raw) {
			extension = ".json"
		}
		id := residentShellArg(row.Task)
		card.PreviousVerdict = cmd.residentPreviousVerdict(row, verdicts[row.Task])
		card.Original = read + " extract --id " + id + " --out original-" + string(ref[:12]) + extension
		switch {
		case row.Status == oh.Passed:
			card.Next = "View the recorded receipt: " + read + " handoff --id " + id
		case row.Status == oh.Pending:
			card.Next = "A reviewer from a different family should fetch the pending submission first: " + cmd.residentPendingReviewCommand(s, row.Task)
			card.ReviewGuide = cmd.residentReviewGuide(s, row)
		case row.ClaimRef != "":
			card.Next = "Recover your current claim packet: " + read + " handoff --id " + id
		case release == nil:
			card.Next = "This ledger has not been released. Registering a task does not open it for claims: " + releaseCommand
		case s.IntakeClosed():
			card.Next = "This ledger is no longer issuing claims"
		default:
			card.Next = "Claim a task, or claim it again after rejection: " + write + " claim" + residentPickShellFlag("--id", row.Task) + " --by <seat> --family <family> --model <version>"
			for _, id := range row.Question.Needs {
				if parents[id] {
					continue
				}
				upstream, err := lookup(s, id)
				if err != nil || upstream.Status != oh.Passed {
					card.Next = fmt.Sprintf("Wait for prerequisite %q to pass: %s handoff --id %s", id, read, residentShellArg(id))
					break
				}
			}
		}
		cards = append(cards, residentMenuEntry{residentCard: card})
		if showUses && row.Status == oh.Passed && row.Submission != nil && row.Ticket != "" {
			passed[row.Task] = row
		}
	}
	if boundary == "" {
		boundary = "No manual resident tasks have been registered here."
	}
	usage := []string{
		"Resume by task ID: " + read + " handoff --id <task-id>",
		"Register a task: " + write + " question --id <task-id> --words <original-wording> --original <original-file> [--needs <prerequisite-task-id>] [--contract counter.check/v1|counter.relay/v1]",
		"Submit a body: " + write + " submit --id <task-id> --by <seat> --family <family> --claim <claim-ticket> --body <UTF-8-body-file>. " + residentDraftFileGuide,
		"Open a pending submission as an independent reviewer: " + read + " pending-review --id <task-id>",
		"External verification only: " + write + " review --id <task-id> --by <seat> --family <family> --submission <current-submission> --exit <actual-exit-code> --stdout <original-stdout-file> --reason <verdict>. For either outcome, supply the actual exit code and one UTF-8 JSON object without a BOM (not an array), and explicitly choose --approve or --reject.",
		"Older externally reviewed tasks without a fixed contract may specify it at review with --contract. A fixed contract cannot be overridden.",
		"Return a claim so someone else can take it: " + write + " return --id <task-id> --by <original-claimant> --family <family> --claim <claim-ticket> --reason <reason>",
		"Save the exact bytes: " + read + " extract --id <task-id> --kind original|body|stdout|receipt --out <new-file>",
	}
	noJournal := len(s.Log) == 0 && s.Digest == ""
	if noJournal {
		usage = append(usage, "There is no ledger here yet. If you are resuming existing work, check where --ledger points.")
	}
	if release == nil {
		if cmd.materialOnly {
			usage = append(usage, "An authorized operator needs to release the ledger explicitly only to let residents claim tasks: "+releaseCommand+". Retaining material and registering tasks do not require assigning seats.")
		} else {
			usage = append(usage, "An authorized operator still needs to release this ledger explicitly: "+releaseCommand)
		}
	}
	earlyWayfinding := false
	if cmd.parentDir != "" {
		usage = []string{
			"A continuation inherits the original ledger's zero-cost authorization and carries forward only the selected remaining tasks. The original ledger and parent prerequisites are read-only. You cannot add tasks, release the ledger, or create another continuation here.",
			"Find the next item: " + read + " next --by <public-seat> --family <family> [--model <actual-version>]. Use the selected item's command to claim it or resumeCommand to revisit the original task.",
			"Resume by task ID: " + read + " handoff --id <task-id>",
			"Submit a body: " + write + " submit --id <task-id> --by <seat> --family <family> --claim <claim-ticket> --body <body-file-outside-volume>",
			"Open a submission for review by a different person from a different family: " + read + " pending-review --id <task-id>. Use the task's review command with the current submission reference in the new ledger.",
			"Retrieve a verified parent prerequisite with the command in the claim packet. Use the verified body SHA and save the file outside both ledgers. Do not circulate rejected earlier drafts.",
			"Return a claim so someone else can take it: " + write + " return --id <task-id> --by <original-claimant> --family <family> --claim <claim-ticket> --reason <reason>. Do not attach a draft.",
			"Replay the continuation: " + base + " replay",
		}
	} else if cmd.materialOnly {
		liveBook := cmd.liveVerdictScope(s)
		ordinary := resident.OrdinaryMaterialWork(s)
		earlyWayfinding = len(cards) != 0 && liveBook && ordinary
		if earlyWayfinding {
			boundary = "To find tasks you can claim or review, use resident next --by <seat> --family <family> --model <version> at the original entry point. If authorized to read page notes in a local ordinary ledger, use the complete command under 'Find original task pages with notes' in this menu. Use --ledger, not --work-scope, for that separate lookup." + " " + residentKeptWalkWayfinding + " " + boundary
		}
		seatUsage := "Resume if you know only the seat name: " + read + " handoff --by <public-seat> [--family <registered-family>]. This lookup is read-only and does not authenticate identity or grant permission."
		if !earlyWayfinding {
			usage = append(usage, seatUsage)
		}
		if len(rows) != 0 && liveBook && ordinary {
			usage = append(usage, "Find exact mentions in later originals by seat (requires read permission for every task original in this ledger): "+
				read+" handoff --by <public-seat> [--family <registered-family>] --mentions-from originals",
				"Find exact mentions of one task in later originals (requires read permission for every task original in this ledger): "+
					read+" handoff --id=<original-task-id> --mentions-from originals",
				"Search currently approved responses for exact text (requires search permission for every currently approved response in this ledger): "+read+" handoff --find-passed=<exact-text>")
		}
		usage = append(usage,
			"Find the next item: "+read+" next --by <public-seat> --family <family> [--model <actual-version>]. This read-only view lists claims to resume, your own pending submissions, independent review opportunities, and availableClaims. After supplying the model version, use the selected item's command to claim it. For a returned task, first revisit it by ID using resumeCommand, then make an explicit selection.",
			"Claim a specific selection: "+write+" claim --pick <selected-ticket> --by <seat> --family <family> --model <version>. Rechecks and claims only the selected item.",
			"Claim the first item only when next returns nextClaim: "+write+" claim --next <returned-ledger-head-digest> --by <seat> --family <family> --model <version>. Use only one of --id, --next, or --pick.",
			"Materials do not depend on Git and are not evidence that a code gate passed. To check them: "+base+" replay",
			"Register an amendment task: "+write+" question --id <new-task-id> --amend <approved-task-id> --words <requested-amendment> [--original <requirements-file>]",
			"Register a re-review task: "+write+" question --id <new-task-id> --re-review <affected-task-id> --basis <approved-amendment-id> --disposition change|keep --words <reason>. Do not mix amendments and re-reviews. Changes take effect only after independent approval; the old submission is retained.",
			"Reference a task in the same ledger: "+read+" reference --id <task-id> [--kind original|words] [--quote <exact-quotation>]",
			"Check a quotation reference: "+read+" reference --pin <reference>",
			"Set a fixed native verifier: "+write+" question --id <task-id> --words <original-wording> --original <certificate.json> --native counter-resident/v1/rule|counter-resident/v1/relay [--needs <rule-task-id>]",
			"Register a problem without its answer: "+write+" question --id <task-id> --words <original-wording> --original <problem.json> --native counter-problem/v1/rule|counter-problem/v1/relay [--needs <approved-rule-task-id>]. The problem file must contain only contract and machine. After claiming, submit only the new certificate you discover.",
			"Register one task per segment: "+write+" question --id <task-id> --words <original-wording> --original <same-problem.json> --native counter-segment/v1/prefix/<1-8>|counter-segment/v1/halts/<1-8> --needs <approved-rule-or-previous-prefix-task-id-in-this-ledger>. Passing a prefix is not a verdict on the whole machine.",
			"Continue with the next segment. Run "+read+" extract --id <previous-approved-segment-id> --kind stdout --out <new-file> to retrieve its verified digest/state. Use --kind body with the same extract command to get the exact bytes of the approved rule or first segment's macro library. Submit only this segment; do not manually package the parent chain.",
			"Run read-only preflight: "+read+" preflight --id <original-task-id> --body <local-candidate-certificate-file>. "+residentDraftFileGuide+residentDraftPreviewBoundary,
			"Return a claim with a failed draft: "+write+" return --id <original-task-id> --by <original-claimant> --family <family> --claim <original-claim-ticket> --share-draft --body <draft-file-outside-volume> --reason <short-note-for-next-claimant>. Only the next claimant can read the draft. It is not a submission or review.",
			"Native verification only: "+write+" review --id <task-id> --by <seat> --family <family> --submission <current-submission> --reason <verdict>. Explicitly choose --approve or --reject. Do not pass --exit, --stdout, or --contract.")
		if liveBook {
			usage = append(usage, "Find material used by other tasks: "+read+" extract --catalog. For readers authorized to access the whole ledger only. Lists extractable branches from prior external reviews and where to find their original verdicts, without showing the values.")
		}
		if liveBook && ordinary {
			noteUsage := "Find original task pages with notes: " + read + " notes. Lists only the original tasks and quotations. Open the specific page you want to read."
			if earlyWayfinding {
				wayfinding := []string{noteUsage, seatUsage}
				// Only the scope view needs a link to a separate single-book entry.
				if showUses && !showKept && !s.Sealed() {
					wayfinding = append(wayfinding, "Open this ledger separately (only after you obtain permission to read all its independently retained materials). Lists descriptions, not the retained bodies: "+read)
				}
				usage = append(wayfinding, usage...)
			} else {
				usage = append(usage, noteUsage)
			}
		}
		if s.Sealed() && ordinary {
			usage = append(usage, "Continue selected work from a sealed volume: "+write+" continue --to <new-directory> --id <selected-remaining-task-id> [--id <another-remaining-task-id>]. Leaves the original ledger unchanged.")
		}
		usage = append(usage, "Run a bounded one-shot resident: "+write+" once --by <seat> --family <family> --model <local-model> --port <local-port>. Uses an already-running local service to claim and submit at most one task. Does not perform anyone's review.")
	}
	if cmd.materialOnly {
		usage = append(usage, "Short receipt for an ordinary task: use the selected item's shortCommand from next, or add this option to the existing claim command:"+residentShortOption+". If disconnected, do not claim again. Verify read-only with "+
			read+" handoff --by <original-seat> --family <original-family>"+residentShortOption+". Omit the option for the full claim packet.")
		usage = append(usage, "Hand off an ordinary material task: "+write+" return --handoff --id <task-id> --by <original-claimant> --family <family> --claim <current-claim-ticket> --reason <work-done/evidence-in-ledger/next-step>. Do not attach files. Checks only that the same ledger can issue another claim; it does not promise a successor. The handoff note is your own account, neither submitted nor reviewed, and grants no permissions.")
	}
	if len(passed) > 1 {
		uses := residentMenuPassedUses(s, cards, passed)
		if len(uses) != 0 {
			for i := range cards {
				cards[i].UsedByPassed = uses[cards[i].ID]
			}
			if cmd.parentDir == "" && !s.IntakeClosed() {
				boundary += " Before registering a task, check usedByPassed on the proposed prerequisite's card. If a related approved result is not listed as a direct prerequisite, read its original before deciding whether it is relevant."
			}
			usage = append(usage, "usedByPassed: Submissions shown here that are still approved and directly bound to this card's submission when filed. submissionStep and reviewStep are the steps in this ledger that recorded the submission and review. See the corresponding task card for the full submission reference. "+registeredMaterialUseMeaning+" This does not establish the current verdict; amendments do not change earlier verdicts.")
		}
	}
	menu := residentMenuView{
		Ledger: cmd.dir, Digest: s.Digest, Tasks: cards, Meaning: boundary, Domain: mode, Usage: usage,
	}
	if showKept && cmd.parentDir == "" {
		switch {
		case noJournal && cmd.canStartKeptMaterial():
			menu.Usage = append(menu.Usage, "Keep a copy without assigning work: "+write+" keep --new-ledger --body <UTF-8-file-outside-volume>. No release or seat assignment is required.")
		case !noJournal && cmd.liveVerdictScope(s):
			items, warning := cmd.keptMaterialMenu(ctx)
			ordinary := resident.OrdinaryMaterialWork(s)
			if len(items) != 0 {
				menu.KeptMaterials = items
				menu.KeptMaterialMeaning = keptMaterialMeaning
				if ordinary && !s.Sealed() {
					menu.Usage = append(menu.Usage, "Retain material on its own: "+write+" keep --body <UTF-8-file-outside-volume> [--label <one-line-description>]. Lists just the description and fingerprint. Use readCommand to retrieve the original.")
				}
			}
			if warning != "" {
				menu.KeptMaterialWarning = warning
			}
		}
	}
	if earlyWayfinding {
		// Shadow just these two keys; the embedded menu carries every other field.
		return cmd.write(struct {
			Meaning string   `json:"meaning"`
			Usage   []string `json:"usage"`
			residentMenuView
		}{Meaning: menu.Meaning, Usage: menu.Usage, residentMenuView: menu})
	}
	return cmd.write(menu)
}

func residentMenuPassedUses(s oh.Snapshot, cards []residentMenuEntry, passed map[string]oh.Row) map[string][]residentMenuUse {
	tasks := make([]string, 0, len(passed))
	for _, card := range cards {
		if _, ok := passed[card.ID]; ok {
			tasks = append(tasks, card.ID)
		}
	}
	uses, _ := projectResidentPassedUses(s, tasks, passed)
	return uses
}

// projectResidentPassedUses reads only admitted ledger records. Both endpoints
// must still be passed on the exact tickets, with the upstream passed first.
func projectResidentPassedUses(s oh.Snapshot, tasks []string, passed map[string]oh.Row) (map[string][]residentMenuUse, bool) {
	wanted := make(map[oh.Ref]string, len(passed))
	for task, row := range passed {
		if row.Status == oh.Passed && row.Submission != nil && row.Ticket != "" {
			wanted[row.Ticket] = task
		}
	}
	tickets := findMaterialTicketRecords(s, wanted, passed)
	reviewSteps := make(map[string]int, len(passed))
	for task, row := range passed {
		ticket := tickets[row.Ticket]
		if review, ok := ticket.passage(s); ok {
			reviewSteps[task] = review.Step
		}
	}

	uses := make(map[string][]residentMenuUse)
	complete := len(reviewSteps) == len(passed)
	for _, task := range tasks {
		reviewStep := reviewSteps[task]
		if reviewStep == 0 {
			continue
		}
		filingTicket := passed[task].Ticket
		filed := tickets[filingTicket].filed
		unique := uniqueMaterialUses(filed.Uses)
		for _, use := range filed.Uses {
			upstreamTask, visible := wanted[use.Submission]
			if !visible {
				continue
			}
			if unique[use.Submission].Submission == "" || !passedRowMatchesUse(passed[upstreamTask], use) ||
				!materialUseAtFiling(s, filed.Step, filingTicket, reviewSteps[upstreamTask], use) {
				complete = false
				continue
			}
			uses[upstreamTask] = append(uses[upstreamTask], residentMenuUse{
				Task: task, SubmissionStep: filed.Step, ReviewStep: reviewStep,
			})
		}
	}
	return uses, complete
}

func (cmd command) residentProgramCommand() string {
	program := "oh" // In-process callers do not have an Oh executable to copy.
	if cmd.executable != "" {
		program = residentShellArg(cmd.executable)
		if runtime.GOOS == "windows" {
			program = "& " + program
		}
	}
	return program
}

func (cmd command) residentLedgerCommand() string {
	base := cmd.residentProgramCommand() + " --ledger " + residentShellArg(cmd.dir)
	if cmd.materialOnly {
		base += " --material"
	}
	if cmd.parentDir != "" {
		base += " --parent-volume " + residentShellArg(cmd.parentDir)
	}
	return base
}

// PowerShell recognizes typographic as well as ASCII single quotes as delimiters.
var residentPowerShellQuotes = strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛")

func residentShellArg(value string) string {
	if runtime.GOOS == "windows" {
		return "'" + residentPowerShellQuotes.Replace(value) + "'"
	}
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
