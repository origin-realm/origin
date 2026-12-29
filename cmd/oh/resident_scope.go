package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const residentScopeUsage = "Use the bare double-dash flag --work-scope, without a value (not -work-scope or --work-scope=value). It reads only ledgers listed in work-scope.txt next to the executable and grants no permission.\n" +
	"Find work or independent reviews: oh --work-scope resident next --by=SEAT --family=FAMILY [--model=ACTUAL_VERSION] [--original-sha256=FULL_SOURCE_FINGERPRINT]\n" +
	"Resume past work: oh --work-scope resident handoff --by=SEAT [--family=FAMILY] [--view short]. Do not mix other global options.\n" +
	"View one explicitly shared ledger: oh --work-scope resident (no other options)\n" +
	residentKeptWalkHint + "\n" +
	"If you already claimed a task, check it using the resume command above with the original seat name and family and --view short. Do not claim again. The read-only command for past tasks is available only with a current claim in an ordinary shared ledger.\n" +
	"Use your assigned seat for --by, actual model family (not the vendor) for --family, and actual version for --model. If unsure, verify the assignment; do not try claiming under another name."

var residentScopeAnchor = regexp.MustCompile(resident.WorkScopePrefixPattern)

type residentScopeVolume struct {
	cmd  command
	book resident.WorkScopeBook
	head oh.Snapshot
}

func newResidentScopeVolume(program string, book resident.WorkScopeBook) residentScopeVolume {
	return residentScopeVolume{book: book, cmd: command{
		dir: book.Path, parentDir: book.Parent, materialOnly: true, explicitLedger: true, executable: filepath.Clean(program),
	}}
}

type residentScopeMenuWriter func([]byte) (int, error)

func (write residentScopeMenuWriter) Write(p []byte) (int, error) { return write(p) }

