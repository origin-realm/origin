// Command oh keeps acceptance for one Git repository in an ORIGIN ledger.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/origin-realm/origin/cmd/oh/house"
	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type command struct {
	repo                 gitRepo
	ledger               *oh.Ledger
	dir                  string
	parentDir            string
	explicitLedger       bool
	missingDefaultLedger bool
	executable           string
	at                   string
	stdout               io.Writer
	materialOnly         bool
	materialChecks       map[string]oh.MaterialCheck
	writeReceipt         *materialWriteStatus
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	args := os.Args[1:]
	if err := runWithInput(ctx, args, os.Stdout, os.Stderr, os.Executable, os.Stdin); err != nil {
		if !usesMaterialWriteReceipt(args) {
			fmt.Fprintln(os.Stderr, "oh:", err)
		}
		os.Exit(house.ExitCode(err))
	}
}

func run(ctx context.Context, args []string, output, diagnostic io.Writer) error {
	return runWithExecutable(ctx, args, output, diagnostic, nil)
}

func runWithExecutable(ctx context.Context, args []string, output, diagnostic io.Writer, executable func() (string, error)) error {
	return runWithInput(ctx, args, output, diagnostic, executable, nil)
}

func runWithInput(ctx context.Context, args []string, output, diagnostic io.Writer, executable func() (string, error), input io.Reader) error {
	if !usesMaterialWriteReceipt(args) {
		return runCommand(ctx, args, output, diagnostic, executable, nil, input)
	}
	status := materialWriteUnknown
	err := runCommand(ctx, args[1:], output, io.Discard, executable, &status, input)
	if err != nil {
		status.report(diagnostic)
	}
	return err
}

