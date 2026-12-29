package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/localmap"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const localDecisionTimeout = 2 * time.Minute
const localMapUsage = "Local map: {run|show|verify|decide} --local-map <absolute-map.json> --root <absolute-ledger-directory> [--history name]; run initializes step 0 only, and only decide with a native resident seat advances the world." + "\n" + mapCarryUsage
const localMapGuide = `A local map file is one UTF-8 JSON document no larger than 32 KiB; it does not load code or a task. Example:
{"version":1,"title":"Ferry Crossing","start":"dock","places":[{"id":"dock","description":"Boat landing"},{"id":"loft","description":"Tower"}],"items":[{"id":"lamp","description":"Lamp","at":"dock"}],"routes":[{"from":"dock","to":"loft","requires":"lamp"}]}
Places: 1–16; items: 0–12; routes: 0–32 (at most 8 outgoing routes per place). IDs use lowercase letters, digits, underscores, or hyphens; begin with a letter and contain 1–32 characters. Titles are 1–96 bytes; descriptions are 1–120 bytes. Routes are one-way; requires is optional, and when requires is set, the item must be held for the route to be usable. Only one item can be carried. Text of up to 160 bytes may be left on an item at the current location or on a visible item. The map bytes determine the world ID. To read an existing ledger, select the exact same content; changing the map does not change an existing ledger.`

const localMapDecisionUsage = "Decide one step on a local map: origin-world decide --local-map <absolute-map.json> --root <absolute-ledger-directory> [--history name] [--at current-step] [--world map-ID]. stdin accepts one UTF-8 JSON line terminated by a newline, for example {\"op\":\"note\",\"text\":\"Here\"}; do not add --json, --action, or --data."

// runLocalDecision is a separate stdin/stdout protocol for a trusted local
// caller. In particular, errors and native run rows never enter stdout.
func runLocalDecision(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) int {
	terminal, _ := errOut.(*os.File)
	return runLocalDecisionStreams(ctx, args, in, out, errOut, terminal != nil && sitTerminal(terminal))
}

