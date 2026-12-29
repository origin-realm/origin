// Command origin-world opens an installed world through seven versioned actions.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/bundleview"
	"github.com/origin-realm/origin/cmd/origin-world/internal/localenv"
	"github.com/origin-realm/origin/cmd/origin-world/internal/sightings"
	"github.com/origin-realm/origin/cmd/origin-world/packs"
	"github.com/origin-realm/origin/worldpack/pack"
)

const catchmentLessonUsage = "Catchment lesson: fork --world catchment --history <parent-history> --at 0 --name <new-history> --lesson-from <source-history-in-same-library> --lesson-digest <verified-source-history-root> [--to N]. Verify with show --json."

const sharedWorkFlag = "--shared-work"
const sharedWorkUsage = "open --shared-work [--json] [--no-browser [--exit-on-stdin-eof]]"

var installedPrograms = packs.Compiled()
var worldCLICommands = append(cliCommands(), ruleFuturesCommands...)

var usage = func() string {
	var names []string
	for _, c := range worldCLICommands {
		label := c.Name
		if c.Alias != "" {
			label = c.Alias + " (" + c.Name + ")"
		}
		names = append(names, label)
	}
	edition := "ORIGIN command line and local JSON API.\n"
	bundleHint := " Use the read-only JSON URL and headers from the startup receipt."
	return edition + "Usage: origin-world new <directory> | open <directory-or-world-name> | open --source-work (start local work in a source checkout, record the session before creating a ledger, exit with Ctrl+C) | " + sharedWorkUsage + " (share the existing work ledger selected by shared: in work-scope.txt with the co-located oh.exe; authorized residents can read the full ledger and follow-up questions. Open private work through its original entry point) | open --local <volume-directory> | open --residence <name>=<volume-directory> | " + strings.Join(names, " | ") + " | serve; use decide --world <name> --root <volume> [--history <name>] [--at <current-head>]. See help --json for arguments. Local task-v1: fork --preview --at <step> --change <single-key law object>; to compare same-law proposals only, also add --compare-proposals --work-root <absolute-work-ledger>; do not provide --name or a ticket number. fork accepts the local forecast parameter --forecast '<JSON>'; specify --at for both forecast and review. Local world commands and decide accept an explicit --trusted-rule <file>.star. task-v1 run/show/verify/fork/stop/decide accept --trusted-fork B.star; repeat --trusted-next C.star --trusted-next D.star in order for successors. To open a separate resident branch, add --work-root <absolute-work-volume> --question <original-question-id> --ticket <review-receipt-ref> to a complete task-v1 fork command: include --root <history-root> --world <world-id> --history <parent-history> --at <parent-step> --name <child-history> --trusted-rule <root-rule.star> --trusted-fork <fork-rule.star>, repeat --trusted-next <successor-rule.star> in order as needed, and provide --change <law-object-with-full-successor-law-id>. Preconditions: the selected question and review ticket must identify the same reviewed handoff, the parent history/head and trusted rule chain must match, and --forecast is not supported. To inspect the branch source, use decide --world <world-id> --root <history-root> --trusted-rule <root-rule.star> --inspect-fork --history <child-history>. To read a work-backed task-v1 view, use show/inspect --root <history-root> --world <world-id> --trusted-rule <root-rule.star> --history <history> --work-root <absolute-work-ledger>; add --at N to view messages in the current bundle after step N. This requires local read access to the complete history and ledger. Offline carry: carry --trusted-rule <absolute-rule-path>.star --root <absolute-history-library-path> --history main [--work-root <absolute-work-volume-path>] --out <new-absolute-directory>." + installedCarryUsage + " Read-only carry bundle: " + worldBundleOpenUsage + bundleHint + "\n" + comparisonOriginalUsage + "\n" + compareAuthorsUsage + "\n" + localMapUsage + "\n" + sightingsUsage + "\n" + sitUsage + "\n" + taskPeerUsage + "\n" + ruleFuturesUsage
}()

