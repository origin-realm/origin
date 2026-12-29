package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const sitUsage = "Local resident: origin-world sit --root <absolute ledger directory> --world <full task ID> --history <history name> --trusted-rule <absolute rule path.star> [--trusted-fork <absolute successor rule path.star> [--trusted-next <absolute successor rule path.star>…]]\n" +
	"Take a seat from a full bundle: origin-world sit --bundle <absolute path to the bundle or local copy> (requires a single-rule, unbranched task-v1 main history with a commit and no work book; confirm trust explicitly each time in a local terminal. Do not combine with other target selectors.)"

func runSitCLI(ctx context.Context, args []string, in, out *os.File, errOut io.Writer) int {
	target, err := parseSitTarget(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(out, sitUsage)
		return 0
	}
	if err == nil {
		switch {
		case !sitTerminal(in) || !sitTerminal(out):
			err = errors.New("Use a local interactive terminal. Pipes, redirection, and prerecorded replies are not accepted")
		case target.bundleDir != "":
			err = takeMainCarryFromExecutable(ctx, target.bundleDir, bufio.NewReaderSize(in, entry.LocalReplyLimit+2), out)
		default:
			err = runTaskSit(ctx, target, in, out)
		}
	}
	if err != nil {
		fmt.Fprintln(errOut, "sit:", escapeTaskTerminal(err.Error()))
		return 1
	}
	return 0
}

type sitTarget struct {
	root, world, history, ruleFile, forkFile string
	nextFiles                                []string
	bundleDir                                string
}

func parseSitTarget(args []string) (sitTarget, error) {
	var target sitTarget
	flags := flag.NewFlagSet("sit", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for name, field := range map[string]*string{
		"root": &target.root, "world": &target.world, "history": &target.history,
		"trusted-rule": &target.ruleFile, "trusted-fork": &target.forkFile,
		"bundle": &target.bundleDir,
	} {
		flags.Func(name, "", func(value string) error {
			if *field != "" || strings.TrimSpace(value) == "" {
				return errors.New("Select each argument explicitly, at most once, with a nonempty value")
			}
			*field = value
			return nil
		})
	}
	flags.Func("trusted-next", "", collectTrustedNext(&target.nextFiles))
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return target, err
	}
	if err != nil || flags.NArg() != 0 {
		return target, entry.Invalid(sitUsage)
	}
	if target.bundleDir != "" {
		if !filepath.IsAbs(target.bundleDir) || !selectedFlagSet(flags).only("bundle") {
			return target, entry.Invalid(sitUsage)
		}
		return target, nil
	}
	if target.world == "" || target.history == "" ||
		!filepath.IsAbs(target.root) || !filepath.IsAbs(target.ruleFile) ||
		target.forkFile != "" && !filepath.IsAbs(target.forkFile) ||
		target.forkFile == "" && len(target.nextFiles) != 0 {
		return target, entry.Invalid(sitUsage)
	}
	for _, path := range target.nextFiles {
		if !filepath.IsAbs(path) {
			return target, entry.Invalid(sitUsage)
		}
	}
	return target, nil
}

type sitHead struct {
	step        int
	digest, law string
	view        json.RawMessage
	actions     []string
	done        bool
}

// Read the current, verified cut only. Its digest is the same pin that Direct
// will independently check, not a digest for an old --at snapshot.
func readSitHead(ctx context.Context, e entry.Engine, target sitTarget) (sitHead, error) {
	var row entry.Row
	err := e.Do(ctx, "show", entry.Request{World: target.world, History: target.history}, func(r entry.Row) error {
		row = r
		return nil
	})
	if err != nil {
		return sitHead{}, err
	}
	return sitHeadFromRow(row, target.world, target.history)
}