func runLocalDecisionStreams(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, terminal bool) int {
	flags := flag.NewFlagSet("decide", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	world, root, history, ruleFile, mapFile := "", "", "main", "", ""
	var task taskDecisionFlags
	var deferAnswer, allowLeave, takePrior, replyReceipt, toReply, replyPrior bool
	var binding, handoff, receive, priorFrom, priorTo, replyTo, replyStub string
	var branch, sameCut string
	var historySelected, mapSelected bool
	var at *int
	for name, target := range map[string]*string{
		"world": &world, "root": &root, "history": &history, "trusted-rule": &ruleFile,
		"digest": &task.digest, "trusted-fork": &task.forkFile,
		"action": &task.action, "data": &task.data,
		"work-root": &task.workRoot, "question": &task.question, "ticket": &task.ticket,
		"resume": &binding, "handoff": &handoff, "receive": &receive,
		"prior-question-from": &priorFrom, "prior-question-to": &priorTo,
		"reply-to": &replyTo, "stub": &replyStub,
		"branch": &branch, "same-cut-as": &sameCut,
	} {
		seen := false
		flags.Func(name, "", func(value string) error {
			if seen || value == "" {
				return errors.New("Arguments must be non-empty and may be supplied only once")
			}
			seen = true
			*target = value
			if name == "history" {
				historySelected = true
			}
			return nil
		})
	}
	for name, target := range map[string]*bool{
		"defer": &deferAnswer, "allow-leave-question": &allowLeave, "take-prior-question": &takePrior,
		"reply-receipt": &replyReceipt, "to-reply": &toReply, "prior": &replyPrior,
		"offer": &task.offer, "resident-offer": &task.residentOffer, "resident-data": &task.residentData,
		"adopt": &task.adopt, "inspect-source": &task.inspectSource, "inspect-fork": &task.inspectFork,
	} {
		flags.BoolFunc(name, "", func(value string) error {
			if *target || value != "true" {
				return errors.New("Mode parameters may be explicitly supplied only once")
			}
			*target = true
			return nil
		})
	}
	flags.Func("local-map", "", func(value string) error {
		if mapSelected {
			return errors.New("A parameter may be supplied only once")
		}
		mapSelected, mapFile = true, value
		return nil
	})
	flags.Func("trusted-next", "Explicitly select task-v1 successor rules in chain order (repeatable)", collectTrustedNext(&task.nextFiles))
	flags.Func("at", "", func(value string) error {
		n, err := strconv.Atoi(value)
		if at != nil || err != nil || n < 0 {
			return errors.New("The expected ledger head must be a non-negative integer and may be supplied only once")
		}
		at = &n
		return nil
	})
	var peerFile string
	flags.Func("trusted-peer", "", func(value string) error {
		if peerFile != "" || value == "" {
			return errors.New("--trusted-peer must be non-empty and may be supplied only once")
		}
		peerFile = value
		return nil
	})
	var reviewStep int
	flags.Func("review-step", "", func(value string) error {
		step, err := strconv.Atoi(value)
		if reviewStep != 0 || err != nil || step < 1 {
			return errors.New("The review step number must be a positive integer and may be supplied only once")
		}
		reviewStep = step
		return nil
	})
	var pastOffer bool
	flags.BoolFunc("past-offer", "", func(value string) error {
		if pastOffer || value != "true" {
			return errors.New("Mode parameters may be explicitly supplied only once")
		}
		pastOffer = true
		return nil
	})
	parseErr := flags.Parse(args)
	if count := pastTaskOfferTokens(args); count != 0 {
		if count == 1 && pastOffer && parseErr == nil && flags.NArg() == 0 && at != nil &&
			bareDecisionFlag(flags, args, "past-offer") &&
			pastTaskOfferSelection(selectedFlagSet(flags)) &&
			writePastTaskOffer(ctx, root, world, history, ruleFile, *at, task, out) == nil {
			return 0
		}
		fmt.Fprintln(errOut, pastTaskOfferRejected)
		return 1
	}
	if parseErr == nil && (replyTo != "" || replyStub != "" || replyPrior) {
		if replyTo == "" || replyStub == "" || flags.NArg() != 0 || !selectedFlagSet(flags).only("reply-to", "stub", "prior") ||
			replyPrior && !bareDecisionFlag(flags, args, "prior") {
			fmt.Fprintln(errOut, "decide:", localReplyToUsage)
			return 1
		}
		return runLocalReplyTo(ctx, replyTo, replyStub, replyPrior, in, out, errOut)
	}
	const decisionBranchUsage = "origin-world decide --world WORLD --root LEDGER [--history PARENT] --branch NEW [--same-cut-as FIRST-BRANCH] [--at STEP]"
	if parseErr == nil && (branch != "" || sameCut != "") {
		if world == "" || root == "" || branch == "" || flags.NArg() != 0 ||
			!selectedFlagSet(flags).only("world", "root", "history", "branch", "same-cut-as", "at") {
			fmt.Fprintln(errOut, "Usage:", decisionBranchUsage)
			return 1
		}
		ctx, cancel := context.WithTimeout(ctx, localDecisionTimeout)
		defer cancel()
		e := installedWorldEngine(root, entry.Residences{})
		outcome, err := e.DecideLocalBranch(ctx, world, history, branch, sameCut, at, func(offer entry.LocalBranchOffer) ([]byte, error) {
			if _, err := fmt.Fprintf(errOut, "Decision branch %s starts after step %d. Inspect it before any recovery; do not ask again. Only an already-held reply may use --history %s --at %d --resume %s.\n", branch, offer.At, branch, offer.At, offer.ResumeMark); err != nil {
				return nil, err
			}
			return exchangeLocalDecision(ctx, in, out, offer.Public)
		})
		if outcome.Confirmed {
			fmt.Fprintf(errOut, "Decision branch %s recorded step %d. Use show on that branch to inspect the native result.\n", branch, outcome.Step)
		}
		return finishLocalDecision(errOut, err, false, outcome)
	}
	if parseErr != nil || flags.NArg() != 0 || world == "" && !mapSelected || root == "" {
		if mapSelected || decisionFlagToken(flags, args, "local-map") != "" {
			if errors.Is(parseErr, flag.ErrHelp) {
				fmt.Fprintln(errOut, localMapDecisionUsage)
				fmt.Fprintln(errOut, localMapGuide)
			} else {
				fmt.Fprintln(errOut, "decide: invalid arguments; nothing was written.")
				fmt.Fprintln(errOut, localMapDecisionUsage)
			}
			return 1
		}
		fmt.Fprintln(errOut, "Usage: origin-world decide --world <world ID> --root <local ledger directory> [--history <history name>] [--at <current step>] [--trusted-rule <rule.star>]; task-v1 action mode requires --at and may use --digest, --offer, --resident-offer, --adopt, --inspect-source, --trusted-fork B.star (once), --trusted-next C.star (repeatable in chain order; requires --trusted-fork); adopting a work bundle requires --work-root, --question, and --ticket. A resident prompt with data and work-bundle adoption both require --resident-data. To inspect a fork's source, use --inspect-fork --history <child branch> without --at; --work-root may be explicitly selected. Built-in seats can use --at with --defer [--handoff DIR], --resume <local marker>, or --receive DIR. To voluntarily leave a question for the next holder, use --defer --handoff DIR --allow-leave-question; to route an adjacent question read-only, use --at N --prior-question-from OLD --prior-question-to NEW [--take-prior-question].")
		fmt.Fprintln(errOut, "Direct action: decide --root LEDGER --world WORLD-ID --trusted-rule RULE.star [--history HISTORY] --at CURRENT-STEP --digest FULL-LEDGER-HEAD-FINGERPRINT --action PUBLIC-ACTION --data '<JSON object>'. Copy the ledger head from ordinary show output; do not combine this with another mode.")
		fmt.Fprintln(errOut, localMapUsage)
		fmt.Fprintln(errOut, localMapDecisionUsage)
		if errors.Is(parseErr, flag.ErrHelp) {
			fmt.Fprintln(errOut, "Branch one native decision:", decisionBranchUsage)
			fmt.Fprintln(errOut, localReplyToUsage)
			fmt.Fprintln(errOut, localPriorLeaveGuide)
			fmt.Fprintln(errOut, localPriorDeliveryGuide)
			fmt.Fprintln(errOut, entry.ResidentSourceReadGuide)
			fmt.Fprintln(errOut, "Local read-only review of a direct response: decide --root <original ledger> --world <built-in world> [--history <original history>] --review-step <recorded direct-response step>")
			fmt.Fprintln(errOut, pastTaskOfferUsage)
			fmt.Fprintln(errOut, localMapGuide)
		}
		fmt.Fprintln(errOut, taskPeerDecisionUsage)
		return 1
	}
	if peerFile != "" {
		return runTaskPeerDecisionCLI(ctx, selectedFlagSet(flags), root, world, history, ruleFile, peerFile, at, task.digest, in, out, errOut)
	}
	// A pipe on stdin is normal here. Only stderr being a real terminal
	// enables human status; stdout and nonterminal callers keep their wire.
	mapTerminal := mapSelected && terminal &&
		selectedFlagSet(flags).only("local-map", "root", "world", "history", "at")

	if reviewStep != 0 && !selectedFlagSet(flags).only("review-step", "world", "root", "history") {
		fmt.Fprintln(errOut, "decide: reviewing a direct response accepts only --root, --world, --history, and --review-step; do not combine with another mode")
		return 1
	}
	if mapSelected && mapFile == "" {
		return finishLocalDecision(errOut, errors.New("--local-map requires a non-empty map path"), mapTerminal, entry.LocalDecisionOutcome{})
	}
	if task.inspectFork && !historySelected {
		fmt.Fprintln(errOut, "decide: --inspect-fork needs an explicit --history")
		return 1
	}
	if task.residentData && !bareDecisionFlag(flags, args, "resident-data") {
		fmt.Fprintln(errOut, "decide: --resident-data must be given as a bare flag, with no value")
		return 1
	}
	direct := task.action != "" || task.data != ""
	if mapSelected && direct {
		fmt.Fprintln(errOut, "decide: a local map does not accept --action or --data; nothing was written.")
		fmt.Fprintln(errOut, localMapDecisionUsage)
		return 1
	}
	if direct && (task.action == "" || task.data == "" || at == nil || task.digest == "" || ruleFile == "" ||
		!selectedFlagSet(flags).only("root", "world", "history", "trusted-rule", "trusted-fork", "trusted-next", "at", "digest", "action", "data")) {
		fmt.Fprintln(errOut, "decide: direct action requires an explicitly selected --trusted-rule and --at, --digest, --action, and --data; do not combine with another mode")
		return 1
	}
	taskOnly := task.offer || task.residentOffer || task.residentData || task.adopt || task.inspectSource || task.inspectFork || task.digest != "" || task.forkFile != "" || len(task.nextFiles) != 0 || task.usingWorkVolume()
	if mapSelected && (ruleFile != "" || taskOnly) {
		fmt.Fprintln(errOut, "decide: --local-map cannot be combined with trusted-rule or task-v1 parameters")
		return 1
	}
	if replyReceipt && (receive == "" || !bareDecisionFlag(flags, args, "reply-receipt")) {
		fmt.Fprintln(errOut, "decide: --reply-receipt is only for --receive and must be given as a bare flag")
		return 1
	}
	if deferAnswer || binding != "" || handoff != "" || receive != "" {
		if at == nil || ruleFile != "" || taskOnly || handoff != "" && !deferAnswer ||
			deferAnswer && (binding != "" || receive != "") || binding != "" && receive != "" {
			fmt.Fprintln(errOut, "decide: deferred use of a built-in seat requires --at and exactly one of --defer [--handoff DIR], --resume, or --receive DIR; do not combine with explicitly selected rules or task-v1 parameters")
			return 1
		}
	}
	if allowLeave && (!deferAnswer || handoff == "") {
		fmt.Fprintln(errOut, "decide: --allow-leave-question can only be added to --defer --handoff DIR")
		return 1
	}
	if priorFrom != "" || priorTo != "" || takePrior || toReply {
		if at == nil || priorFrom == "" || priorTo == "" || deferAnswer || binding != "" || handoff != "" ||
			receive != "" || allowLeave || ruleFile != "" || taskOnly || toReply &&
			(!bareDecisionFlag(flags, args, "to-reply") || !selectedFlagSet(flags).only(
				"root", "world", "history", "at", "prior-question-from", "prior-question-to", "take-prior-question", "to-reply")) {
			fmt.Fprintln(errOut, "decide: claiming a previous question requires --at and both handoff directories; do not combine with another mode")
			return 1
		}
	}
	ctx, cancel := context.WithTimeout(ctx, localDecisionTimeout)
	defer cancel()
	if direct || strings.HasPrefix(world, "task-") && ruleFile != "" {
		if err := runTaskDecision(ctx, root, world, history, ruleFile, at, task, in, out); err != nil {
			message := err.Error()
			if direct {
				message = escapeTaskTerminal(message)
			}
			fmt.Fprintln(errOut, "decide:", message)
			return 1
		}
		return 0
	}
	if taskOnly {
		fmt.Fprintln(errOut, "decide: task-v1 options need an explicit task world and --trusted-rule")
		return 1
	}
	var e entry.Engine
	var err error
	if mapSelected {
		e, world, err = localMapEngine(root, mapFile, world)
	} else {
		e, err = localWorldEngine(root, ruleFile)
	}
	if err != nil {
		return finishLocalDecision(errOut, err, mapTerminal, entry.LocalDecisionOutcome{})
	}
	switch {
	case reviewStep != 0:
		err = writeLocalDecisionReview(ctx, e, world, history, reviewStep, out)
	case toReply:
		err = writeLocalPriorDelivery(ctx, e, world, history, *at, priorFrom, priorTo, takePrior, out, errOut)
	case priorFrom != "":
		err = writeLocalPriorQuestion(ctx, e, world, history, *at, priorFrom, priorTo, takePrior, out)
	case allowLeave:
		err = e.DeferShareableLocalDecisionHandoff(ctx, world, history, *at, handoff)
	case handoff != "":
		err = e.DeferLocalDecisionHandoff(ctx, world, history, *at, handoff)
	case receive != "" && replyReceipt:
		err = e.ReceiveLocalDecisionHandoffWithReceipt(ctx, world, history, *at, receive)
	case receive != "":
		err = e.ReceiveLocalDecisionHandoff(ctx, world, history, *at, receive)
	case deferAnswer:
		err = e.DeferLocalDecision(ctx, world, history, *at, func(public []byte, mark string) error {
			if err := writeDecisionLine(errOut, []byte(mark)); err != nil {
				return err
			}
			return writeDecisionLine(out, public)
		})
	case binding != "":
		err = e.ResumeLocalDecision(ctx, world, history, *at, binding, func() ([]byte, error) {
			return exchangeLocalDecision(ctx, in, out, nil)
		})
	case mapTerminal:
		return runLocalMapDecisionInTerminal(ctx, e, world, history, at, in, out, errOut)
	case ruleFile == "" && !mapSelected:
		err = runLocalDecisionWithHandoff(ctx, e, world, history, at, in, out, errOut, terminal)
	default:
		err = e.DecideLocal(ctx, world, history, at, func(public []byte) ([]byte, error) {
			return exchangeLocalDecision(ctx, in, out, public)
		})
	}
	code := finishLocalDecision(errOut, err, false, entry.LocalDecisionOutcome{})
	switch {
	case code == 0 && terminal && handoff != "":
		fmt.Fprintf(errOut, "Handoff ready."+localDecisionHandoffGuide+"\n", entry.LocalReplyLimit)
	case receive != "" && errors.Is(err, entry.ErrLocalHandoffAnswerMissing):
		fmt.Fprintf(errOut, localDecisionHandoffGuide+"\n", entry.LocalReplyLimit)
	}
	return code
}

const localDecisionHandoffGuide = "Host: ready/ is only a readiness marker, not a submitted reply. Forward the prompt in the original public/question.json, the authorized reply destination (a temporary file may be created in that same directory), and the entire following line beginning with \"For the answerer:\" to the authorized holder of this question. They choose their own private stub; do not forward the entire handoff directory or marker. After public/decision.json has been delivered, use the original locator and --at with --receive <original handoff directory> to receive the answer. Add --reply-receipt only if both parties agreed to verify the answer, then wait for public/reply-request.json to be delivered." + localPriorDeliveryGuide + "\n" + localReplyRecipientGuide

func finishLocalDecision(out io.Writer, err error, mapTerminal bool, outcome entry.LocalDecisionOutcome) int {
	code := 0
	if err != nil {
		fmt.Fprintln(out, "decide:", err)
		code = 1
	}
	if mapTerminal {
		reportLocalMapDecision(out, outcome)
	}
	return code
}

const localMapDecisionBefore = "decide: the prompt is not a receipt. If you did not see the result, use verify / show with the same map, ledger directory, and history to check the step after the prompt's at and its action; do not resend."

func runLocalMapDecisionInTerminal(ctx context.Context, e entry.Engine, world, history string, at *int, in io.Reader, out, errOut io.Writer) int {
	outcome, err := e.DecideLocalWithOutcome(ctx, world, history, at, func(public []byte) ([]byte, error) {
		if err := writeDecisionLine(errOut, []byte(localMapDecisionBefore)); err != nil {
			return nil, err
		}
		return exchangeLocalDecision(ctx, in, out, public)
	})
	// Print only after the writer returns. Unwinding an interrupted write
	// cannot turn an unassigned outcome into a "not written" assertion.
	return finishLocalDecision(errOut, err, true, outcome)
}

func reportLocalMapDecision(out io.Writer, outcome entry.LocalDecisionOutcome) {
	var message string
	switch {
	case outcome.Confirmed:
		message = fmt.Sprintf("This operation wrote step %d; use show --at %d with the same map, ledger directory, and history to verify it.", outcome.Step, outcome.Step)
	case outcome.Step != 0:
		message = fmt.Sprintf("The write at step %d was not confirmed; do not resubmit. With the same --local-map, --root, and --history, run verify first (omit --at), then compare show --at %d --json for that step's action and response summary, not just the ledger head.", outcome.Step, outcome.Step)
	default:
		message = "Nothing was written. If an earlier attempt's result is unclear, use verify / show with the same map, ledger directory, and history to check the original target step and action; do not resend."
	}
	// A broken terminal notice neither changes the journal nor the exit
	// contract. The question exchange already warned against retrying blind.
	_ = writeDecisionLine(out, []byte("decide: "+message))
}

func writeLocalDecisionReview(ctx context.Context, e entry.Engine, world, history string, step int, out io.Writer) error {
	review, err := e.ReviewLocalDecision(ctx, world, history, step)
	if err != nil {
		return err
	}
	wire, err := json.Marshal(review)
	if err != nil {
		return err
	}
	return writeDecisionLine(out, wire)
}

func runLocalMap(ctx context.Context, cmd entry.Command, verify bool, root, path, world string, seen selectedFlags, fields map[string]json.RawMessage, emit entry.Emit) error {
	allowed := []string{"root", "json", "world", "history", "local-map"}
	if !verify {
		allowed = append(allowed, "to")
		if cmd.Name == "show" {
			allowed = append(allowed, "at", "from")
		}
	}
	if !seen.only(allowed...) {
		return entry.Invalid("--local-map cannot be combined with trusted-rule, task, input, or filter parameters; verify checks only the full ledger")
	}
	if !seen["root"] || seen["world"] && world == "" {
		return entry.Invalid(localMapUsage)
	}
	e, id, err := localMapEngine(root, path, world)
	if err != nil {
		return err
	}
	fields["world"], err = json.Marshal(id)
	if err != nil {
		return err
	}
	r, err := decodeWorldCLIRequest(cmd, fields)
	if err != nil {
		return err
	}
	if cmd.Name == "run" {
		if r.To != nil && *r.To != 0 {
			return entry.Invalid("Local-map run initializes step 0 only; use decide to advance one step")
		}
		zero := 0
		r.To = &zero
	}
	// The ordinary native show path verifies the complete ledger before
	// emitting any view. The CLI check above forbids a projection for verify.
	return e.Do(ctx, cmd.Name, r, emit)
}

func localMapEngine(root, path, world string) (entry.Engine, string, error) {
	if !filepath.IsAbs(root) {
		return entry.Engine{}, "", entry.Invalid(localMapUsage)
	}
	// Allow a fresh book directory, but do not route its creation through
	// a network volume, linked ancestor, or special filesystem object.
	root = filepath.Clean(root)
	for parent := root; ; parent = filepath.Dir(parent) {
		err := timeline.CheckPortableDirectory(parent)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) || parent == filepath.Dir(parent) {
			return entry.Engine{}, "", fmt.Errorf("--root: %w", err)
		}
	}
	m, err := localmap.Load(path)
	if err != nil {
		return entry.Engine{}, "", fmt.Errorf("--local-map: %w", err)
	}
	if world != "" && world != m.ID() {
		return entry.Engine{}, "", entry.Invalid("--world does not match the selected map snapshot")
	}
	e := entry.NewCompiledEngine(root, entry.Residences{}, []entry.CompiledWorld{entry.ResidentWorld(m.Program)})
	return e, m.ID(), nil
}