func runResidentScope(ctx context.Context, args []string, output io.Writer, executable func() (string, error)) (err error) {
	if len(args) == 0 || args[0] != "resident" && args[0] != "tasks" {
		return errors.New(residentScopeUsage)
	}
	if args[0] == "resident" && len(args) >= 2 && args[1] == "browse" {
		return runResidentKeptWalk(ctx, args[2:], output, executable)
	}
	menu := args[0] == "resident" && len(args) == 1
	menuOutputStarted := false
	if menu {
		defer func() {
			if err != nil && !menuOutputStarted {
				err = fmt.Errorf("%w\n%s", err, residentKeptWalkWayfinding)
			}
		}()
	}
	var actor residentScopeActor
	var tasks *scopedTaskOptions
	next := false
	if args[0] == "tasks" {
		options, err := parseScopedTaskOptions(args[1:])
		if err != nil {
			return err
		}
		tasks, actor.by = &options, options.by
	} else if !menu {
		action := args[1]
		if action != "handoff" && action != "next" {
			return errors.New(residentScopeUsage)
		}
		next = action == "next"
		var err error
		actor, err = parseResidentScopeActor(args[2:], action)
		if err != nil {
			return err
		}
	}
	if executable == nil {
		return errors.New("Could not locate the local executable for the work scope")
	}
	program, err := executable()
	if err != nil {
		return errors.New("Could not locate the local executable for the work scope")
	}
	scope, err := resident.ReadWorkScope(program)
	if err != nil {
		return err
	}
	if menu || tasks != nil {
		if _, err := scope.SharedBook(); err != nil {
			return err
		}
	}
	if tasks != nil && tasks.scopePin != scope.ConfigFingerprint() {
		return errScopedTaskStale
	}
	books := scope.Books()
	volumes := make([]residentScopeVolume, len(books))
	for i, book := range books {
		volumes[i] = newResidentScopeVolume(program, book)
	}
	var selection residentResumeSelection
	alias := false
	firstMaterial := make(map[string]bool, len(volumes))
	for i := range volumes {
		if err := ctx.Err(); err != nil {
			return err
		}
		v := &volumes[i]
		v.cmd.initializeLedger(nil)
		s, _, err := v.cmd.stageScoped(ctx, false, true, "")
		if err != nil {
			return fmt.Errorf("Work scope line %d does not point to a verifiable current material ledger; no ledger was selected", i+1)
		}
		prefix, err := scope.CheckBook(i, s)
		if prefix != "" {
			// Identical generic releases do not establish a common material history.
			if firstMaterial[prefix] {
				return fmt.Errorf("The material task prefix on work scope line %d is shared with another ledger; no ledger was selected", i+1)
			}
			firstMaterial[prefix] = true
		}
		if err != nil {
			return err
		}
		if next {
			for _, record := range s.Log {
				if record.Rejection != "" {
					continue
				}
				signer, _ := residentResumeSigner(record.Entry)
				// handoff matches exact registered spelling; pick accepts the ledger's
				// normalized actor. Never expose new work across that disagreement.
				alias = alias || signer != actor.by && sameResidentActor(signer, actor.by)
			}
		}
		v.head = s
		if tasks != nil && tasks.digest != s.Digest {
			return errScopedTaskStale
		}
		if menu {
			continue // The existing menu does the whole-book material check.
		}
		if _, err := resident.Check(ctx, v.cmd.dir, s); err != nil {
			return fmt.Errorf("Could not verify material evidence for work scope line %d; no ledger was selected", i+1)
		}
		selection.scan(i, s, actor.by)
	}
	checkUnchanged := func() error {
		for i, v := range volumes {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !v.unchanged(ctx) {
				return fmt.Errorf("Work scope line %d changed during the check; rerun handoff", i+1)
			}
		}
		if err := scope.ConfigUnchanged(); err != nil {
			return err
		}
		return ctx.Err()
	}
	if menu || tasks != nil {
		v := volumes[0]
		publishing := false
		// Recheck scope at the write boundary, after encoding the projection
		// but before publishing any bytes.
		v.cmd.stdout = residentScopeMenuWriter(func(p []byte) (int, error) {
			if publishing {
				return 0, errors.New("An attempt to display the full ledger menu was already made")
			}
			publishing = true
			if err := checkUnchanged(); err != nil {
				return 0, err
			}
			menuOutputStarted = true
			n, err := output.Write(p)
			if err == nil && n != len(p) {
				err = io.ErrShortWrite
			}
			return n, err
		})
		if tasks != nil {
			view, chosen := selection.choose()
			if view.State != "held" || chosen.row.ClaimRef != tasks.claim {
				return errScopedTaskNotHeld
			}
			base := v.scopedTaskCommand(scope, chosen.row)
			if base == "" {
				return errScopedTaskNotHeld
			}
			return v.cmd.writeScopedTasks(ctx, v.head, *tasks, base)
		}
		err := v.cmd.residentMenu(ctx, v.head, true, false)
		if err != nil && !publishing {
			return errors.New("Could not verify the full menu for the work scope; no materials were returned")
		}
		return err
	}
	view, chosen := selection.choose()
	view.Matches = nil // No other volume's task or verdict belongs in this result.
	switch view.State {
	case "ambiguous-name":
		// The existing single-volume phrasing says no archive was opened.
		view.Meaning = residentResumeMeaning + " This name was registered for more than one family. No materials were returned. If you know the registered family, retry with --family."
	case "multiple":
		view.Meaning += " More than one active claim or pending review is in scope. No ledger was selected and no materials were returned. Check your work scope."
	case "finished":
		view.Meaning += " The work matching this seat already has a disposition and is not awaiting a review. Do not resubmit it. Source materials are not listed here."
	case "no-current-work":
		view.Meaning += " Multiple past records were found, with no single item to resume. This does not mean all of them are resolved. Check the original submission references and do not resubmit."
	case "no-match":
		view.Meaning += " No work was found for this seat in the current scope. Check the original registered seat name, family, and scope."
	}
	var browseCommand string
	if actor.short && view.State == "held" {
		browseCommand = volumes[chosen.volume].scopedTaskCommand(scope, chosen.row)
	}
	var nextView residentScopeNextView
	if next {
		nextView = residentScopeNext(volumes, selection, view, chosen, alias, actor)
	} else if chosen.row.Task != "" {
		v := &volumes[chosen.volume]
		work, err := v.cmd.readResidentResume(ctx, v.head, chosen.row, actor.short)
		if err != nil {
			if errors.Is(err, errResidentShortNative) {
				return err
			}
			return errors.New("Could not recheck the selected work; no materials were returned")
		}
		if work.SubmitGuide != nil && work.NextCommand != work.SubmitGuide.Command {
			work.SubmitGuide = nil // Retry/draft instructions take precedence.
		}
		view.Work = &work
		if actor.short {
			view.Meaning += " " + residentShortMeaning
		}
	}
	// Assemble the legacy views before the same final check, then write the
	// frozen projection without scanning the books again.
	if err := checkUnchanged(); err != nil {
		return err
	}
	writer := command{stdout: output}
	if next {
		return writer.write(nextView)
	}
	if browseCommand != "" {
		return writer.write(struct {
			residentResumeView
			BrowseTasksCommand string `json:"browseTasksCommand"`
		}{view, browseCommand})
	}
	return writer.write(view)
}