func runCommand(ctx context.Context, args []string, output, diagnostic io.Writer, executable func() (string, error), writeReceipt *materialWriteStatus, input io.Reader) error {
	global := flag.NewFlagSet("oh", flag.ContinueOnError)
	global.SetOutput(diagnostic)
	global.Usage = func() {
		fmt.Fprintln(global.Output(), keptMaterialStartHelp)
		fmt.Fprintln(global.Output(), "\nUsage of oh:")
		fmt.Fprintln(global.Output(), residentCarryReadHelp)
		global.PrintDefaults()
	}
	repo := global.String("repo", ".", "Git repository")
	dir := global.String("ledger", "", "ledger directory (default: inside the Git directory)")
	at := global.String("at", "HEAD", "commit used to compare watched paths")
	materialOnly := global.Bool("material", false, "Use a standalone local material volume without Git (requires --ledger)")
	scope := false
	global.BoolFunc("work-scope", residentScopeUsage, func(value string) error {
		if scope || value != "true" {
			return errors.New(residentScopeUsage)
		}
		scope = true
		return nil
	})
	var parentDir string
	global.Func("parent-volume", "Sealed material volume bound to this continuation volume (verify read-only; never write to it)", func(path string) error {
		if parentDir != "" || strings.TrimSpace(path) == "" {
			return errors.New("Specify --parent-volume exactly once with a nonempty path")
		}
		parentDir = path
		return nil
	})
	if writeReceipt == nil && len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		global.SetOutput(output)
		global.Usage()
		fmt.Fprintln(global.Output(), originalReplayUsage)
		return nil
	}
	// A malformed summary must not echo a flag value, even if it looks like an original lookup.
	maskSummaryError := false
	if writeReceipt == nil {
		for i := 1; i < len(args); i++ {
			if args[i-1] == "resident" && args[i] == "summary" {
				maskSummaryError = true
				break
			}
		}
	}
	var originalDiagnostic bytes.Buffer
	regularDiagnostic := global.Output()
	maskOriginalError := writeReceipt == nil && slices.ContainsFunc(args, originalReplayOption)
	pairRequested := writeReceipt == nil && (slices.Contains(args, "replay") || slices.Contains(args, "inspect")) &&
		slices.ContainsFunc(args, ticketPairOption)
	if maskSummaryError || pairRequested {
		global.SetOutput(io.Discard)
	} else if maskOriginalError {
		global.SetOutput(&originalDiagnostic)
	}
	if err := global.Parse(args); err != nil {
		writeReceipt.set(materialWriteNotStarted)
		if pairRequested {
			return errTicketPairUsage
		}
		if maskOriginalError {
			global.SetOutput(io.Discard)
			// Reparse only to classify the diagnostic, never to dispatch a command.
			for global.Arg(0) != "replay" && global.NArg() > 0 {
				remaining := global.Args()
				_ = global.Parse(remaining)
				if global.NArg() >= len(remaining) {
					break
				}
			}
			if global.Arg(0) == "replay" {
				if _, requested, _ := parseOriginalReplayOptions(global.Args()[1:]); requested {
					return errOriginalReplayUsage
				}
			}
			if !maskSummaryError {
				_, _ = regularDiagnostic.Write(originalDiagnostic.Bytes())
			}
		}
		if maskSummaryError {
			return errReadResidentSummary
		}
		return err
	}
	global.SetOutput(diagnostic)
	if pairRequested && (global.Arg(0) == "replay" || global.Arg(0) == "inspect" || global.NArg() == 0) {
		selected, ok := parseResidentMaterialGlobals(args[:len(args)-global.NArg()], output)
		options := global.Args()
		if !ok || selected.parentDir != "" || global.Arg(0) != "replay" ||
			slices.ContainsFunc(options[1:], residentCarryOption) || slices.ContainsFunc(options[1:], originalReplayOption) {
			return errTicketPairUsage
		}
	} else {
		pairRequested = false
	}
	var explicitLedger, gitFlags bool
	global.Visit(func(f *flag.Flag) {
		explicitLedger = explicitLedger || f.Name == "ledger"
		gitFlags = gitFlags || f.Name == "repo" || f.Name == "at"
	})
	// Restrict receipt mode using the same parsed flags and action tokens as
	// dispatch, before any of the original command branches can run.
	if writeReceipt != nil && (!explicitLedger || strings.TrimSpace(*dir) == "" ||
		!*materialOnly || gitFlags || scope || global.Arg(0) != "resident" ||
		!slices.Contains([]string{"claim", "submit", "review"}, global.Arg(1))) {
		writeReceipt.set(materialWriteNotStarted)
		return errMaterialWriteReceiptUsage
	}
	// A global flag can consume resident as its missing value. Do not infer a Git
	// or default ledger for the remaining summary token.
	if maskSummaryError && global.Arg(0) == "summary" {
		return errReadResidentSummary
	}
	if global.Arg(0) == "resident" && (global.Arg(1) == "keep" || global.Arg(1) == "original") {
		return runResidentKeptMaterial(ctx, args[:len(args)-global.NArg()], global.Args()[1:], output, executable, input)
	}
	if global.Arg(0) == "resident" && global.Arg(1) == "notes" {
		return readResidentPageNoteSources(ctx, args[:len(args)-global.NArg()], global.Args()[2:], output, executable)
	}
	if global.Arg(0) == "resident" && global.Arg(1) == "summary" {
		return readResidentLedgerSummary(ctx, args[:len(args)-global.NArg()], global.Args()[2:], output)
	}
	if global.Arg(0) == "replay" {
		path, requested, valid := parseOriginalReplayOptions(global.Args()[1:])
		if requested {
			if !valid {
				return errOriginalReplayUsage
			}
			return runOriginalReplay(ctx, args[:len(args)-global.NArg()], path, output)
		}
	}
	if global.Arg(0) == "read-bundle" {
		if args[0] != "read-bundle" {
			return errReadResidentBundleUsage
		}
		return readResidentBundle(ctx, args[1:], output)
	}
	if global.Arg(0) == "counter-check" {
		if len(args) != global.NArg() {
			return errors.New(packedCertificateUsage)
		}
		return runPackedCertificate(ctx, global.Args()[1:], output)
	}
	if global.Arg(0) == "replay" && slices.ContainsFunc(global.Args()[1:], residentCarryOption) {
		return runResidentCarry(ctx, args[:len(args)-global.NArg()], global.Args()[1:], output, executable)
	}
	if scope {
		if args[0] != "--work-scope" || len(args)-global.NArg() != 1 {
			return errors.New(residentScopeUsage)
		}
		return runResidentScope(ctx, global.Args(), output, executable)
	}
	if explicitLedger && strings.TrimSpace(*dir) == "" {
		return errors.New("Specify a nonempty volume path with --ledger; the default volume was not used")
	}
	if global.NArg() == 0 {
		return fmt.Errorf("%s\n\nusage: oh [--repo path] [--ledger path] resident|question|release|claim|submit|review|inspect|tasks|handoff|replay|host|present|packet|pending-review|resident-ledger|tally|read-bundle [options]\nFor material volumes: oh --ledger <volume> --material resident|replay|release\n%s\n\n%s", keptMaterialStartHelp, residentScopeUsage, residentCarryReadHelp)
	}
	verb, options := global.Arg(0), global.Args()[1:]
	if parentDir != "" && (!*materialOnly || !residentContinuationCommand(verb, options)) {
		return errors.New("Use --parent-volume with --material only to read, write, or replay a continuation volume manually; it cannot start another continuation")
	}
	if *materialOnly {
		if !explicitLedger || gitFlags {
			return errors.New("--material requires an explicit --ledger and does not accept --repo or --at")
		}
		if !slices.Contains([]string{"release", "resident", "inspect", "replay", "tasks", "handoff"}, verb) {
			return errors.New("Use release, resident, or a read-only command with a material volume; it cannot be used for Git submission or review")
		}
	}
	if verb == "present" {
		return house.RunPresent(ctx, options, output, diagnostic)
	}
	var reviewFile string
	var reviewTimeout time.Duration
	if verb == "review" {
		flags := flag.NewFlagSet(verb, flag.ContinueOnError)
		flags.SetOutput(diagnostic)
		flags.StringVar(&reviewFile, "review", "", "independent review JSON for the current submission")
		flags.DurationVar(&reviewTimeout, "timeout", 5*time.Minute, "time limit for each check")
		volume := flags.String("volume", "", "house volume with the pending answer")
		if err := parse(flags, options); err != nil {
			return err
		}
		if *volume != "" {
			decision, err := decodeReviewDecision(reviewFile)
			if err != nil {
				return err
			}
			return house.SubmitReview(ctx, *volume, decision, output)
		}
	}
	root, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}
	cmd := command{repo: gitRepo{root: root}, at: *at, dir: *dir, explicitLedger: explicitLedger,
		stdout: output, materialOnly: *materialOnly, writeReceipt: writeReceipt}
	houseRead := (verb == "packet" || verb == "pending-review" || verb == "resident-ledger") && hasVolumeFlag(options)
	standaloneRead := verb == "handoff" || verb == "tasks" || verb == "resident" && residentRead(options)
	if !cmd.materialOnly && verb != "replay" && verb != "tally" && !houseRead && (!standaloneRead || *dir == "") {
		top, err := cmd.repo.run(ctx, "rev-parse", "--show-toplevel")
		if err != nil {
			return err
		}
		cmd.repo.root = strings.TrimRight(string(top), "\r\n")
	}
	// Replay resolves its implicit target after parsing its own options.
	switch {
	case cmd.dir != "":
		cmd.dir, err = filepath.Abs(cmd.dir)
	case verb == "tally" || houseRead:
		cmd.dir = filepath.Join(root, ".git", "oh")
	case verb != "replay":
		cmd.dir, err = cmd.repo.defaultLedgerDirectory(ctx)
	}
	if err != nil {
		return err
	}
	if parentDir != "" {
		cmd.parentDir, err = filepath.Abs(parentDir)
		if err != nil {
			return err
		}
	}
	needsResidentExecutable := verb == "resident" && (cmd.parentDir != "" || residentRead(options) ||
		len(options) > 0 && (options[0] == "continue" || cmd.materialOnly && options[0] == "claim"))
	if needsResidentExecutable && executable != nil {
		cmd.executable, err = executable()
		if err != nil {
			return fmt.Errorf("Could not locate the executable for the current resident command: %w", err)
		}
	}
	if verb == "host" || verb == "packet" || verb == "pending-review" || verb == "resident-ledger" || verb == "tally" {
		return house.Run(ctx, verb, options, cmd.repo.root, cmd.at, filepath.Join(cmd.dir, "house"), output, diagnostic)
	}
	if verb != "replay" && (!standaloneRead || verb == "resident") {
		if err := standaloneVolume(cmd.dir); err != nil {
			return err
		}
	}
	evidenceRequested := (verb == "replay" || verb == "inspect") && slices.ContainsFunc(options, takeEvidenceOption)
	takeRequested := pairRequested || evidenceRequested || (verb == "replay" || verb == "inspect") && slices.ContainsFunc(options, ticketDirectoryOption)
	if !takeRequested && verb != "replay" {
		cmd.initializeLedger(diagnostic)
	}
	flags := flag.NewFlagSet(verb, flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	switch verb {
	case "resident":
		return cmd.resident(ctx, args[:len(args)-global.NArg()], options, diagnostic)
	case "tasks":
		after := flags.String("after", "", "next page after this task ID")
		id := flags.String("id", "", "original question and result for this task ID")
		if err := parse(flags, options); err != nil {
			return err
		}
		if *after != "" && *id != "" {
			return errors.New("--after and --id are mutually exclusive")
		}
		return cmd.tasks(ctx, *after, *id)
	case "handoff":
		if err := parse(flags, options); err != nil {
			return err
		}
		return cmd.handoff(ctx)
	case "question":
		file := flags.String("file", "", "question JSON containing task and question")
		batch := flags.Bool("batch", false, "read an array of questions in one write session")
		next := flags.String("next", "", "start a new volume at this directory after the current volume seals")
		if err := parse(flags, options); err != nil {
			return err
		}
		return cmd.question(ctx, *file, *batch, *next)
	case "release", "claim":
		guide := "JSON containing the release or claim"
		if verb == "release" {
			guide = releaseFileHelp(cmd.materialOnly)
		}
		file := flags.String("file", "", guide)
		if err := parse(flags, options); err != nil {
			return err
		}
		var entry oh.Entry
		if err := decodeFile(*file, &entry); err != nil {
			return err
		}
		if (entry.Claim != nil) != (verb == "claim") || (entry.Release != nil) != (verb == "release") ||
			entry.Question != nil || entry.Submission != nil || entry.Verification != nil || entry.Waste != nil {
			return fmt.Errorf("%s only accepts the matching entry", verb)
		}
		if cmd.materialOnly && entry.Release.MaxUSDCents != 0 {
			return errors.New("Material volumes allow only explicit releases with a zero-dollar budget")
		}
		s, _, err := cmd.stage(ctx, true)
		if err != nil {
			return err
		}
		if verb == "release" && !cmd.materialOnly && hasMaterialQuestions(s) {
			return errors.New("For a material-only volume, use --material release explicitly; only a zero-dollar budget is allowed")
		}
		if verb == "claim" {
			if row, err := lookup(s, entry.Task); err == nil &&
				(resident.IsQuestion(row.Question) || row.Question.Material != "") {
				return errors.New("Use resident claim to get the original and a claim reference for this task")
			}
		}
		_, err = cmd.append(ctx, s, entry)
		return err
	case "submit":
		task := flags.String("id", "", "task ID")
		name := flags.String("by", "", "worker")
		family := flags.String("family", "", "worker's model family")
		rev := flags.String("rev", "HEAD", "committed submission")
		blocked := flags.String("blocked", "", "record why work cannot continue, instead of submitting")
		claim := flags.String("claim", "", "current claimRef if the volume was released")
		if err := parse(flags, options); err != nil {
			return err
		}
		return cmd.submit(ctx, *task, *rev, oh.Actor{Name: *name, Family: *family}, *blocked, oh.Ref(*claim))
	case "review":
		review, err := decodeReviewDecision(reviewFile)
		if err != nil {
			return err
		}
		return cmd.verify(ctx, review, reviewTimeout)
	case "inspect", "replay":
		var replay replayOptions
		var require string
		if takeRequested {
			if verb != "replay" || !cmd.materialOnly || cmd.parentDir != "" {
				return errTicketDirectoryUsage
			}
			flags.SetOutput(io.Discard)
		}
		if evidenceRequested && !singleTakeEvidenceFlag(options) {
			return errEvidenceTakeFlags
		}
		if verb == "replay" {
			registerReplayOptions(flags, cmd.materialOnly, &replay)
		} else {
			flags.BoolVar(&replay.log, "log", false, "show entries, uses, verdicts and refusals")
			flags.StringVar(&require, "require", "", "only succeed for a passed task on the exact clean checkout")
		}
		if err := parse(flags, options); err != nil {
			if pairRequested {
				return errTicketPairUsage
			}
			if takeRequested {
				return errTicketDirectoryUsage
			}
			if replay.submissionCount > 0 && flags.NArg() > 0 {
				return errors.New("Replay by ticket does not accept extra positional arguments; supply exactly one complete submission ticket")
			}
			return err
		}
		submission, submissionCount := replay.submission, replay.submissionCount
		directory, directoryCount, takeEvidence := replay.directory, replay.directoryCount, replay.takeEvidence
		if pairRequested && (flags.NFlag() != 3 || replay.upstreamCount != 1 || directoryCount != 1 || directory == "" ||
			submissionCount != 1 || !rules.ValidRef(submission) || !rules.ValidRef(replay.upstream) || submission == replay.upstream ||
			slices.Contains(options, "--")) {
			return errTicketPairUsage
		}
		if evidenceRequested && (directoryCount != 1 || directory == "" || submissionCount != 1 || !takeEvidence) {
			return errEvidenceTakeFlags
		}
		if takeRequested && (directoryCount != 1 || directory == "" || submissionCount != 1) {
			return errTicketDirectoryUsage
		}
		if submissionCount != 0 && (submissionCount != 1 || !rules.ValidRef(submission)) {
			return errors.New("Specify --submission exactly once with a complete 64-character lowercase submission ticket")
		}
		var swapRequested, logRequested, gate bool
		flags.Visit(func(f *flag.Flag) {
			swapRequested = swapRequested || f.Name == "swap-machine"
			logRequested = logRequested || f.Name == "log"
			gate = gate || f.Name == "require"
		})
		if submission != "" && (logRequested || swapRequested || gate) {
			return errors.New("Do not combine --submission with --log, --swap-machine, or --require")
		}
		if cmd.materialOnly && swapRequested {
			return errors.New("For a material volume, --material replay checks originals and receipts only and does not accept --swap-machine")
		}
		if gate && strings.TrimSpace(require) == "" {
			return fmt.Errorf("--require needs a nonempty task ID")
		}
		if takeRequested {
			return cmd.takeReplayedSubmission(ctx, submission, directory, ticketDirectory{evidence: takeEvidence, upstream: replay.upstream})
		}
		if verb == "replay" {
			// Resolve Git only when the caller did not select a ledger.
			// An explicit copy can be replayed without Git or its checkout.
			if cmd.dir == "" {
				cmd.dir, err = cmd.repo.defaultLedgerDirectory(ctx)
				if err != nil {
					return fmt.Errorf("Cannot locate the default Git ledger; use --ledger to replay a copied volume: %w", err)
				}
			}
			if err := cmd.checkLedgerReadTarget(); err != nil {
				if cmd.explicitLedger || cmd.materialOnly || !errors.Is(err, os.ErrNotExist) {
					return err
				}
				cmd.missingDefaultLedger = true
			}
			cmd.initializeLedger(diagnostic)
		} else if cmd.explicitLedger && !gate && diagnostic != nil {
			if err := cmd.checkLedgerReadTarget(); errors.Is(err, os.ErrNotExist) {
				fmt.Fprintln(diagnostic, "oh:", err)
			}
		}
		if replay.swap != "" {
			return cmd.renamed(replay.swap)
		}
		if submission != "" {
			return cmd.showResult(ctx, false, false, "", submission, nil, nil)
		}
		return cmd.show(ctx, verb == "inspect", replay.log, require)
	default:
		return fmt.Errorf("unknown command %q", verb)
	}
}