func writeLocalPriorQuestion(ctx context.Context, e entry.Engine, world, history string, at int, from, to string, take bool, out io.Writer) error {
	prior, err := e.ReadLocalDecisionPriorQuestion(ctx, world, history, at, from, to, take)
	if err != nil {
		return err
	}
	wire, err := json.Marshal(prior)
	if err != nil {
		return err
	}
	return writeDecisionLine(out, wire)
}

// The flag package treats a bare bool and --name=true identically.
func bareDecisionFlag(flags *flag.FlagSet, args []string, name string) bool {
	return decisionFlagToken(flags, args, name) == "--"+name
}

// Skip known option values that merely look like flags. This can also
// locate --local-map after an invalid option stopped the real parser.
func decisionFlagToken(flags *flag.FlagSet, args []string, name string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			break
		}
		key, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if key == name {
			return arg
		}
		if f := flags.Lookup(key); f != nil && !assigned && !isBoolFlag(f) {
			i++
		}
	}
	return ""
}

func exchangeLocalDecision(ctx context.Context, in io.Reader, out io.Writer, public []byte) ([]byte, error) {
	return localDecisionIO(ctx, func() ([]byte, error) {
		if public != nil {
			if err := writeDecisionLine(out, public); err != nil {
				return nil, err
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return readLocalReply(in)
	})
}

func localDecisionIO(ctx context.Context, exchange func() ([]byte, error)) ([]byte, error) {
	type received struct {
		reply []byte
		err   error
	}
	done := make(chan received, 1)
	go func() {
		if err := ctx.Err(); err != nil {
			done <- received{err: err}
			return
		}
		reply, err := exchange()
		done <- received{reply: reply, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-done:
		return result.reply, result.err
	}
}

func writeDecisionLine(out io.Writer, body []byte) error {
	line := append(body, '\n')
	n, err := out.Write(line)
	if err == nil && n != len(line) {
		return io.ErrShortWrite
	}
	return err
}

func readLocalReply(in io.Reader) ([]byte, error) {
	reader := bufio.NewReaderSize(in, entry.LocalReplyLimit+2) // optional CR + required LF
	line, err := reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, errors.New("The local decision response exceeds the size limit")
	}
	if errors.Is(err, io.EOF) {
		return nil, errors.New("No complete one-line local decision response was received")
	}
	if err != nil {
		return nil, err
	}
	reply := bytes.TrimSuffix(line[:len(line)-1], []byte{'\r'})
	if len(reply) > entry.LocalReplyLimit {
		return nil, errors.New("The local decision response exceeds the size limit")
	}
	return reply, nil
}
