package main

import (
	"runtime"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

type residentReviewGuide struct {
	Mode                string `json:"mode"`
	CommandTemplate     string `json:"commandTemplate"`
	TakeBodyCommand     string `json:"takeBodyCommand"`
	TakeOriginalCommand string `json:"takeOriginalCommand,omitempty"`
	InputMatchOption    string `json:"inputMatchOption,omitempty"`
	Instructions        string `json:"instructions"`
}

type residentReviewRead struct {
	resident.Detail
	SegmentFacts          *residentSegmentFacts     `json:"segmentFacts,omitempty"`
	ReviewGuide           *residentReviewGuide      `json:"reviewGuide,omitempty"`
	OriginalPageHint      string                    `json:"originalPageHint,omitempty"`
	InputMatch            *residentInputMatch       `json:"inputMatch,omitempty"`
	TakeEvidenceCommand   string                    `json:"takeEvidenceCommand,omitempty"`
	Revision              *residentDiff             `json:"revision,omitempty"`
	ReviewFollowups       []resident.ReviewFollowup `json:"reviewFollowups,omitempty"`
	ReviewFollowupMeaning string                    `json:"reviewFollowupMeaning,omitempty"`
}

func (cmd command) residentReviewGuide(s oh.Snapshot, row oh.Row) *residentReviewGuide {
	if !cmd.materialOnly || row.Status != oh.Pending {
		return nil
	}
	ticket := s.ReviewTicket(row.Task)
	if ticket == "" {
		return nil
	}
	template := cmd.residentLedgerCommand() + " resident review" + residentPickShellFlag("--id", row.Task) +
		residentPickShellFlag("--submission", string(ticket)) + " --by '<reviewer-seat>' --family '<different-family>'"
	takeBody := cmd.residentTakePendingBodyCommand(row.Task, ticket)
	const decision = "An independent reviewer from a different family must give their own verdict. Replace <verdict-flag> with exactly one of --approve or --reject."
	const fill = " --reason '<actual-verdict>' <verdict-flag>"
	if row.Question.MaterialChecker != "" {
		return &residentReviewGuide{
			Mode:            "native",
			CommandTemplate: template + fill,
			TakeBodyCommand: takeBody,
			Instructions:    "Native verification replays the bound manifest in this volume. Do not pass --exit, --stdout, or --contract. " + decision,
		}
	}
	guide := &residentReviewGuide{
		Mode:            "external",
		CommandTemplate: template + " --exit <actual-exit-code> --stdout '<original-stdout-file-path>'" + fill,
		TakeBodyCommand: takeBody,
		Instructions: "External verification remains external even without a pinned contract; this volume does not run it for you. Extract the exact submission body bytes and independently verify them against the task. " +
			"Whether approving or rejecting, supply the actual exit code and point --stdout at the verifier's original stdout file. It must be exactly one UTF-8 JSON object without a BOM, not an array. Do not rewrite or wrap it. " + decision +
			" The ledger's ohOutputSha256 identifies the entire receipt. Use only the receipt's stdoutSha256 to compare against the original bytes of the supplied stdout file.",
	}
	if cmd.residentCanMatchInputs(s, row) {
		guide.InputMatchOption = "--" + residentInputMatchFlag
		guide.Instructions += " When approving, you may add " + guide.InputMatchOption + ". Have the verifier compute SHA-256 from the original and body bytes it actually reads; do not copy hashes from the manifest. " +
			"Compare independently against task.task, task.submissionRef, submissionMaterial.originalSha256, and submissionMaterial.bodySha256 in the pending-review JSON. " +
			"The original stdout must report taskId, submissionRef, originalSha256, bodySha256, verifierSha256, ok:true, and a nonempty checks array of assertion names at the top level. engineSha256 is optional. This checks the declared inputs only; it does not prove what the program read."
	}
	return guide
}

func (cmd command) residentPendingReviewCommand(s oh.Snapshot, task string) string {
	base := cmd.residentLedgerCommand() + " resident"
	command := residentPickReadCommand(base, "pending-review", task)
	if ticket := s.ReviewTicket(task); cmd.materialOnly && ticket != "" {
		command += residentPickShellFlag("--submission", string(ticket))
	}
	return command
}

func (cmd command) residentTakePendingBodyCommand(task string, ticket oh.Ref) string {
	return cmd.residentLedgerCommand() + " resident extract --id " + residentShellArg(task) +
		" --kind body --submission " + residentShellArg(string(ticket)) + " --out " + residentPromptNewFile()
}

func residentPromptNewFile() string {
	return residentPromptPath("Enter the absolute path to the new output file")
}

func residentPromptPath(prompt string) string {
	if runtime.GOOS == "windows" {
		return "(Read-Host " + residentShellArg(prompt) + ")"
	}
	return `"$(printf '%s: ' ` + residentShellArg(prompt) + ` >&2; IFS= read -r oh_path && printf '%s' "$oh_path")"`
}