type replayOptions struct {
	log             bool
	swap            string
	submission      oh.Ref
	submissionCount int
	directory       string
	directoryCount  int
	takeEvidence    bool
	upstream        oh.Ref
	upstreamCount   int
}

func registerReplayOptions(flags *flag.FlagSet, material bool, options *replayOptions) {
	flags.BoolVar(&options.log, "log", false, "show entries, uses, verdicts and refusals")
	flags.StringVar(&options.swap, "swap-machine", "", "Replay the 0x00 ledger as this machine; the replay should be rejected")
	if !material {
		return
	}
	flags.Func("submission", "Check the original verdict and current status of one complete submission ticket without displaying the source material", func(value string) error {
		options.submissionCount++
		options.submission = oh.Ref(value)
		return nil
	})
	flags.Func("export-dir", "Use with --submission and a new absolute local directory; for a reviewed ticket, export the original, submission body, and review receipt", func(value string) error {
		options.directoryCount++
		options.directory = residentCarryPath(value)
		return nil
	})
	flags.BoolVar(&options.takeEvidence, "include-evidence", false, "Use with --submission and --export-dir to export the evidence attached on the last line of the submission body; for a ticket pending review, only this evidence can be exported and no review receipt is written")
	flags.Func("with-upstream", "Use with --submission and --export-dir to export only a passed upstream ticket directly bound when this ticket was submitted", func(value string) error {
		options.upstreamCount++
		options.upstream = oh.Ref(value)
		return nil
	})
}