func sitHeadFromRow(row entry.Row, world, history string) (sitHead, error) {
	step, stepOK := row["head"].(int)
	digest, digestOK := row["digest"].(string)
	state, stateOK := row["state"].(map[string]any)
	law, lawOK := state["law"].(string)
	view, viewOK := state["view"].(json.RawMessage)
	actions, actionsOK := state["actions"].([]string)
	done, doneOK := state["done"].(bool)
	if !stepOK || step < 0 || row["step"] != step || !digestOK || bridge.Digest(digest).Validate() != nil ||
		!stateOK || !lawOK || !viewOK || !actionsOK || !doneOK || row["type"] != "view" || row["verified"] != true ||
		row["world"] != world || row["history"] != history {
		return sitHead{}, errors.New("Could not read a verified public head for the selected history")
	}
	return sitHead{step: step, digest: digest, law: law, view: view, actions: actions, done: done || step >= taskMaxSteps}, nil
}

type sitMenu struct {
	scene   string
	choices []sitChoice
}

type sitChoice struct {
	say, action, write string
	data               map[string]json.RawMessage
}

var errSitNoScene = errors.New("The current step has no public scene and choices that conform to sit-v1")

func (h sitHead) menu(host taskHost) (sitMenu, error) {
	index, ok := host.index[h.law]
	if !ok || index < 0 || index >= len(host.laws) || host.laws[index].id != h.law {
		return sitMenu{}, errors.New("The current rule is not bound to the local author's original source. The resident seat is unavailable")
	}
	_, remaining, _ := strings.Cut(host.laws[index].source, "\n")
	marker, _, lf := strings.Cut(remaining, "\n")
	if lf {
		marker = strings.TrimSuffix(marker, "\r")
	}
	if marker != "# origin-world: sit-v1" {
		return sitMenu{}, errors.New("The current rule does not enable the resident seat on the second line of its source")
	}

	// The host's Starlark JSON encoder emits unique object keys. Only this
	// exact top-level key in the public view is interpreted; no prose is read
	// as instructions, and no private state or events are consumed.
	var view, fields map[string]json.RawMessage
	var scene string
	var options []json.RawMessage
	if json.Unmarshal(h.view, &view) != nil || json.Unmarshal(view["sit"], &fields) != nil ||
		len(fields) != 2 || !sitText(fields["scene"], &scene) ||
		json.Unmarshal(fields["choices"], &options) != nil || options == nil {
		return sitMenu{}, errSitNoScene
	}
	menu := sitMenu{scene: scene}
	for i, raw := range options {
		choice, ok := h.choice(raw)
		if !ok {
			return sitMenu{}, fmt.Errorf("Public choice %d at the current step does not conform to sit-v1. Submission is disabled", i+1)
		}
		menu.choices = append(menu.choices, choice)
	}
	if h.done {
		menu.choices = nil
	}
	return menu, nil
}

func (h sitHead) choice(raw json.RawMessage) (sitChoice, bool) {
	var fields map[string]json.RawMessage
	var choice sitChoice
	if json.Unmarshal(raw, &fields) != nil || len(fields) < 3 || len(fields) > 4 ||
		!sitText(fields["say"], &choice.say) || !sitText(fields["action"], &choice.action) ||
		!slices.Contains(h.actions, choice.action) || json.Unmarshal(fields["data"], &choice.data) != nil ||
		choice.data == nil || len(fields) == 4 && !sitText(fields["write"], &choice.write) ||
		len(choice.data) == 0 && choice.write == "" || choice.data[choice.write] != nil && choice.write != "" {
		return sitChoice{}, false
	}
	for _, val := range choice.data {
		if !sitScalar(val) {
			return sitChoice{}, false
		}
	}
	return choice, true
}

// Labels and write keys must have something to say; an author's data string
// may be empty. Terminal-unsafe runes are quoted separately on output.
func sitText(raw json.RawMessage, dst *string) bool {
	return json.Unmarshal(raw, dst) == nil && strings.TrimSpace(*dst) != "" && sitOneLine(*dst)
}

func sitOneLine(line string) bool {
	return utf8.ValidString(line) && !strings.ContainsAny(line, "\r\n\v\f\u0085\u2028\u2029")
}