func main() {
	if self, err := os.Executable(); err == nil && localenv.InInstalledSlot(filepath.Dir(self)) {
		fmt.Fprintln(os.Stderr, "This CLI cannot start in a retired installation slot. No workspace was opened.")
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	args := os.Args[1:]
	if exit := unavailableReviewCommand(args); exit != 0 {
		message := "This CLI has no portable review window; no material was read."
		if exit == bundleview.BadUsage {
			message = "Invalid portable review invocation; no material was read."
		}
		fmt.Fprintln(os.Stderr, message)
		os.Exit(exit)
	}
	if len(args) != 0 && args[0] == "separate" {
		os.Exit(runTaskSeparateCLI(ctx, args[1:], os.Stdout, os.Stderr))
	}
	if len(args) != 0 && args[0] == "sit" {
		os.Exit(runSitCLI(ctx, args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(args) != 0 && args[0] == "decide" {
		os.Exit(runLocalDecision(ctx, args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(args) != 0 && args[0] == "decide-seat" {
		os.Exit(runLocalDecisionSeat(ctx, args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	mode := cliJSONMode{}
	ctx = context.WithValue(ctx, cliJSONModeKey{}, &mode)
	emit := func(row entry.Row) error {
		if mode.enabled {
			return json.NewEncoder(os.Stdout).Encode(row)
		}
		_, err := fmt.Fprintln(os.Stdout, plain(row))
		return err
	}
	if len(args) > 0 && args[0] == "--json" {
		mode.enabled = true
		args = args[1:]
		if len(args) > 1 && (args[0] == "sightings" || args[0] == "observations") && sightingsStepsSelected(args[1:]) {
			// The steps form counts every explicit flag, including the
			// global JSON spelling, to reject double or missing approval options.
			args = append(args, "--json")
		}
	}
	// The first argument after any command cannot be a preceding option’s value.
	// Keep bare --json on routing/usage errors that precede flag parsing.
	if len(args) > 1 && args[1] == "--json" {
		mode.enabled = true
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		if len(args) > 1 && slices.Contains(args[1:], "--json") {
			mode.enabled = true
		}
		emit(entry.Row{"v": 1, "ok": true, "type": "help", "message": usage + "\n" + trustedAuthorUsage + "\n" + replacementOptionsUsage + "\n" + catchmentLessonUsage + "\n" + localMapGuide + "\n" + localMapReturnHelp + "\n" + localDecisionSeatUsage + "\n" + separateUsage + "\n" + forecastOriginalUsage + "\n" + previewActionUsage + "\n" + taskMeasureUsage, "commands": worldCLICommands})
		return
	}
	if err := startWorldCLI(ctx, args, !mode.enabled, emit); err != nil {
		emit(entry.Failure(err))
		os.Exit(1)
	}
}

func start(ctx context.Context, args []string, emit entry.Emit) error {
	return startWorldCLI(ctx, args, false, emit)
}

func startWorldCLI(ctx context.Context, args []string, textMode bool, emit entry.Emit) error {
	if args[0] == "--portable-window" {
		return entry.Invalid("No desktop window is available. Use origin-world help or serve for the local JSON API.")
	}
	if args[0] == "fork-rules" || args[0] == "verify-rules" {
		return runRuleFuturesCLI(ctx, args[0], args[1:], emit)
	}
	if args[0] == "preview-action" {
		return runPreviewAction(ctx, args[1:], emit)
	}
	if args[0] == "could-return" {
		return runLocalMapReturn(ctx, args[1:], emit)
	}
	if args[0] == "sightings" || args[0] == "observations" {
		return winterSightings(ctx, args[1:], emit)
	}
	if args[0] == "carry" {
		return carryTask(ctx, args[1:], emit)
	}
	if args[0] == compareAuthorsCommand.Name {
		return runCompareAuthors(ctx, args[1:], emit)
	}
	if args[0] == "measure" {
		return runTaskMeasure(ctx, args[1:], emit)
	}
	if args[0] == "new" {
		return author(ctx, args, emit)
	}
	if args[0] == "open" {
		if worldBundleRequested(args[1:]) || sharedWorkRequested(args[1:]) {
			return openInstalled(ctx, "", args[1:], emit)
		}
		if len(args) > 1 && strings.HasPrefix(args[1], "--") || len(args) == 1 && strings.TrimSpace(os.Getenv("ORIGIN_LOCAL_RESIDENCE")) != "" {
			return openInstalled(ctx, "", args[1:], emit)
		}
		// A directory is a world only if it declares one; anything else must be
		// an installed name, or the typo is reported before anything is opened.
		if len(args) > 1 && !strings.HasPrefix(args[1], "--") {
			if _, err := os.Stat(filepath.Join(args[1], "world.json")); errors.Is(err, os.ErrNotExist) {
				for _, program := range installedPrograms {
					if program.New().ID == args[1] {
						return openInstalled(ctx, args[1], args[2:], emit)
					}
				}
				enableWorldCLIJSON(ctx, len(args) > 2 && args[2] == "--json")
				return installedWorldEngine("", entry.Residences{}).Unknown(args[1])
			}
		}
		return author(ctx, args, emit)
	}
	operation := args[0]
	verify := operation == "verify"
	if verify {
		operation = "show"
	}
	cmd, ok := entry.Lookup(operation)
	if operation == replacementOptionsCommand.Name || operation == replacementOptionsCommand.Alias {
		cmd, ok = replacementOptionsCommand, true
	}
	serve := args[0] == "serve"
	if !serve && !ok {
		return entry.Invalid("Unknown world command.\n" + usage)
	}
	opts := flag.NewFlagSet("origin-world", flag.ContinueOnError)
	opts.SetOutput(io.Discard)
	root := opts.String("root", "histories", "Local history library")
	bindWorldCLIJSON(ctx, opts, "One JSON object per line")
	var ruleFile, forkFile, authorDir, selectedWorld, showWorkRoot, mapFile string
	var publicExcerpts string
	var nextFiles []string
	var peerFile, expectedRoot string
	if textMode && !verify && cmd.Name == "show" {
		opts.StringVar(&publicExcerpts, "public-excerpts", "", "Also inspect an existing local public excerpt directory; only for plain-text show")
	}
	if !serve && cmd.Name != "connect" && cmd.Name != replacementOptionsCommand.Name {
		opts.StringVar(&ruleFile, "trusted-rule", "", "Explicitly select a local trusted .star rule")
	}
	if cmd.Name == "run" || cmd.Name == "show" {
		opts.StringVar(&mapFile, "local-map", "", "Explicitly select local map JSON")
	}
	if !verify && acceptsTrustedAuthor(cmd.Name) {
		opts.StringVar(&authorDir, trustedAuthorCLIFlag, "", "Compile and execute Go source from this explicitly trusted local world directory")
	}
	if cmd.Name == "run" || cmd.Name == "show" || cmd.Name == "fork" || cmd.Name == "stop" {
		opts.StringVar(&forkFile, "trusted-fork", "", "Explicitly select the first task-v1 branch rule")
		opts.Func("trusted-next", "Explicitly select task-v1 successor rules in chain order (repeatable)", collectTrustedNext(&nextFiles))
	}
	switch cmd.Name {
	case "list", "run", "show", "stop":
		opts.StringVar(&peerFile, "trusted-peer", "", "Explicitly select another rule for the same task-v1 ledger")
	}
	if cmd.Name == "run" {
		opts.StringVar(&expectedRoot, "expected-root", "", "Advance a dual-rule run only while the local ledger is still at this full-history root")
	}
	port, origin := 8731, ""
	var mounts []string
	if serve {
		opts.IntVar(&port, "port", port, "Local port")
		opts.StringVar(&origin, "origin", origin, "Page origin")
		opts.Func("residence", "<name>=<volume-directory>", collectMount(&mounts))
	}
	if cmd.Name == "show" {
		opts.StringVar(&showWorkRoot, "work-root", "", "Explicitly select a local work volume to inspect this branch's origin")
	}
	if cmd.Name == "list" || (cmd.Name == "show" && !verify) {
		opts.BoolFunc("forecast-original", "Explicitly select a completed local forecast original (read-only)", func(value string) error {
			if value != "true" {
				return entry.Invalid("Enable --forecast-original explicitly")
			}
			return nil
		})
	}
	var forecast string
	var preview, compareProposals bool
	var residentFork entry.LocalTaskFork
	var lesson entry.LocalGenesisImport
	if cmd.Name == "fork" {
		opts.StringVar(&lesson.History, "lesson-from", "", "Completed catchment source history in the same library")
		opts.StringVar(&lesson.Digest, "lesson-digest", "", "Full-history root verified by show for the source history")
		opts.StringVar(&forecast, "forecast", "", "Local forecast JSON; borrow_preview:true checks an earlier case read-only without opening two branches")
		opts.BoolFunc("preview", "Show only the public view after changing the local task-v1 rule; do not write", func(value string) error {
			if value != "true" {
				return entry.Invalid("Enable --preview explicitly")
			}
			preview = true
			return nil
		})
		opts.BoolFunc("compare-proposals", "During a preview, compare same-law proposals from the explicitly selected work ledger (read-only).", func(value string) error {
			if value != "true" {
				return entry.Invalid("Enable --compare-proposals explicitly")
			}
			compareProposals = true
			return nil
		})
		opts.StringVar(&residentFork.WorkRoot, "work-root", "", "Explicitly select the absolute path to a local work volume")
		opts.StringVar(&residentFork.Question, "question", "", "Original question ID in the work volume")
		opts.StringVar(&residentFork.Ticket, "ticket", "", "Review receipt ref for the same handoff")
	}
	var original string
	var ancestors []string
	if cmd.Name == "compare" {
		opts.StringVar(&original, "original", "", "Explicitly select the absolute path to the complete v1 UTF-8 comparison original")
		opts.Func("allow-parent", "Explicitly select earlier ancestors of the direct parent, nearest first (repeatable)", func(name string) error {
			ancestors = append(ancestors, name)
			return nil
		})
	}
	fields := map[string]json.RawMessage{}
	for _, arg := range cmd.Args {
		flagName := worldCLIFlagName(arg.Name)
		parse := func(value string) error {
			var raw []byte
			var err error
			switch arg.Kind {
			case "string":
				raw, err = json.Marshal(value)
				if arg.Name == "world" {
					selectedWorld = value
				}
			case "integer":
				var n int
				n, err = strconv.Atoi(value)
				raw = []byte(strconv.Itoa(n))
			case "boolean":
				var b bool
				b, err = strconv.ParseBool(value)
				raw = []byte(strconv.FormatBool(b))
			case "object":
				raw = []byte(value)
				if !json.Valid(raw) {
					return entry.Invalid("Provide a JSON object.")
				}
			default:
				return entry.Invalid("Unknown parameter type.")
			}
			fields[arg.Name] = raw
			return err
		}
		if arg.Kind == "boolean" {
			opts.BoolFunc(flagName, arg.Kind, parse)
		} else {
			opts.Func(flagName, arg.Kind, parse)
		}
	}
	seen, err := parseWorldCLIFlags(opts, args[1:], serve)
	if err != nil {
		return err
	}
	textMode = textMode && !worldCLIJSONEnabled(ctx)
	if seen[trustedAuthorCLIFlag] {
		if seen["root"] || !worldLocalSelections(seen, fields).only(trustedAuthorCLIFlag) {
			return entry.Invalid("--trusted-author uses the world's own histories directory and cannot be combined with --root or other local modes")
		}
		if cmd.Name == "fork" && (seen["replace-input"] || seen["borrow-actions"] || seen["source-digest"]) {
			return entry.Invalid("--trusted-author supports ordinary branching only, not --replace-input, --borrow-actions, or --source-digest")
		}
		if strings.TrimSpace(authorDir) == "" || seen["world"] && selectedWorld == "" {
			return entry.Invalid("Select a directory with --trusted-author and omit --world or give its declared id")
		}
		if !seen["world"] {
			// The host fills this required request field from the selected declaration.
			fields["world"] = json.RawMessage(`""`)
		}
		r, err := decodeWorldCLIRequest(cmd, fields)
		if err != nil {
			return err
		}
		return runTrustedAuthor(ctx, authorDir, cmd.Name, r, emit)
	}
	if seen["public-excerpts"] && (!textMode || ruleFile == "" ||
		!seen.only("root", "world", "history", "at", "trusted-rule", "trusted-fork", "trusted-next", "public-excerpts")) {
		return entry.Invalid("--public-excerpts is only for plain-text show with an explicitly selected task-v1 rule")
	}
	if seen["trusted-peer"] || seen["expected-root"] {
		return runTaskPeerCLI(ctx, *root, ruleFile, peerFile, expectedRoot, cmd, seen, fields, emit)
	}
	if seen["forecast-original"] {
		return localForecastOriginal(ctx, cmd, *root, seen, fields, emit)
	}
	if seen["original"] || seen["allow-parent"] {
		return compareOriginal(ctx, *root, original, ancestors, seen, emit)
	}
	if seen["local-map"] {
		return runLocalMap(ctx, cmd, verify, *root, mapFile, selectedWorld, seen, fields, emit)
	}
	usingLesson, err := checkWorldForkMode(seen, fields)
	if err != nil {
		return err
	}
	if seen["trusted-rule"] && ruleFile == "" {
		return entry.Invalid("--trusted-rule needs an explicit .star file")
	}
	if seen["trusted-fork"] && (ruleFile == "" || forkFile == "") {
		return entry.Invalid("--trusted-fork needs an explicit .star file and --trusted-rule")
	}
	if seen["compare-proposals"] && (!preview || !compareProposals || !filepath.IsAbs(residentFork.WorkRoot)) {
		return entry.Invalid("Proposal comparison accepts only --preview and --compare-proposals; it requires an explicitly selected absolute --work-root work ledger")
	}
	if preview {
		allowed := []string{"preview", "root", "json", "world", "history", "at", "change", "trusted-rule", "trusted-fork", "trusted-next"}
		if compareProposals {
			allowed = append(allowed, "compare-proposals", "work-root")
		}
		if !seen.only(allowed...) {
			return entry.Invalid("Branch preview does not accept --name, run, forecast, or material parameters; only proposal comparison accepts an explicitly selected work ledger")
		}
		return previewTrustedTaskFork(ctx, *root, ruleFile, forkFile, nextFiles, fields, residentFork.WorkRoot, emit)
	}
	if cmd.Name == "show" && seen["work-root"] {
		if verify || !filepath.IsAbs(showWorkRoot) || strings.TrimSpace(*root) == "" || !seen["history"] || ruleFile == "" ||
			!strings.HasPrefix(selectedWorld, "task-") || seen["from"] || seen["to"] ||
			seen["where"] || seen["level"] || seen["keys"] {
			return entry.Invalid("--work-root is only for local task-v1 show/inspect; it requires an explicitly selected --history and absolute work ledger, and does not accept verify, ranges, or filters")
		}
		r, err := decodeWorldCLIRequest(cmd, fields)
		if err != nil {
			return err
		}
		if strings.TrimSpace(r.History) == "" {
			return entry.Invalid("--work-root requires an explicitly selected non-empty history")
		}
		host, err := loadResidentForkHost(*root, showWorkRoot, ruleFile, forkFile, nextFiles)
		if err != nil {
			return err
		}
		e := host.bind(entry.Engine{Root: *root})
		return e.ShowResidentTaskFork(ctx, r, showWorkRoot, host.selectedSuccessorSource, emit)
	}
	var winterTarget string
	if !verify && strings.HasPrefix(selectedWorld, "winter-") {
		switch cmd.Name {
		case "list", "show", "run", "fork":
			winterTarget = selectedWorld
		}
	}
	usingResidentFork := seen["work-root"] || seen["question"] || seen["ticket"]
	var e entry.Engine
	var host taskHost
	if usingResidentFork {
		if cmd.Name != "fork" || seen["forecast"] || winterTarget != "" ||
			residentFork.WorkRoot == "" || residentFork.Question == "" || residentFork.Ticket == "" ||
			ruleFile == "" || forkFile == "" || !seen["change"] {
			return entry.Invalid("Opening a separate resident branch requires explicit --work-root, --question, --ticket, root and successor rules, and --change with law; --forecast is not accepted")
		}
		host, err = loadResidentForkHost(*root, residentFork.WorkRoot, ruleFile, forkFile, nextFiles)
		if err != nil {
			return err
		}
		e = host.bind(entry.Engine{Root: *root})
	} else {
		e, host, err = trustedWorldEngineWithTaskHost(*root, ruleFile, forkFile, winterTarget, true, nextFiles...)
		if err != nil {
			return err
		}
	}
	if serve {
		e.Residences, err = configuredResidences(ctx, mounts)
		if err != nil {
			return err
		}
		return entry.Serve(ctx, e, port, origin, emit)
	}
	r, err := decodeWorldCLIRequest(cmd, fields)
	if err != nil {
		return err
	}
	if usingLesson {
		return e.ForkWithGenesisImport(ctx, r, lesson, emit)
	}
	if cmd.Name == replacementOptionsCommand.Name {
		return e.ReplacementOptions(ctx, r.World, r.History, *r.At, r.To, emit)
	}
	factories := e.WorldFactories()
	task := len(factories) == 1 && factories[0]().Finished != nil
	if verify && (!task || seen["where"] || seen["level"] || seen["keys"]) {
		return entry.Invalid("verify is a full native replay with an explicitly selected task-v1 rule; use show for a view")
	}
	if task {
		switch cmd.Name {
		case "list", "show", "run", "fork", "stop":
		default:
			return entry.Invalid("task-v1 supports local list, show, verify, run, stop and fork")
		}
		if seen["forecast"] {
			return entry.Invalid("task-v1 cannot use forecast")
		}
		if cmd.Name == "run" {
			if _, err := taskRequest(r.Input, "action"); err != nil {
				return entry.Invalid(err.Error())
			}
		}
	}
	if usingResidentFork {
		change, err := taskRequest(r.Change, "law")
		if err != nil || !change.present {
			return entry.Invalid("A separate branch's --change must include the complete law ID of the successor rule")
		}
		lawSource, ok := host.selectedSuccessorSource(change.first)
		if !ok {
			return entry.Invalid("A separate branch's successor rule must be in the explicitly selected task-v1 rule chain")
		}
		residentFork.LawID, residentFork.LawSource = change.first, lawSource
		return e.ForkResidentTask(ctx, r, residentFork, emit)
	}
	if seen["forecast"] {
		return e.Forecast(ctx, r, json.RawMessage(forecast), emit)
	}
	if seen["public-excerpts"] && e.LocalTaskRuleID == "" {
		return entry.Invalid("--public-excerpts is only for plain-text show of local task-v1")
	}
	if textMode && e.LocalTaskRuleID != "" && cmd.Name == "show" && !verify &&
		seen.only("root", "world", "history", "at", "trusted-rule", "trusted-fork", "trusted-next", "public-excerpts") {
		return e.Do(ctx, cmd.Name, r, func(row entry.Row) error {
			offer := plainTaskSitOffer(row, host, r, seen["root"])
			text, err := plainTaskHistoryViewWithSit(row, offer)
			if err != nil {
				return err
			}
			if seen["public-excerpts"] {
				notice := entry.PublicExcerptNotice(ctx, publicExcerpts)
				if seen["at"] {
					notice = "(current directory, not a history record)" + notice
				}
				text += "\n" + notice
			}
			return emit(entry.Row{"type": "task-view-text", "message": text})
		})
	}
	return e.Do(ctx, cmd.Name, r, emit)
}

func decodeWorldCLIRequest(cmd entry.Command, fields map[string]json.RawMessage) (entry.Request, error) {
	data, err := json.Marshal(fields)
	if err != nil {
		return entry.Request{}, entry.Invalid("Check the JSON object in the command.")
	}
	return cmd.DecodeRequest(data)
}

// Scan before ordinary open can interpret the selector as a value or a world.
func sharedWorkRequested(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		return arg == sharedWorkFlag || strings.HasPrefix(arg, sharedWorkFlag+"=")
	})
}

func openInstalled(ctx context.Context, id string, args []string, emit entry.Emit) error {
	return openInstalledWithStdin(ctx, id, args, emit, os.Stdin)
}

func openInstalledWithStdin(ctx context.Context, id string, args []string, emit entry.Emit, stdin *os.File) (openErr error) {
	if worldBundleRequested(args) {
		if id != "" {
			return entry.Invalid(worldBundleOpenUsage)
		}
		return openWorldBundleWithStdin(ctx, args, emit, stdin)
	}
	sharedWork := sharedWorkRequested(args)
	if !sharedWork && len(args) > 0 && args[0] == sourceWorkFlag {
		if id != "" || len(args) != 1 {
			return entry.Invalid(sourceWorkUsage)
		}
		return openSourceWork(ctx, emit)
	}
	flags := flag.NewFlagSet("open", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	quiet := flags.Bool("no-browser", false, "Do not open a browser; print a startup receipt with the address and required headers")
	exitOnEOF := flags.Bool("exit-on-stdin-eof", false, "Exit when the exclusive parent pipe closes (requires --no-browser)")
	bindWorldCLIJSON(ctx, flags, "One JSON object per line")
	var root, local *string
	var port *int
	var mounts []string
	if sharedWork {
		flags.Bool("shared-work", false, "Open the shared work ledger bound to the program directory")
		if id != "" {
			return entry.Invalid("Usage: origin-world " + sharedWorkUsage)
		}
		seen := make(map[string]bool)
		for _, arg := range args {
			name, isFlag := strings.CutPrefix(arg, "--")
			if !isFlag || flags.Lookup(name) == nil || seen[name] {
				return entry.Invalid("Usage: origin-world " + sharedWorkUsage)
			}
			seen[name] = true
		}
		if os.Getenv("ORIGIN_LOCAL_RESIDENCE") != "" || os.Getenv("ORIGIN_RESIDENCE") != "" ||
			os.Getenv("ORIGIN_WORKSPACE") != "" || ownedModelRequested() {
			return entry.Invalid("--shared-work does not accept residence, workspace, or inference-environment configuration.")
		}
	} else {
		root = flags.String("root", "histories", "Local history library")
		port = flags.Int("port", 0, "Local port")
		local = flags.String("local", os.Getenv("ORIGIN_LOCAL_RESIDENCE"), "Explicitly authorize the local material volume")
		flags.Func("residence", "<name>=<volume-directory>", collectMount(&mounts))
	}
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return entry.Invalid("Usage: origin-world open <world-name, --local volume-directory, or --residence name=volume-directory> [--root ledger-directory] [--port port] [--no-browser [--exit-on-stdin-eof]]")
	}
	serveCtx, finishOpen, err := openLifetime(ctx, *quiet, *exitOnEOF, stdin)
	if err != nil {
		return err
	}
	defer func() { openErr = finishOpen(openErr) }()
	if sharedWork {
		exe, err := os.Executable()
		if err != nil {
			return entry.Invalid("Could not determine the ORIGIN program directory; the shared work ledger was not opened.")
		}
		e, err := entry.OpenSharedWork(ctx, filepath.Dir(exe))
		if err != nil {
			return err
		}
		return serveOpenedInstalled(ctx, serveCtx, e, "", 0, emit)
	}
	residences, err := configuredResidences(ctx, mounts)
	if err != nil {
		return err
	}
	owned := ownedModelRequested()
	mode := os.Getenv("ORIGIN_WORKSPACE")
	var installDir, state, keptWorkspace string
	if exe, exeErr := os.Executable(); exeErr == nil {
		installDir = filepath.Dir(exe)
		state = filepath.Join(installDir, ".origin")
		if mode != "" || localenv.InInstalledSlot(installDir) {
			workspace, err := localenv.ResolveWorkspace(installDir, mode)
			if err != nil {
				return err
			}
			if !workspacePathMatches(workspace.Histories, *root) || !workspacePathMatches(workspace.LocalResidence, *local) {
				return workspacePathError()
			}
			*root, *local, state = workspace.Histories, workspace.LocalResidence, workspace.State
			keptWorkspace = workspace.Root
		}
	} else if mode != "" {
		return workspacePathError()
	} else if owned {
		return ownedModelNeedsSidecar()
	}
	protected := []string{*root}
	if state != "" {
		protected = append(protected, state)
	}
	residences, err = residences.WithLocal(*local, protected...)
	if err != nil {
		return err
	}
	residences = residences.WithKeptWorkspace(keptWorkspace).WithMoveIn(installDir)
	if owned {
		lockPath := filepath.Join(state, "lock")
		if !residences.MoveInEnabled() {
			// An existing desktop should still report the close-first
			// conflict if its sidecar or private-volume settings changed.
			if info, err := os.Lstat(lockPath); err != nil || !info.Mode().IsRegular() {
				return ownedModelNeedsSidecar()
			}
		}
		// The portable no-window launcher uses this same CLI entry. Share
		// the desktop installation's lock rather than opening a second
		// service or inheriting the old service's model state.
		if err := os.MkdirAll(state, 0700); err != nil {
			return workspaceWriteError(err)
		}
		lock, err := acquireWorkspaceLock(lockPath)
		if err != nil {
			return err
		}
		defer lock.Release()
		if !residences.MoveInEnabled() {
			return ownedModelNeedsSidecar()
		}
	}
	if id == "" && residences.Identity() == "" {
		return entry.Invalid("Provide a world name, or mount a residence with --local <volume-directory> or --residence <name>=<volume-directory>.")
	}
	e := installedWorldEngine(*root, residences)
	return serveOpenedInstalled(ctx, serveCtx, e, id, *port, emit)
}

func installedWorldEngine(root string, residences entry.Residences) entry.Engine {
	return entry.NewCompiledEngine(root, residences, installedPrograms)
}

func serveOpenedInstalled(ctx, serveCtx context.Context, e entry.Engine, id string, port int, emit entry.Emit) error {
	// Keep startup validation on the parent context so early EOF does not
	// turn a valid mounted volume into an apparent verification failure.
	return entry.Serve(serveCtx, e, port, "", func(row entry.Row) error {
		if id != "" {
			if err := prepareInstalled(ctx, e, id); err != nil {
				return err
			}
		}
		if id != "" {
			row["url"] = row["url"].(string) + "?world=" + url.QueryEscape(id)
		}
		return emit(row)
	})
}

func prepareInstalled(ctx context.Context, e entry.Engine, id string) error {
	var empty bool
	if err := e.Do(ctx, "list", entry.Request{World: id}, func(list entry.Row) error {
		worlds := list["worlds"].([]entry.Row)
		empty = worlds[0]["count"] == 0
		return nil
	}); err != nil || !empty {
		return err
	}
	zero := 0
	return e.Do(ctx, "run", entry.Request{World: id, To: &zero}, func(entry.Row) error { return nil })
}

func collectMount(mounts *[]string) func(string) error {
	return func(spec string) error {
		*mounts = append(*mounts, spec)
		return nil
	}
}

func configuredResidences(ctx context.Context, mounts []string) (entry.Residences, error) {
	if len(mounts) == 0 {
		if value := strings.TrimSpace(os.Getenv("ORIGIN_RESIDENCE")); value != "" {
			separator := ";"
			if strings.ContainsRune(value, '\n') {
				separator = "\n"
			}
			mounts = strings.Split(value, separator)
		}
	}
	return entry.MountResidences(ctx, mounts)
}

func compact(v any) string { b, _ := json.Marshal(v); return string(b) }
func describe(id any, values map[string]any) string {
	var out []string
	for _, program := range installedPrograms {
		w := program.New()
		if w.ID != id {
			continue
		}
		for _, m := range w.Metrics {
			if v, ok := values[m.Key]; ok {
				out = append(out, fmt.Sprint(m.Name, " ", v, " ", m.Unit))
			}
		}
		for _, k := range w.EventFields {
			if v, ok := values[k]; ok {
				out = append(out, fmt.Sprint(k, "=", v))
			}
		}
	}
	return strings.Join(out, ", ")
}
func catalog(w entry.Row) string {
	var histories, controls []string
	for _, h := range w["histories"].([]entry.Row) {
		step := fmt.Sprintf("%s at step %v", h["name"], h["step"])
		if h["step"] == nil {
			step = fmt.Sprint(h["name"], " Pending review")
		}
		if x, ok := h["writer"].(entry.Row); ok && x != nil {
			step += fmt.Sprintf(" (process %v is writing)", x["pid"])
		}
		if h["legacy"] == true {
			step += " (legacy ledger; can be inspected or resumed)"
		}
		if h["forecast_original"] == "unverified" {
			step += fmt.Sprintf(" (An unverified forecast record with this name exists; next: show --forecast-original --history %s, using the same library and world)", h["name"])
		}
		histories = append(histories, step)
	}
	for _, c := range w["controls"].([]pack.Control) {
		limits := fmt.Sprintf("%g–%g %s", c.Min, c.Max, c.Unit)
		if len(c.Choices) > 0 {
			limits = strings.Join(c.Choices, "/")
		} else if c.Type == "string" && c.Min == 0 && c.Max == 0 {
			limits = strings.TrimSpace("String " + c.Unit)
		}
		controls = append(controls, strings.TrimRight(fmt.Sprintf("%s %s: %s. %s", c.Name, c.Key, limits, c.Note), " "))
	}
	if len(controls) == 0 {
		controls = []string{"none"}
	}
	seats := strings.Join(w["seats"].([]string), ", ")
	if seats == "" {
		seats = "none"
	}
	line := fmt.Sprintf("%s (%s, step size %s) Histories (%d): %s; editable: %s. Seats: %s", w["name"], w["id"], w["step_unit"], w["count"], strings.Join(histories, ", "), strings.Join(controls, "; "), seats)
	if command, ok := w["replace_input_cli"].(string); ok {
		line += fmt.Sprintf("; to test a replacement step: %s --world %s --history <parent-history> --at <target-step-minus-one>", command, w["id"])
	}
	return line
}
func plain(r entry.Row) string {
	if state, ok := r["state"].(map[string]any); ok && state["peer_abi"] == taskPeerABI {
		return plainTaskPeerView(r, state)
	}
	switch r["type"] {
	case "help", "task-view-text", "local-map-return":
		return fmt.Sprint(r["message"])
	case "replacement_options":
		return plainReplacementOptions(r)
	case "exam":
		return fmt.Sprint(r["message"])
	case "sightings-help":
		return fmt.Sprint(r["message"])
	case "sightings-sealed":
		return plainSealedWinterSightings(r["receipt"].(sightings.SealedWinterSightings))
	case "sightings":
		return plainWinterSightings(r["report"].(sightings.WinterSightingsReport))
	case "rule-futures":
		return plainRuleFutures(r)
	case "author-comparison":
		return plainAuthorComparison(r["report"].(authorComparisonReport))
	case "task-measure-preview", "task-measure-result":
		return compact(r)
	case "carried":
		if r["kind"] == "excerpt" {
			return fmt.Sprintf("Excerpt created: %s\nSteps %d–%d are included. To inspect the selected package, use origin-world open --bundle with its absolute path.", r["path"], r["first"], r["last"])
		}
		if root, ok := r["histories_dir"].(string); ok {
			return plainInstalledCarry(r, root)
		}
		return fmt.Sprintf("Carry bundle created: %s", r["path"])
	case "error":
		return strings.ReplaceAll(fmt.Sprint(r["message"], " ", r["next"]), "\n", " ")
	case "listening":
		address := fmt.Sprintf("Local JSON API: %s", r["url"])
		if headers, ok := r["headers"].(map[string]string); ok && len(headers) != 0 {
			required := make([]string, 0, len(headers))
			for name, value := range headers {
				required = append(required, name+": "+value)
			}
			slices.Sort(required)
			address += " (HTTP GET; required headers: " + strings.Join(required, "; ") + ")"
		}
		return address
	case "forecast_original":
		return plainForecastOriginal(r)
	case "catalog":
		var lines []string
		for _, w := range r["worlds"].([]entry.Row) {
			lines = append(lines, catalog(w))
		}
		return strings.Join(lines, "; ")
	case "step":
		return fmt.Sprintf("%s/%s completed step %d; ledger record %d: %s", r["world"], r["history"], r["step"], r["position"], describe(r["world"], r["state"].(map[string]any)))
	case "end":
		if receipt, ok := r["replace_input"].(entry.Row); ok {
			parent, child := receipt["parent"].(entry.Row), receipt["child"].(entry.Row)
			line := fmt.Sprintf("Requested replacement for step %d: %s → %s. Parent history %s verified through step %d: %s. Child history %s confirmed through step %d (record %d)",
				receipt["replaced_step"], receipt["old_intent"], receipt["new_intent"],
				parent["history"], parent["step"], parent["digest"], r["history"], child["step"], child["position"])
			if digest, ok := child["digest"].(string); ok {
				line += ": " + digest
			}
			if from, ok := receipt["unknown_from"].(int); ok {
				line += fmt.Sprintf(". Results for steps %d–%d are unknown", from, parent["step"])
			}
			return line + "."
		}
		if receipt, ok := r["borrow_actions"].(entry.Row); ok {
			line := fmt.Sprintf("Borrowed actions are planned for steps %d–%d; child history confirmed through step %d", receipt["target_from"], receipt["target_to"], r["step"])
			if from, ok := receipt["unknown_from"].(int); ok {
				line += fmt.Sprintf(", unconfirmed from step %d onward", from)
			}
			return line + ". Use show --json to inspect the borrowed actions and actual record."
		}
		if r["reason"] == "stopped" {
			return fmt.Sprintf("Stopped at step %d; ready to resume.", r["step"])
		}
		return fmt.Sprintf("Completed through step %d.", r["step"])
	case "stop":
		if r["requested"] == true {
			return "The writer has been asked to stop between steps."
		}
		return "No process is running."
	case "fork-preview":
		line := fmt.Sprintf("Branch preview (not executed); split point: step %d; final state: %v; public view: %s; available actions: %s",
			r["step"], r["done"], compact(r["view"]), compact(r["actions"]))
		if comparison, ok := r["proposal_comparison"].(*entry.LocalTaskProposalComparison); ok {
			line += "\n" + strings.Join(comparison.Lines, "\n")
		}
		return line
	case "fork":
		line := fmt.Sprintf("Branched from %s at step %d into %s; change %s was written to ledger record %d.", r["parent"], r["step"], r["history"], compact(r["change"]), r["position"])
		if source, ok := r["source"].(*entry.RecordedResidentFork); ok && source != nil {
			line += fmt.Sprintf(" Added acceptance ticket %s to the branch.", source.ReviewRef)
		}
		return line
	case "view":
		line := plainHistoryView(r)
		if hint := catchmentLessonOmissionHint(r); hint != "" {
			line += "\n" + hint
		}
		return line
	case "answer":
		values, _ := r["values"].([]entry.Row)
		moment, _ := r["at"].(entry.Row)
		parts := make([]string, 0, len(values))
		names := map[string]string{"calc": "calculation", "split": "branch", "made": "generated", "copy": "copy", "data": "data"}
		for _, v := range values {
			part := fmt.Sprintf("%v: no value at this level", v["key"])
			if v["value"] != nil {
				part = fmt.Sprintf("%v: %v %v", v["key"], v["value"], v["unit"])
			}
			method, _ := v["how"].(string)
			how := names[method]
			if how == "" {
				how = "not stated by the author"
				if p, ok := v["provenance"].(entry.Row); ok && p["reason"] != nil {
					how = fmt.Sprint(p["reason"])
				}
			}
			if prev, ok := v["prev"].(entry.Row); ok {
				part += fmt.Sprintf(" (%v is %v", prev["name"], prev["value"])
				if d, ok := v["delta"].(float64); ok {
					part += fmt.Sprintf(", difference %+g", d)
				}
				part += ")"
			} else if note, ok := v["prev_note"].(string); ok {
				part += " (" + note + ")"
			}
			if finer, ok := v["finer"].(entry.Row); ok {
				part += fmt.Sprintf("; reconciliation difference at lower level %v: %v", finer["n"], finer["diff"])
			}
			parts = append(parts, part+" · "+how)
		}
		place := ""
		if r["where_name"] != nil {
			place = fmt.Sprintf(", %v (%v)", r["where_name"], r["level"])
		}
		proof := "record fingerprint"
		if r["digest_scope"] == "history" {
			proof = fmt.Sprintf("full ledger fingerprint (verified through record %v)", r["digest_position"])
		}
		return fmt.Sprintf("%s%s; %s; ledger record %v verified, %s: %v.", moment["name"], place, strings.Join(parts, "; "), r["position"], proof, r["digest"])
	case "comparison":
		research := entry.ResearchComparisonLines(r)
		var lines []string
		for _, c := range r["comparisons"].([]entry.Row) {
			first := "Public segment states match"
			if p := c["first"].(*int); p != nil {
				first = fmt.Sprintf("First difference at step %d", *p)
			}
			rows := c["rows"].([]entry.Row)
			values := map[string]any{}
			for k, v := range rows[len(rows)-1]["delta"].(map[string]float64) {
				values[k] = v
			}
			other, _ := c["other"].(string)
			direction := "other history minus this history"
			if len(research) > 0 {
				parent, child := "Parent", "other branch"
				if history, ok := r["history"].(string); ok && history != "" {
					parent += " " + history
				}
				if other != "" {
					child += " " + other
				}
				direction = fmt.Sprintf("difference: %s minus %s", child, parent)
			}
			lines = append(lines, fmt.Sprintf("%s: %s, step %d (%s): %s.", other, first, c["through"], direction, describe(r["world"], values)))
		}
		if len(lines) > 1 {
			lines = append(lines, "Final values across runs: "+compact(r["distribution"])+".")
		}
		lines = append(lines, research...)
		lines = append(lines, entry.NativePerspectiveLines(r)...)
		lines = append(lines, r["warning"].(string), "Per-step differences are in --json.")
		paragraphs := lines[:0]
		for _, line := range lines {
			if line := strings.TrimSpace(line); line != "" {
				paragraphs = append(paragraphs, line)
			}
		}
		text := strings.Join(paragraphs, "\n")
		if r["original_verified"] == true {
			child := r["comparisons"].([]entry.Row)[0]["other"]
			return fmt.Sprintf("Original verified byte for byte: world %s, direct parent %s, direct child %s; branched after step %d, compared through step %d.\n",
				r["world"], r["history"], child, r["fork_at"], r["head"]) + text
		}
		return text
	}
	return compact(r)
}
