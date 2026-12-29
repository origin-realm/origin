package main

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentPickReturnHint = "Returned for another look. Read the task handoff to learn why, then explicitly select it with --id or --pick if appropriate."
const residentNextReturned = "The first task was returned for another look. --next neither claims it nor skips to the next task. Read the task handoff to learn why, then select explicitly."

const residentOriginalSHA256Option = "original-sha256"

const residentPickSelectionHint = "Use claim --pick <selection-ticket> to claim the task you selected."
const residentPickModelHint = "You can omit --model when browsing, but claiming requires the actual model version. If nextClaim.command is shown here, <version> is a placeholder, so do not run it as-is. Run the same next query with --model and the actual version. If the task is still available, check the volume and task ID before using that item's command to claim it."

type residentPickChoice struct {
	resident.ClaimChoice
	Command       string `json:"command,omitempty"`
	ShortCommand  string `json:"shortCommand,omitempty"`
	ResumeCommand string `json:"resumeCommand,omitempty"`
	ReturnHint    string `json:"returnHint,omitempty"`
}

type residentPickItem struct {
	Task        string               `json:"task"`
	Words       string               `json:"words"`
	Claim       oh.Ref               `json:"claimRef,omitempty"`
	Submission  oh.Ref               `json:"submissionRef,omitempty"`
	Command     string               `json:"command"`
	ReviewGuide *residentReviewGuide `json:"reviewGuide,omitempty"`
	ReturnHint  string               `json:"returnHint,omitempty"`
}

type residentPickBlocked struct {
	Task  string   `json:"task"`
	Why   string   `json:"why"`
	Needs []string `json:"needs,omitempty"`
}

type residentPickView struct {
	Digest           string                `json:"digest"`
	Held             []residentPickItem    `json:"held,omitempty"`
	Waiting          []residentPickItem    `json:"waitingForReview,omitempty"`
	Reviews          []residentPickItem    `json:"independentReviews,omitempty"`
	Next             *residentPickItem     `json:"nextClaim,omitempty"`
	NoClaim          string                `json:"noClaim,omitempty"`
	Blocked          []residentPickBlocked `json:"unavailable,omitempty"`
	Available        []residentPickChoice  `json:"availableClaims"`
	Meaning          string                `json:"meaning"`
	AmendmentNotices []residentAmendNotice `json:"amendmentNotices,omitempty"`
	AmendmentMeaning string                `json:"amendmentMeaning,omitempty"`
}