func sitScalar(raw json.RawMessage) bool {
	switch string(raw) {
	case "null", "true", "false":
		return true
	}
	if len(raw) > 0 && raw[0] == '"' {
		var value string
		return json.Unmarshal(raw, &value) == nil && sitOneLine(value)
	}
	_, err := strconv.ParseInt(string(raw), 10, 64)
	return err == nil
}

func runTaskSit(ctx context.Context, target sitTarget, in io.Reader, out io.Writer) error {
	source, err := readTrustedSource(target.ruleFile)
	if err != nil {
		return err
	}
	host, err := loadTaskHost(source, target.forkFile, target.nextFiles, readTrustedSource)
	if err != nil {
		return err
	}
	return sitTaskWithHost(ctx, target, host, bufio.NewReaderSize(in, entry.LocalReplyLimit+2), out, nil)
}

func sitTaskWithHost(ctx context.Context, target sitTarget, host taskHost, reader *bufio.Reader, out io.Writer, carry *mainCarrySeat) error {
	e := host.bind(entry.Engine{Root: target.root})
	if e.LocalTaskRuleID != target.world {
		return errors.New("The selected world ID does not match the first selected rule")
	}
	for {
		head, err := readSitHead(ctx, e, target)
		if err != nil {
			return err
		}
		canReview := carry.canReview(head)
		menu, err := head.menu(host)
		if err != nil && !(canReview && head.done && errors.Is(err, errSitNoScene)) {
			return err
		}
		if canReview {
			if err := writeSitCurrentHead(out, head); err != nil {
				return err
			}
		}
		if err == nil {
			if err := writeSitMenu(out, head.step, menu); err != nil {
				return err
			}
		}
		if len(menu.choices) == 0 {
			if _, err := fmt.Fprintln(out, "There are no resident choices at this step."); err != nil {
				return err
			}
			if canReview {
				return carry.offerReview(ctx, reader, out, target, head)
			}
			return nil
		}
		request, err := readSitChoice(ctx, reader, out, target, head, menu, canReview)
		if errors.Is(err, errSitReview) {
			return carry.review(ctx, reader, out, target, head)
		}
		if errors.Is(err, errSitLeave) {
			_, err = fmt.Fprintln(out, "Left the seat. This input was not sent. Earlier entries remain.")
			return err
		}
		var mistyped sitMistyped
		if errors.As(err, &mistyped) {
			if _, err := fmt.Fprintln(out, mistyped, "Reading the current scene again."); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		receipt, err := e.DecideTaskLocal(ctx, target.world, target.history, request, nil)
		if err != nil {
			if reportErr := reportSitUnconfirmed(ctx, e, host, target, head.step, out); reportErr != nil {
				return fmt.Errorf("No verifiable receipt was received and the read-back was incomplete. Whoever opened this seat should check entries after step %d in the same history. Do not resubmit: %w", head.step, err)
			}
			return fmt.Errorf("The read-only check still found no verifiable receipt for this submission. Do not resubmit: %w", err)
		}
		current, another, err := rereadSit(ctx, e, host, target, receipt, out, carry != nil)
		if err != nil {
			return fmt.Errorf("Step %d was written, but the receipt or read-back could not be displayed in full. Use show on the original history to verify it. Do not resubmit: %w", receipt.Step, err)
		}
		canReview = carry.canReview(current) && current.matchesReceipt(target, receipt)
		if carry != nil && !current.matchesReceipt(target, receipt) {
			if _, err := fmt.Fprintln(out, "The head shown in the read-back does not match this receipt. Your selection was not changed. To review the bundle, reopen the seat at the current head."); err != nil {
				return err
			}
		}
		if !another {
			if canReview {
				return carry.offerReview(ctx, reader, out, target, current)
			}
			return nil
		}
		prompt := "Want to take another action? Enter 1 to read the ledger again, or hand the terminal to the next person and have them enter 1. Press Enter to leave."
		if canReview {
			prompt += " " + mainReviewInvitation
		}
		next, err := sitPrompt(ctx, reader, out, prompt)
		if err == nil && next == "review-bundle" && canReview {
			return carry.review(ctx, reader, out, target, current)
		}
		if errors.Is(err, io.EOF) || err == nil && next != "1" {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func writeSitMenu(out io.Writer, step int, menu sitMenu) error {
	var text strings.Builder
	fmt.Fprintf(&text, "The host just verified the current step: %d.\n", step)
	fmt.Fprintln(&text, "Submitting leaves a record, and your text may become public. Do not enter secrets. Names and seats in the world do not verify anyone's identity.")
	fmt.Fprintf(&text, "Author's scene: %s\n", strconv.Quote(menu.scene))
	if len(menu.choices) > 0 {
		fmt.Fprintln(&text, "Author's preview (not a recorded result):")
	}
	for i, choice := range menu.choices {
		fmt.Fprintf(&text, "  %d. %s\n", i+1, strconv.Quote(choice.say))
	}
	_, err := io.WriteString(out, text.String())
	return err
}

var errSitLeave = errors.New("Leave the seat")

type sitMistyped string

func (err sitMistyped) Error() string { return string(err) }

func readSitChoice(ctx context.Context, reader *bufio.Reader, out io.Writer, target sitTarget, head sitHead, menu sitMenu, canReview bool) (entry.LocalTaskDecision, error) {
	var request entry.LocalTaskDecision
	prompt := "Enter a choice number, or press Enter or enter 0 to leave the seat."
	if canReview {
		prompt += " " + mainReviewInvitation
	}
	line, err := sitAnswer(ctx, reader, out, prompt)
	if err != nil {
		return request, err
	}
	if canReview && line == "review-bundle" {
		return request, errSitReview
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(menu.choices) || strconv.Itoa(n) != line {
		if line == "0" {
			return request, errSitLeave
		}
		return request, sitMistyped("That is not a choice number at this step. This input was not sent. Earlier entries remain.")
	}
	choice := menu.choices[n-1]
	data := choice.data
	if choice.write != "" {
		line, err := sitAnswer(ctx, reader, out, "Write one line for "+strconv.Quote(choice.write)+"; press Enter to leave.")
		if err != nil {
			return request, err
		}
		value, err := json.Marshal(line)
		if err != nil {
			return request, err
		}
		// A turn never mutates the author's fixed data or carries writing
		// into another choice or the next resident's turn.
		data = make(map[string]json.RawMessage, len(choice.data)+1)
		for key, value := range choice.data {
			data[key] = value
		}
		data[choice.write] = value
	}
	wire, err := json.Marshal(data)
	if err != nil {
		return request, err
	}
	// The native entry wraps these same bytes in its customary data string.
	// Reject oversized replies before showing a confirmation.
	envelope, err := json.Marshal(map[string]string{"action": choice.action, "data": string(wire)})
	if err != nil || len(envelope) > entry.LocalReplyLimit {
		return request, errors.New("This line plus the fixed data for this step exceeds the native submission size limit. Nothing was sent")
	}

	code, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return request, fmt.Errorf("Could not generate the confirmation code for this submission. Nothing was sent: %w", err)
	}
	check := fmt.Sprintf("%06d", code.Int64())
	if err := writeSitConfirmation(out, target, head, choice.action, wire); err != nil {
		return request, err
	}
	line, err = sitAnswer(ctx, reader, out, "Review the submission, then enter the six-digit code "+check+" to send it, or press Enter to leave.")
	if err != nil {
		return request, err
	}
	if line != check {
		return request, sitMistyped("The confirmation code did not match. This input was not sent. Earlier entries remain.")
	}
	return entry.LocalTaskDecision{
		At: head.step, Digest: head.digest, Direct: &entry.LocalTaskChoice{Action: choice.action, Data: wire},
	}, nil
}

func writeSitConfirmation(out io.Writer, target sitTarget, head sitHead, action string, wire []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(wire, &fields); err != nil {
		return err
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var text strings.Builder
	fmt.Fprintf(&text, "Host review · Pending submission (not recorded)\n  History: %q · Step %d → step %d\n  Action: %q\n",
		target.history, head.step, head.step+1, action)
	for _, key := range keys {
		fmt.Fprintf(&text, "  Data %q = %s\n", key, escapeTaskTerminal(string(fields[key])))
	}
	fmt.Fprintf(&text, "Verification details\n  World: %q\n  Current rule: %q\n  Head fingerprint: %q\n", target.world, head.law, head.digest)
	_, err := io.WriteString(out, text.String())
	return err
}

func reportSitUnconfirmed(ctx context.Context, e entry.Engine, host taskHost, target sitTarget, seen int, out io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := readSitHead(ctx, e, target)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Host read-only check (not a receipt): you saw step %d; the verified step now is %d. Any change may be unrelated to this submission. Do not resubmit.\n",
		seen, current.step)
	if err != nil {
		return err
	}
	menu, err := current.menu(host)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Author's current scene: %s\n", strconv.Quote(menu.scene))
	return err
}

func (h sitHead) matchesReceipt(target sitTarget, receipt entry.LocalActionReceipt) bool {
	return receipt.World == target.world && receipt.History == target.history &&
		receipt.Step == h.step && receipt.Digest == h.digest && receipt.Law == h.law
}

func writeSitCurrentHead(out io.Writer, head sitHead) error {
	_, err := fmt.Fprintf(out, "Host read-back: current head %d, fingerprint %q (later actions may exist).\n", head.step, head.digest)
	return err
}

func rereadSit(ctx context.Context, e entry.Engine, host taskHost, target sitTarget, receipt entry.LocalActionReceipt, out io.Writer, mainCarry bool) (sitHead, bool, error) {
	_, err := fmt.Fprintf(out, "Host receipt: world %q, history %q, step %d, entry %d, fingerprint %q, rule %q, action %q.\n",
		receipt.World, receipt.History, receipt.Step, receipt.Position, receipt.Digest, receipt.Law, receipt.Action)
	if err != nil {
		return sitHead{}, false, err
	}
	current, err := readSitHead(ctx, e, target)
	if err != nil {
		return sitHead{}, false, err
	}
	if err := writeSitCurrentHead(out, current); err != nil {
		return sitHead{}, false, err
	}
	menu, err := current.menu(host)
	if err != nil {
		if mainCarry && current.done && errors.Is(err, errSitNoScene) {
			_, err = fmt.Fprintln(out, "No resident scene is available at this step.")
			return current, false, err
		}
		return current, false, err
	}
	_, err = fmt.Fprintf(out, "Author's current scene: %s\n", strconv.Quote(menu.scene))
	return current, len(menu.choices) > 0, err
}

func sitAnswer(ctx context.Context, reader *bufio.Reader, out io.Writer, prompt string) (string, error) {
	line, err := sitPrompt(ctx, reader, out, prompt)
	if errors.Is(err, io.EOF) || err == nil && strings.TrimSpace(line) == "" {
		return "", errSitLeave
	}
	return line, err
}

type sitLineFormatError struct {
	unfinished bool // ReadSlice rejected a full buffer before finding the line ending.
}

func (sitLineFormatError) Error() string {
	return "Enter one line at a time, within the length limit. Multiline paste is not accepted"
}

func sitPrompt(ctx context.Context, reader *bufio.Reader, out io.Writer, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintln(out, prompt); err != nil {
		return "", err
	}
	type result struct {
		line string
		err  error
	}
	ready := make(chan result, 1)
	go func() {
		raw, err := reader.ReadSlice('\n')
		line := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		if errors.Is(err, bufio.ErrBufferFull) {
			err = sitLineFormatError{unfinished: true}
		} else if err == nil && (reader.Buffered() != 0 || len(line) > entry.LocalReplyLimit || !sitOneLine(line)) {
			err = sitLineFormatError{}
		}
		ready <- result{line, err}
	}()
	select {
	case r := <-ready:
		return r.line, r.err
	case <-ctx.Done():
		// No further prompt will use this reader; the CLI exits even if its
		// terminal was still blocked waiting for a line.
		return "", ctx.Err()
	}
}