type residentScopeActor struct {
	by             oh.Actor
	model          string
	originalSHA256 oh.Ref
	short          bool
}

func parseResidentScopeActor(args []string, action string) (residentScopeActor, error) {
	next := action == "next"
	flags := flag.NewFlagSet("resident "+action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var actor residentScopeActor
	flags.StringVar(&actor.by.Name, "by", "", "")
	flags.StringVar(&actor.by.Family, "family", "", "")
	if next {
		flags.StringVar(&actor.model, "model", "", "")
		registerResidentOriginalSHA256(flags, &actor.originalSHA256)
	} else {
		registerResidentShortView(flags, &actor.short)
	}
	if err := validateResidentPickFlags(flags, args); err != nil {
		return residentScopeActor{}, err
	}
	if err := parse(flags, args); err != nil {
		return residentScopeActor{}, err
	}
	if actor.by.Name == "" || (next && actor.by.Family == "") {
		return residentScopeActor{}, errors.New(residentScopeUsage)
	}
	if !next {
		// handoff keeps its existing --by-first order and double-dash options.
		first, _, _ := strings.Cut(args[0], "=")
		if first != "--by" {
			return residentScopeActor{}, errors.New(residentScopeUsage)
		}
		for _, arg := range args[1:] {
			if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") {
				return residentScopeActor{}, errors.New(residentScopeUsage)
			}
		}
	}
	return actor, nil
}

type residentScopeNextView struct {
	State      string                 `json:"state"`
	Meaning    string                 `json:"meaning"`
	Work       *residentScopeWork     `json:"work,omitempty"`
	Volumes    []residentScopeChoices `json:"volumes,omitempty"`
	BrowseHint string                 `json:"browseHint,omitempty"`
}

type residentScopeWork struct {
	Pin         string `json:"pin"`
	Digest      string `json:"digest"`
	Task        string `json:"task"`
	NextCommand string `json:"nextCommand"`
}

type residentScopeChoices struct {
	Pin       string                `json:"pin"`
	Digest    string                `json:"digest"`
	Available []residentPickChoice  `json:"availableClaims,omitempty"`
	Reviews   []residentScopeReview `json:"independentReviews,omitempty"`
}

type residentScopeReview struct {
	Task            string `json:"task"`
	Hint            string `json:"hint"`
	Submission      oh.Ref `json:"submissionRef"`
	Command         string `json:"command"`
	TakeBodyCommand string `json:"takeBodyCommand"`
}