// Only the unconditioned explicit read includes advisory notices. Claim
// selection never uses those notices to resolve a ticket or the first item.
func (cmd command) writeResidentPick(ctx context.Context, s oh.Snapshot, by oh.Actor, model string, original oh.Ref) error {
	var view residentPickView
	if original == "" {
		view = cmd.residentPick(s, by)
		notices, err := cmd.residentAmendNotices(ctx, s)
		if err != nil {
			view.AmendmentMeaning = "Amendment notices could not be verified. The ordinary claim suggestions below still use the original tickets."
		} else if len(notices) != 0 {
			view.AmendmentNotices = notices
			view.AmendmentMeaning = resident.AmendmentBoundary
		}
	} else {
		view = cmd.residentPickForOriginal(s, by, original)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if model != "" {
		base := cmd.residentLedgerCommand() + " resident"
		for i := range view.Available {
			item := &view.Available[i]
			item.setClaimCommands(base, s, by, model, original)
			item.ResumeCommand = residentPickReadCommand(base, "handoff", item.Task)
		}
		if view.Next != nil {
			view.Next.Command = residentPickClaimCommand(base, "--next", s.Digest, by, model)
		}
	} else if len(view.Available) != 0 {
		view.Meaning = strings.Replace(view.Meaning, residentPickSelectionHint, residentPickModelHint, 1)
	}
	if slices.ContainsFunc(view.Available, func(choice residentPickChoice) bool { return choice.ResumeCommand != "" }) &&
		cmd.liveVerdictScope(s) && resident.OrdinaryMaterialWork(s) {
		view.Meaning += " If disconnected or the volume head changes unexpectedly, first use your original selection's resumeCommand to read the claim ticket, submission ticket, or verdict. Do not claim, submit, or review again."
	}
	return cmd.write(view)
}

func (item *residentPickChoice) setClaimCommands(base string, s oh.Snapshot, by oh.Actor, model string, original oh.Ref) {
	item.Command = residentPickClaimCommand(base, "--pick", item.Ticket, by, model)
	if original != "" {
		item.Command += residentPickShellFlag("--"+residentOriginalSHA256Option, string(original))
	}
	if row, ok := s.RowAt(len(s.Log), item.Task); ok && row.Question.MaterialChecker == "" {
		item.ShortCommand = item.Command + residentShortOption
	}
}

func residentPickClaimCommand(base, selection, ticket string, by oh.Actor, model string) string {
	command := base + " claim" + residentPickShellFlag(selection, ticket) +
		residentPickShellFlag("--by", by.Name) + residentPickShellFlag("--family", by.Family)
	if model == "" {
		return command + " --model <version>"
	}
	return command + residentPickShellFlag("--model", model)
}

func residentPickReadCommand(base, action, task string) string {
	return base + " " + action + residentPickShellFlag("--id", task)
}

// Inline dash-prefixed values so write and selection flag checks read them as values.
func residentPickShellFlag(flag, value string) string {
	if strings.HasPrefix(value, "-") {
		return " " + flag + "=" + residentShellArg(value)
	}
	return " " + flag + " " + residentShellArg(value)
}

func (cmd command) residentPick(s oh.Snapshot, by oh.Actor) residentPickView {
	return cmd.residentPickFromChoices(s, by, "", resident.ClaimChoices(s, by))
}

func (cmd command) residentPickForOriginal(s oh.Snapshot, by oh.Actor, original oh.Ref) residentPickView {
	return cmd.residentPickFromChoices(s, by, original, resident.ClaimChoicesForOriginal(s, by, original))
}

func (cmd command) residentPickFromChoices(s oh.Snapshot, by oh.Actor, original oh.Ref, choices []resident.ClaimChoice) residentPickView {
	view := residentPickView{Digest: s.Digest, Available: make([]residentPickChoice, len(choices)),
		Meaning: "These are read-only suggestions. A public seat name is not proof of identity. A submission of yours awaits another reviewer. Independent review suggestions neither reserve a task nor perform a review. " + residentPickSelectionHint}
	base := cmd.residentLedgerCommand() + " resident"
	available := make(map[string]bool, len(choices))
	for i, choice := range choices {
		available[choice.Task] = true
		view.Available[i].ClaimChoice = choice
	}
	var handoffRows []oh.Row
	for _, row := range s.Rows() {
		if available[row.Task] {
			if row.Status == oh.Blocked {
				handoffRows = append(handoffRows, row)
			}
			continue
		}
		if !resident.IsQuestion(row.Question) || row.Question.Material == "" {
			continue
		}
		if original != "" && row.Question.Material != original &&
			(row.Claim == nil || !sameResidentActor(row.Claim.By, by)) {
			continue
		}
		item := residentPickItem{Task: row.Task, Words: resident.ClaimHint(row.Question.Words)}
		blocked := residentPickBlocked{Task: row.Task}
		switch {
		case row.Claim != nil:
			if sameResidentActor(row.Claim.By, by) {
				item.Claim = row.ClaimRef
				item.Command = base + " handoff --id " + residentShellArg(row.Task)
				handoffRows = append(handoffRows, row)
				view.Held = append(view.Held, item)
				continue
			}
			blocked.Why = "Another holder has the claim"
		case row.Status == oh.Pending && row.Submission != nil:
			if original != "" && !sameResidentActor(row.Submission.By, by) {
				continue // An original filter is for claiming, not a review eligibility result.
			}
			item.Submission = s.ReviewTicket(row.Task)
			item.Command = cmd.residentPendingReviewCommand(s, row.Task)
			review := oh.Entry{Task: row.Task, Verification: &oh.Verification{
				Submission: item.Submission, Commit: row.Submission.Commit, Tree: row.Submission.Tree,
				By: by, DecidedBy: by.Name}}
			switch {
			case sameResidentActor(row.Submission.By, by):
				view.Waiting = append(view.Waiting, item)
				continue
			case item.Submission != "" && s.ReviewIndependent(review):
				if guide := cmd.residentReviewGuide(s, row); guide != nil {
					// Keep the preview's commands; the exact pending read explains how to verify this ticket.
					guide.Instructions = "Open this pending review ticket first, then follow its instructions to review it independently."
					item.ReviewGuide = guide
				}
				view.Reviews = append(view.Reviews, item)
				continue
			}
			blocked.Why = "There is no eligible independent review ticket, or this seat is not independent of the material's author"
		case row.Status == oh.Passed:
			blocked.Why = "Already passed"
		default:
			switch why := s.ClaimRefusal(row.Task, by); why {
			case "":
				// A separate global gate, such as work already in hand,
				// may withhold otherwise eligible rows from this preview.
				continue
			case "volume-intake-closed", "unsupported-legacy-entry":
				blocked.Why = "This volume is not issuing new claims"
			case "not-released":
				blocked.Why = "The volume has not been released"
			case "family-not-released":
				blocked.Why = "The release does not authorize this family"
			case "dependency-not-passed":
				blocked.Why, blocked.Needs = "A prerequisite has not passed, is no longer valid, or is not registered", row.Question.Needs
			default:
				blocked.Why = why
			}
		}
		view.Blocked = append(view.Blocked, blocked)
	}
	returned := residentPreviewReturns(s, handoffRows)
	for i := range view.Available {
		item := &view.Available[i]
		if returned[item.Task] {
			item.ReturnHint = residentPickReturnHint
			if original != "" {
				item.ReturnHint = "Returned for another look. Read the task handoff to learn why. Once confirmed, use this item's claim selection ticket for the original."
			}
			item.ResumeCommand = residentPickReadCommand(base, "handoff", item.Task)
		}
	}
	for i := range view.Held {
		if returned[view.Held[i].Task] {
			view.Held[i].ReturnHint = residentShiftHint
		}
	}
	if len(view.Held) != 0 {
		view.NoClaim = "You already hold an unsubmitted claim. Open its handoff first"
	} else if len(view.Available) == 0 {
		view.NoClaim = "No materials tasks are currently available to claim"
		if original != "" {
			view.NoClaim = "No matching tasks are available to claim in this volume"
		}
	} else if original != "" {
		view.Meaning += " When filtering by original, use only the selected item's --pick with the same --original-sha256. Do not use --next."
	} else if first := view.Available[0]; first.ReturnHint != "" {
		view.Meaning += " " + residentNextReturned
	} else {
		view.Next = &residentPickItem{Task: first.Task, Words: first.Hint,
			Command: residentPickClaimCommand(base, "--next", s.Digest, by, "")}
		view.Meaning += " Use claim --next to claim the first task only if the volume head still matches. --model is still required."
	}
	return view
}

func sameResidentActor(a, b oh.Actor) bool {
	// Use the same normalization as the ledger's actor and family keys.
	identity := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	return identity(a.Name) == identity(b.Name) && identity(a.Family) == identity(b.Family)
}

func registerResidentOriginalSHA256(f *flag.FlagSet, original *oh.Ref) {
	f.Func(residentOriginalSHA256Option, "Full 64-digit hexadecimal SHA-256 of the original. Lists only matching claimable tasks. To claim one, use --pick from the same filter", func(value string) error {
		ref := oh.Ref(strings.ToLower(value))
		if !rules.ValidRef(ref) {
			return fmt.Errorf("--%s requires the full 64-digit hexadecimal SHA-256 of the original", residentOriginalSHA256Option)
		}
		*original = ref
		return nil
	})
}

func residentClaimSelectionFlag(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	switch name {
	case "--next", "-next", "--pick", "-pick", "--" + residentOriginalSHA256Option, "-" + residentOriginalSHA256Option:
		return true
	}
	return false
}

// The legacy parser accepts a flag-looking token as a string value. These two
// actions require unambiguous intent: a literal leading dash must use '='.
func validateResidentPickFlags(f *flag.FlagSet, args []string) error {
	seen := make(map[string]bool)
	for i := 0; i < len(args); i++ {
		option, value, inline := strings.Cut(args[i], "=")
		name := strings.TrimPrefix(strings.TrimPrefix(option, "-"), "-")
		if !strings.HasPrefix(option, "-") || f.Lookup(name) == nil {
			err := fmt.Errorf("Option %q is not accepted", option)
			if misplacedMaterialWriteReceiptOption(f.Name(), option) {
				return misplacedMaterialWriteReceipt(err)
			}
			return err
		}
		if seen[name] {
			return fmt.Errorf("Do not specify --%s more than once", name)
		}
		seen[name] = true
		if !inline {
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
				return fmt.Errorf("--%s needs a value. If the value begins with a hyphen, use --%s=value", name, name)
			}
			i++
			value = args[i]
		}
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("--%s requires a nonempty value", name)
		}
	}
	return nil
}

func residentNextConflict(err error) error {
	return fmt.Errorf("The next claim conflicted or its conditions no longer match. Run resident next again; no alternative was claimed: %w", err)
}