func (r gitRepo) defaultLedgerDirectory(ctx context.Context) (string, error) {
	gitDir, err := r.run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(string(gitDir)), "oh"), nil
}

func (cmd command) checkLedgerReadTarget() error {
	volume := "ledger volume"
	if cmd.materialOnly {
		volume = "material volume"
	}
	info, err := os.Stat(cmd.dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("Target %s %q was not found; no records were checked: %w", volume, cmd.dir, os.ErrNotExist)
	}
	if err != nil {
		return fmt.Errorf("Could not open target %s %q; no records were checked: %w", volume, cmd.dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("Target %s %q is not a directory; no records were checked", volume, cmd.dir)
	}
	return nil
}

func hasVolumeFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--volume" || arg == "-volume" || strings.HasPrefix(arg, "--volume=") || strings.HasPrefix(arg, "-volume=") {
			return true
		}
	}
	return false
}

// The exact current-edition marker keeps an acceptance ledger owned by the
// house, even when the dedicated command transport is unavailable.
func standaloneVolume(dir string) error {
	if filepath.Base(dir) != "acceptance" {
		return nil
	}
	for _, marker := range []string{"host.lock", "residents.jsonl"} {
		_, err := os.Lstat(filepath.Join(filepath.Dir(dir), marker))
		if err == nil {
			return errors.New("Do not write directly to a hosted volume; use the resident house entry point. Use replay after the volume closes")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (cmd command) question(ctx context.Context, file string, batch bool, next string) error {
	entries := make([]oh.Entry, 1)
	if batch {
		if err := decodeFile(file, &entries); err != nil {
			return err
		}
	} else if err := decodeFile(file, &entries[0]); err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("question requires at least one question")
	}
	for _, entry := range entries {
		if entry.Question == nil || entry.Question.Checker != "" || resident.IsQuestion(*entry.Question) || entry.Submission != nil ||
			entry.Verification != nil || entry.Waste != nil || entry.Claim != nil || entry.Release != nil {
			return errors.New("question only accepts Oh questions")
		}
		if entry.Question.Base != "" {
			base, err := cmd.repo.resolve(ctx, entry.Question.Base)
			if err != nil {
				return err
			}
			entry.Question.Base = base.commit
		}
	}
	// Observe the volume we are leaving before Next decides whether it
	// is sealed. Observing only the empty destination would lose changes.
	s, _, err := cmd.stage(ctx, true)
	if err != nil {
		return err
	}
	if hasMaterialQuestions(s) {
		return errors.New("Use --material resident question for a material-only volume; ordinary Git questions cannot be added to this volume")
	}
	if next != "" {
		dir, err := filepath.Abs(next)
		if err != nil {
			return err
		}
		var empty oh.Snapshot // Next requires a fresh destination, never the source snapshot.
		if err := resident.RejectHostedLedgerWrite(dir, &empty); err != nil {
			return err
		}
		cmd.ledger, err = cmd.ledger.Next(dir)
		if err != nil {
			return err
		}
		s, err = cmd.ledger.Open()
		if err != nil {
			return err
		}
	}
	_, err = cmd.append(ctx, s, entries...)
	return err
}

func releaseFileHelp(materialOnly bool) string {
	guide := "Release JSON authorizing residents to claim tasks"
	if materialOnly {
		guide = "Zero-dollar release JSON authorizing residents to claim tasks. To keep your own text without releasing it, use resident keep"
	}
	guide += "\nObtain authorization first. Displaying this help does not authorize or release a volume. A volume with existing submissions cannot be released retroactively. Releasing a volume does not start a model or incur charges."
	guide += "\nhouseholds: number of authorized households (must be at least the number of families); families: authorized families, matched against the self-reported family at claim time (ignoring case and leading or trailing whitespace); maxUsdCents: spending limit in US cents; decidedBy: the person who actually authorized the release."
	example, err := json.Marshal(struct {
		Release oh.Release `json:"release"`
	}{Release: oh.Release{
		Households:  1,
		Families:    []string{"[authorized family]"},
		MaxUSDCents: 0,
		DecidedBy:   "[person who authorized the release]",
	}})
	if err == nil {
		guide += "\nZero-dollar example for one household: replace each bracketed placeholder, including its brackets, with a real value. Set the number of households and the families as authorized. Do not copy this verbatim: placeholders may be accepted, and a release cannot be repeated.\n" + string(example)
	}
	return guide
}

func parse(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return nil
}

func decodeFile(path string, dst any) error {
	if path == "" {
		return fmt.Errorf("a JSON input file is required")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("expected exactly one JSON object in %s", path)
	}
	return nil
}

func (cmd command) write(v any) error {
	encoder := json.NewEncoder(cmd.stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(v)
}

type appendSource uint8

const (
	operatorWrite appendSource = iota
	tenantWrite
)

func (cmd command) append(ctx context.Context, s oh.Snapshot, entries ...oh.Entry) (oh.Snapshot, error) {
	return cmd.appendFrom(ctx, s, operatorWrite, entries...)
}

func (cmd command) appendFrom(ctx context.Context, s oh.Snapshot, source appendSource, entries ...oh.Entry) (oh.Snapshot, error) {
	// The tenant has already verified this snapshot, first when selecting
	// a claim and again when reopening before submission.
	if source != tenantWrite {
		if _, err := resident.Check(ctx, cmd.dir, s); err != nil {
			return s, err
		}
	}
	if err := ctx.Err(); err != nil {
		return s, err
	}
	if len(entries) > 0 {
		dir := cmd.ledger.Directory()
		if err := resident.RejectHostedLedgerWrite(dir, &s); err != nil {
			return s, err
		}
		if err := resident.CheckLedgerWriteDirectory(dir, s); err != nil {
			return s, err
		}
	}
	updated, err := cmd.ledger.Append(s, entries...)
	if err != nil {
		return updated, err
	}
	for _, record := range updated.Log[len(updated.Log)-len(entries):] {
		if record.Rejection == "" || source != tenantWrite {
			if err := cmd.writeRecord(updated, record); err != nil {
				// A successful append of one admitted record proves the
				// requested mutation, not merely the existence of a log step.
				if len(entries) == 1 && record.Rejection == "" {
					err = cmd.materialReplyError(err)
				}
				return updated, err
			}
		}
		if record.Rejection != "" && err == nil {
			err = fmt.Errorf("entry %d refused: %s", record.Step, record.Rejection)
		}
	}
	return updated, err
}

func (cmd command) writeRecord(s oh.Snapshot, record oh.Record) error {
	out := struct {
		Record oh.Record `json:"record"`
		Task   *oh.Row   `json:"task,omitempty"`
	}{Record: record}
	if row, err := lookup(s, record.Entry.Task); err == nil {
		out.Task = &row
	}
	return cmd.write(out)
}

// Save scope observations before performing the requested action. The action
// may fail or time out after we've already learned that work is stale.
func (cmd command) stage(ctx context.Context, online bool) (oh.Snapshot, revision, error) {
	return cmd.stageScoped(ctx, online, false, "")
}

func (cmd command) stageScoped(ctx context.Context, online, watchResident bool, target string) (oh.Snapshot, revision, error) {
	if !online {
		s, replayErr, volumeErr := cmd.replayScoped()
		if replayErr != nil {
			return s, revision{}, replayErr
		}
		return s, revision{}, volumeErr
	}
	s, err := cmd.ledger.Open()
	if cmd.materialOnly {
		if err == nil {
			err = resident.CheckMaterialVolume(cmd.dir, s)
		}
		return s, revision{}, err
	}
	if err != nil {
		if writeErr := resident.RejectHostedLedgerWrite(cmd.ledger.Directory(), nil); writeErr != nil {
			return s, revision{}, errors.Join(err, writeErr)
		}
		if recoverErr := cmd.ledger.RecoverInterrupted(); recoverErr != nil {
			return s, revision{}, errors.Join(err, recoverErr)
		}
		s, err = cmd.ledger.Open()
		if err != nil {
			return s, revision{}, err
		}
	}
	if target != "" {
		if row, err := lookup(s, target); err == nil {
			if row.Question.Material != "" {
				return s, revision{}, errors.New("Material tasks are not evidence for the exact Git gate; use --material replay to check the material")
			}
			watchResident = resident.IsQuestion(row.Question)
		}
	}
	at, err := cmd.repo.resolve(ctx, cmd.at)
	if err != nil {
		return s, at, err
	}
	entries, err := cmd.observations(ctx, s, at, watchResident)
	if err != nil {
		return s, at, err
	}
	for entries = s.ScopeObservations(entries); len(entries) != 0; entries = s.ScopeObservations(entries) {
		if _, err := resident.Check(ctx, cmd.dir, s); err != nil {
			return s, at, err
		}
		if err := resident.RejectHostedLedgerWrite(cmd.ledger.Directory(), &s); err != nil {
			return s, at, err
		}
		updated, err := cmd.ledger.Append(s, entries...)
		if err == nil {
			return updated, at, nil
		}
		// Another writer may have added to the ledger since Open. Reuse
		// the captured observations, not a fresh Git reading that could
		// miss a change already seen.
		latest, reopen := cmd.ledger.Open()
		if reopen != nil || len(latest.Log) <= len(s.Log) {
			return s, at, errors.Join(err, reopen)
		}
		s = latest
	}
	return s, at, nil
}

func (cmd command) observations(ctx context.Context, s oh.Snapshot, at revision, watchResident bool) ([]oh.Entry, error) {
	var entries []oh.Entry
	var watched []tracked
	listed := false
	for _, row := range s.Rows() {
		if row.Submission == nil || row.Status == oh.Expired || row.Status == oh.Blocked || row.Question.Material != "" ||
			resident.OnlyMaterial(row.Question) || resident.IsQuestion(row.Question) != watchResident {
			continue
		}
		if !listed {
			var err error
			watched, err = cmd.repo.tracked(ctx, at.commit)
			if err != nil {
				return nil, err
			}
			listed = true
		}
		scope := scopeDigest(watched, row.Question.Scope)
		if scope != row.Submission.Scope {
			entries = append(entries, oh.Entry{Task: row.Task, Waste: &oh.Waste{
				Submission: row.Ticket, At: at.commit, Scope: scope}})
		}
	}
	return entries, nil
}

func lookup(s oh.Snapshot, task string) (oh.Row, error) {
	for _, row := range s.Rows() {
		if row.Task == task {
			return row, nil
		}
	}
	return oh.Row{}, fmt.Errorf("unknown task %q", task)
}

func hasMaterialQuestions(s oh.Snapshot) bool {
	return slices.ContainsFunc(s.Rows(), func(row oh.Row) bool { return row.Question.Material != "" })
}

func (cmd command) submit(ctx context.Context, task, rev string, actor oh.Actor, blocked string, claim oh.Ref) error {
	s, at, err := cmd.stage(ctx, true)
	if err != nil {
		return err
	}
	row, err := lookup(s, task)
	if err != nil {
		return err
	}
	if resident.IsQuestion(row.Question) || row.Question.Material != "" {
		return errors.New("Use resident submit or resident return for this task")
	}
	entry := oh.Entry{Task: task}
	if blocked != "" {
		entry.Waste = &oh.Waste{Submission: row.Ticket, By: actor, Reason: blocked}
		if claim != "" {
			entry.Waste.Submission, entry.Waste.Claim = "", claim
		}
	} else {
		version, err := cmd.repo.resolve(ctx, rev)
		if err != nil {
			return err
		}
		if version.tree != at.tree {
			return fmt.Errorf("submission is not the observed tree; choose the matching --at revision")
		}
		files, err := cmd.repo.tracked(ctx, version.commit)
		if err != nil {
			return err
		}
		entry.Submission = &oh.Submission{Commit: version.commit, Tree: version.tree,
			Scope: scopeDigest(files, row.Question.Scope), By: actor, Claim: claim}
	}
	_, err = cmd.append(ctx, s, entry)
	return err
}

type reviewDecision = house.ReviewDecision

func decodeReviewDecision(path string) (reviewDecision, error) {
	var input struct {
		reviewDecision
		Approved house.Approval `json:"approved"`
	}
	if err := decodeFile(path, &input); err != nil {
		return reviewDecision{}, err
	}
	if input.Approved.Value == nil {
		return reviewDecision{}, errors.New("The verdict must explicitly set approved; the original ticket remains pending review")
	}
	input.reviewDecision.Approved = *input.Approved.Value
	return input.reviewDecision, nil
}

func (cmd command) verify(ctx context.Context, decision reviewDecision, timeout time.Duration) error {
	if timeout <= 0 {
		return fmt.Errorf("timeout must be positive")
	}
	s, _, err := cmd.stage(ctx, true)
	if err != nil {
		return err
	}
	row, err := lookup(s, decision.Task)
	if err != nil {
		return err
	}
	if resident.IsQuestion(row.Question) || row.Question.Material != "" {
		return errors.New("Use resident pending-review or resident review for this task; commands in the question will not be run")
	}
	v := &oh.Verification{Submission: decision.Submission, Commit: decision.Commit, Tree: decision.Tree, By: decision.By,
		DecidedBy: decision.DecidedBy, Approved: decision.Approved, Reason: decision.Reason}
	entry := oh.Entry{Task: decision.Task, Verification: v}
	switch {
	case row.Submission == nil, s.ReviewTicket(decision.Task) != v.Submission, row.Status == oh.Expired, row.Status == oh.Blocked:
	case row.Submission.Commit != v.Commit, row.Submission.Tree != v.Tree:
	case !s.ReviewIndependent(entry):
	default:
		if row.Question.Base != "" {
			v.Before, v.BeforeRed, err = cmd.check(ctx, row.Question.Base, row.Question, timeout)
			if err != nil {
				return fmt.Errorf("baseline check: %w", err)
			}
		}
		v.After, _, err = cmd.check(ctx, v.Commit, row.Question, timeout)
		if err != nil {
			return fmt.Errorf("submitted check: %w", err)
		}
		// Record any scope change, but don't carry the receipts to a
		// replaced volume. Other writers may only have extended this one.
		latest, _, err := cmd.stage(ctx, true)
		if err != nil {
			return err
		}
		if len(latest.Log) < len(s.Log) || !slices.EqualFunc(s.Log, latest.Log[:len(s.Log)], func(a, b oh.Record) bool {
			return a.Ref == b.Ref && a.Rejection == b.Rejection
		}) {
			return fmt.Errorf("ledger was replaced during review")
		}
		s = latest
	}
	s, err = cmd.append(ctx, s, entry)
	if err != nil {
		return err
	}
	row, err = lookup(s, decision.Task)
	if err != nil {
		return err
	}
	if row.Status != oh.Passed {
		return fmt.Errorf("not passed: %s", row.Because)
	}
	return nil
}

func (cmd command) emptyLedgerReplay() string {
	if cmd.missingDefaultLedger {
		return fmt.Sprintf("The default ledger volume has not been created: %q; no records were checked.", cmd.dir)
	}
	return "The target is an existing empty volume; no records were checked."
}

// renamed replays a copied 0x00 volume with every question gated as another
// machine. A nonempty volume should refuse the mismatched machine.
func (cmd command) renamed(swap string) error {
	s, err := cmd.ledger.Replay()
	if err != nil {
		return fmt.Errorf("Replay failed even with the original machine name: %w", err)
	}
	if len(s.Log) == 0 {
		_, err := fmt.Fprintln(cmd.stdout, cmd.emptyLedgerReplay())
		return err
	}
	checks := map[string]oh.Check{}
	for name, check := range counter.Registry(cmd.dir, counter.LedgerJudge, swap) {
		checks[name] = check
	}
	fmt.Fprintf(cmd.stdout, "Replay succeeded with the original machine name; digest %s\nReplaying as %s\n", s.Digest, swap)
	if _, err := oh.NewLedger(cmd.dir, checks).Replay(); err != nil {
		return fmt.Errorf("Replay with a different machine name was rejected: %w", err)
	}
	return nil
}

func (cmd command) show(ctx context.Context, online, log bool, require string) error {
	return cmd.showResult(ctx, online, log, require, "", nil, nil)
}

func (cmd command) replayScoped() (s oh.Snapshot, replayErr, volumeErr error) {
	s, replayErr = cmd.ledger.Replay()
	if replayErr == nil && cmd.materialOnly {
		volumeErr = resident.CheckMaterialVolume(cmd.dir, s)
	}
	return s, replayErr, volumeErr
}

func (cmd command) showResult(ctx context.Context, online, log bool, require string, submission oh.Ref, take *ticketDirectory, original []byte) error {
	if cmd.materialOnly && require != "" {
		return errors.New("inspect --require requires the exact Git checkout; materials cannot substitute for that check. Use --material replay to check material")
	}
	materialReplay := cmd.materialOnly && !online
	var s oh.Snapshot
	var at revision
	var err error
	if original != nil {
		var replayErr, volumeErr error
		s, replayErr, volumeErr = cmd.replayScoped()
		if replayErr != nil {
			return originalReplayFailure("Replay failed", replayErr)
		}
		if s.HistoricalRefusal() != "" {
			return originalReplayFailure("Replay rejected the volume", errors.New(s.HistoricalRefusal()))
		}
		if volumeErr != nil {
			return errors.New("Unexpected volume type; explicitly select a standalone local material volume")
		}
		if len(s.Log) == 0 {
			return errors.New("The target directory is an empty or uninitialized volume; no ledger entries were checked")
		}
	} else {
		s, at, err = cmd.stageScoped(ctx, online, false, require)
		if err != nil {
			return err
		}
	}
	rows := s.Rows()
	target, targetErr := lookup(s, require)
	var residentBoundary string
	if require == "" || targetErr == nil && resident.IsQuestion(target.Question) {
		residentBoundary, err = resident.Check(ctx, cmd.dir, s)
		if err != nil {
			if original != nil {
				return originalMaterialCheckFailure(ctx, err)
			}
			return err
		}
	} else if slices.ContainsFunc(rows, func(r oh.Row) bool { return resident.IsQuestion(r.Question) }) {
		residentBoundary = "The exact Git gate for this task did not check resident material. Use resident or replay separately."
	}
	if original != nil {
		result, err := lookupReplayedOriginal(ctx, cmd.dir, s, original)
		if err != nil {
			return err
		}
		return cmd.write(result)
	}
	if !online && len(s.Log) == 0 {
		residentBoundary = cmd.emptyLedgerReplay()
	}
	if online {
		for i := range rows {
			rows[i].Ticket = s.ReviewTicket(rows[i].Task)
		}
	}
	var drafts []returnedDraftArchive
	if materialReplay {
		drafts, err = cmd.returnedDraftArchives(ctx, s)
		if err != nil {
			return err
		}
	}
	if submission != "" {
		result, err := lookupReplayedSubmission(ctx, cmd.dir, s, submission, take != nil && take.upstream != "")
		if err != nil {
			return err
		}
		if slices.ContainsFunc(drafts, func(d returnedDraftArchive) bool { return d.Warning != "" }) {
			result.Summary += " A returned-draft attachment could not be checked; this ticket does not establish that it was preserved intact."
		}
		if take != nil {
			if take.upstream != "" {
				return cmd.stageTicketPair(ctx, s, result, take.upstream, take.stage)
			}
			if err := cmd.stageTicketFiles(ctx, s, result, take.stage, take.evidence); err != nil {
				return err
			}
			take.result = result
			return nil
		}
		cmd.addReplayedVerdictLocator(s, &result)
		return cmd.write(result)
	}
	var taskRows any = rows
	if online && !cmd.materialOnly && require == "" {
		type reviewTarget struct {
			Task       string `json:"task"`
			Submission oh.Ref `json:"submission"`
			Commit     string `json:"commit"`
			Tree       string `json:"tree"`
		}
		type showRow struct {
			*oh.Row
			ReviewTarget *reviewTarget `json:"reviewTarget,omitempty"`
		}
		display := make([]showRow, len(rows))
		for i := range rows {
			row := &rows[i]
			display[i].Row = row
			if row.Status == oh.Pending && row.Ticket != "" && row.Submission != nil &&
				row.Question.Material == "" && !resident.IsQuestion(row.Question) &&
				row.Submission.Commit != "" && row.Submission.Tree != "" {
				display[i].ReviewTarget = &reviewTarget{
					Task: row.Task, Submission: row.Ticket, Commit: row.Submission.Commit, Tree: row.Submission.Tree,
				}
			}
		}
		taskRows = display
	}
	result := struct {
		ComparedTo            string                 `json:"comparedTo,omitempty"`
		Digest                string                 `json:"digest,omitempty"`
		Rows                  any                    `json:"tasks"`
		Log                   []oh.Record            `json:"log,omitempty"`
		IntakeClosed          bool                   `json:"intakeClosed,omitempty"`
		Sealed                bool                   `json:"sealed,omitempty"`
		HistoricalRefusal     string                 `json:"historicalRefusal,omitempty"`
		ResidentEvidence      string                 `json:"residentEvidence,omitempty"`
		ReturnedDraftArchives []returnedDraftArchive `json:"returnedDraftArchives,omitempty"`
		Continuation          *oh.PageSource         `json:"continuation,omitempty"`
	}{ComparedTo: at.commit, Digest: s.Digest, Rows: taskRows, IntakeClosed: s.IntakeClosed(), Sealed: s.Sealed(),
		HistoricalRefusal: s.HistoricalRefusal(), ResidentEvidence: residentBoundary, ReturnedDraftArchives: drafts}
	if log {
		result.Log = s.Log
	}
	if source, inherited := s.Continuation(); inherited {
		result.Continuation = &source
	}
	if err := cmd.write(result); err != nil || require == "" {
		return err
	}
	if targetErr != nil {
		return targetErr
	}
	if target.Status != oh.Passed || target.Submission.Tree != at.tree || target.Submission.Commit != at.commit {
		return fmt.Errorf("%s is not passed on this HEAD", require)
	}
	changes, err := cmd.repo.run(ctx, "status", "--porcelain=v1", "--untracked-files=all")
	if err != nil {
		return err
	}
	if len(changes) != 0 {
		return errors.New("checkout has unstaged, staged or untracked changes")
	}
	if err := cmd.repo.visibleIndex(ctx); err != nil {
		return err
	}
	latest, err := cmd.ledger.Open()
	if err != nil {
		return err
	}
	if latest.Digest != s.Digest {
		return errors.New("ledger changed while checking release; retry")
	}
	head, err := cmd.repo.resolve(ctx, "HEAD")
	if err != nil {
		return err
	}
	if head != at {
		return errors.New("HEAD changed or is not the compared commit")
	}
	return nil
}