func residentScopeNext(volumes []residentScopeVolume, selection residentResumeSelection, view residentResumeView, chosen residentResumeCandidate, alias bool, actor residentScopeActor) residentScopeNextView {
	result := residentScopeNextView{State: view.State, Meaning: view.Meaning}
	if alias {
		result.State = "ambiguous-name"
		result.Meaning = residentResumeMeaning + " The seat name or family does not match the ledger spelling. Retry with the original registered spelling. No work was returned."
		return result
	}
	if view.State == "ambiguous-name" || view.State == "multiple" {
		return result
	}
	if chosen.row.Task != "" {
		volume := volumes[chosen.volume]
		base := volume.cmd.residentLedgerCommand() + " resident"
		next := residentPickReadCommand(base, "handoff", chosen.row.Task)
		if view.State == "waiting-for-review" {
			next = volume.cmd.residentPendingReviewCommand(volume.head, chosen.row.Task)
		}
		result.Work = &residentScopeWork{Pin: volume.book.Prefix, Digest: volume.head.Digest, Task: chosen.row.Task,
			NextCommand: next}
		return result
	}
	if len(selection.rejected) > 1 {
		result.State = "multiple"
		result.Meaning += " Multiple past items were found in scope, with no single item to resume. No ledger was selected."
		return result
	}
	result.State = "no-choices"
	var hasAvailable bool
	for _, volume := range volumes {
		base := volume.cmd.residentLedgerCommand() + " resident"
		choices := residentScopeChoices{Pin: volume.book.Prefix, Digest: volume.head.Digest}
		pick := volume.cmd.residentPickForOriginal(volume.head, actor.by, actor.originalSHA256)
		choices.Available = pick.Available
		hasAvailable = hasAvailable || len(choices.Available) != 0
		for i := range choices.Available {
			item := &choices.Available[i]
			item.ResumeCommand = residentPickReadCommand(base, "handoff", item.Task)
			if actor.model != "" {
				item.setClaimCommands(base, volume.head, actor.by, actor.model, actor.originalSHA256)
			}
		}
		for _, item := range pick.Reviews {
			if item.ReviewGuide == nil || item.ReviewGuide.TakeBodyCommand == "" {
				continue
			}
			choices.Reviews = append(choices.Reviews, residentScopeReview{Task: item.Task, Hint: item.Words, Submission: item.Submission,
				Command: item.Command, TakeBodyCommand: item.ReviewGuide.TakeBodyCommand})
		}
		if len(choices.Available) != 0 || len(choices.Reviews) != 0 {
			result.State = "choices"
			result.Volumes = append(result.Volumes, choices)
		}
	}
	if result.State == "no-choices" {
		result.BrowseHint = residentKeptWalkHint
		if actor.originalSHA256 != "" {
			result.Meaning += " No matching claimable tasks were found in this work scope."
		} else {
			result.Meaning += " No candidates were offered to this seat. The ledger may still have tasks. Check the release scope and your actual family."
		}
	} else {
		if actor.originalSHA256 == "" {
			result.Meaning += " These claims and independent reviews are options, not a queue, reservation, or review on your behalf."
		} else {
			result.Meaning += " Only claimable tasks matching the source material are listed. Choosing one does not reserve it."
		}
		if hasAvailable && actor.model == "" {
			result.Meaning += " " + residentPickModelHint
		}
	}
	return result
}

func residentScopeLocalPath(path string) bool { return resident.ScopeLocalPath(path) }

func residentScopeDirectory(path string) (string, os.FileInfo) {
	return resident.ScopeDirectory(path)
}

func residentScopeFileInfo(path string, directory bool) os.FileInfo {
	return resident.ScopeFileInfo(path, directory)
}

func residentScopeRegularFile(info os.FileInfo) bool { return resident.ScopeRegularFile(info) }

func (v residentScopeVolume) unchanged(ctx context.Context) bool {
	return v.book.Unchanged() && ctx.Err() == nil && v.cmd.residentHeadUnchanged(v.head)
}

func (cmd command) residentHeadUnchanged(head oh.Snapshot) bool {
	// Replay on the same ledger: timeline rechecks exact current bytes under
	// read ownership and can reuse its verified physical replay. This only
	// checks the view before publication; it does not reserve future writes.
	now, replayErr, volumeErr := cmd.replayScoped()
	return replayErr == nil && volumeErr == nil && now.HistoricalRefusal() == "" &&
		now.Digest == head.Digest && len(now.Log) == len(head.Log)
}

// Explicit single-volume commands and the scope use the same native checks
// and continuation constructor.
func (cmd *command) initializeLedger(diagnostic io.Writer) {
	checks := map[string]oh.Check{}
	for name, check := range counter.Registry(cmd.dir, counter.LedgerJudge, "") {
		checks[name] = check
	}
	cmd.initializeLedgerWithChecks(diagnostic, checks)
}

func (cmd *command) initializeLedgerWithChecks(diagnostic io.Writer, checks map[string]oh.Check) {
	var err error
	cmd.materialChecks, err = resident.FixedNativeMaterialChecks()
	// A bad native binding must not prevent manual volumes from opening.
	if err != nil && diagnostic != nil {
		fmt.Fprintln(diagnostic, "oh:", err)
	}
	cmd.ledger = oh.NewLedger(cmd.dir, checks).WithMaterialChecks(cmd.materialChecks)
	if cmd.parentDir != "" {
		cmd.ledger = oh.NewContinuationLedger(cmd.dir, oh.NewLedger(cmd.parentDir))
	}
}
