package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const ruleFuturesForkUsage = "Usage: origin-world fork-rules --trusted-original <original.star> --trusted-revision <revision.star> --at <cut-step> --steps <steps-per-future> --out <new-local-directory> [--json]."
const ruleFuturesVerifyUsage = "Usage: origin-world verify-rules --trust-local-rules [--at <expected-cut-step>] [--json] <local-pair-directory>."
const ruleFuturesTrust = "Local CLI only. Review both task-v1 rule sources before explicitly trusting them. Replay checks the supplied rules and histories, not their authorship or origin."
const ruleFuturesUsage = ruleFuturesForkUsage + "\n" + ruleFuturesVerifyUsage + "\n" + ruleFuturesTrust

var ruleFuturesCommands = []entry.Command{
	{
		Name: "fork-rules", Kind: "mutate", Output: "rule-futures", Gate: ruleFuturesForkUsage + " " + ruleFuturesTrust,
		Args: []entry.Arg{
			{Name: "trusted-original", Kind: "string", Required: true},
			{Name: "trusted-revision", Kind: "string", Required: true},
			{Name: "at", Kind: "integer", Required: true},
			{Name: "steps", Kind: "integer", Required: true},
			{Name: "out", Kind: "string", Required: true},
		},
	},
	{
		Name: "verify-rules", Kind: "read", Output: "rule-futures", Gate: ruleFuturesVerifyUsage + " " + ruleFuturesTrust,
		Args: []entry.Arg{
			{Name: "trust-local-rules", Kind: "boolean", Required: true},
			{Name: "at", Kind: "integer"},
		},
	},
}

func runRuleFuturesCLI(ctx context.Context, command string, args []string, emit entry.Emit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	fork := command == "fork-rules"
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bindWorldCLIJSON(ctx, flags, "One JSON object")

	var original, revision, output, cut, span string
	bind := func(name string, destination *string) {
		flags.Func(name, "", func(value string) error {
			if *destination != "" || strings.TrimSpace(value) == "" {
				return entry.Invalid("Select each rule-futures option at most once with a nonempty value.")
			}
			*destination = value
			return nil
		})
	}
	bind("at", &cut)
	trust := false
	usage := ruleFuturesVerifyUsage
	if fork {
		usage = ruleFuturesForkUsage
		bind("trusted-original", &original)
		bind("trusted-revision", &revision)
		bind("steps", &span)
		bind("out", &output)
	} else {
		flags.BoolFunc("trust-local-rules", "", func(value string) error {
			if trust || value != "true" {
				return entry.Invalid("Use --trust-local-rules exactly once to approve both local rule sources.")
			}
			trust = true
			return nil
		})
	}
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return emit(entry.Row{"v": 1, "ok": true, "type": "help", "message": usage + "\n" + ruleFuturesTrust})
	} else if err != nil {
		return entry.Invalid(err.Error() + "\n" + usage)
	}
	at := -1
	if cut != "" {
		var err error
		at, err = parseRuleFuturesStep(cut)
		if err != nil {
			return entry.Invalid("--at must be a nonnegative task-v1 step number.")
		}
	}
	if fork {
		if flags.NArg() != 0 || original == "" || revision == "" || output == "" || at < 0 || span == "" {
			return entry.Invalid(usage)
		}
		steps, err := parseRuleFuturesStep(span)
		if err != nil || steps == 0 || steps > taskMaxSteps-at {
			return entry.Invalid("--steps must be positive and --at plus --steps must not exceed the task-v1 step limit.")
		}
		return createRuleFutures(ctx, original, revision, output, at, at+steps, emit)
	}
	if !trust || flags.NArg() != 1 {
		return entry.Invalid(usage)
	}
	return readRuleFutures(ctx, flags.Arg(0), at, emit)
}

func parseRuleFuturesStep(value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n > taskMaxSteps || strconv.Itoa(n) != value {
		return 0, entry.Invalid("Not a task-v1 step number.")
	}
	return n, nil
}

func createRuleFutures(ctx context.Context, original, revision, output string, at, until int, emit entry.Emit) error {
	names := [2]string{original, revision}
	var sources [2]ruleFuturesFile
	for i, name := range names {
		path, err := ruleFuturesAbsolutePath(name)
		if err != nil {
			return err
		}
		sources[i], err = readRuleFuturesSource(path)
		if err != nil {
			return err
		}
	}
	host, err := ruleFuturesHost(sources)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := newRuleFuturesDirectory(output)
	if err != nil {
		return err
	}
	for i, name := range ruleFuturesRuleNames {
		if err := dir.write(name, sources[i].data); err != nil {
			return err
		}
	}
	evidence, err := runRuleFutures(ctx, dir.path, host, at, until)
	if err != nil {
		return err
	}
	report, err := compareRuleFutures(evidence)
	if err != nil {
		return err
	}
	copied, err := readRuleFuturesSources(dir)
	if err != nil {
		return err
	}
	for i := range sources {
		if !bytes.Equal(copied[i].data, sources[i].data) {
			return entry.Invalid("The saved rule source changed; the pair is incomplete.")
		}
	}
	if err := dir.write(ruleFuturesReadMeName, ruleFuturesReadMe(evidence)); err != nil {
		return err
	}
	marker, err := encodeRuleFuturesMarker(evidence)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := dir.write(ruleFuturesMarkerName, marker); err != nil {
		return err
	}
	return emitRuleFutures(dir.path, evidence, report, "created", emit)
}

func readRuleFutures(ctx context.Context, path string, at int, emit entry.Emit) error {
	absolute, err := ruleFuturesAbsolutePath(path)
	if err != nil {
		return err
	}
	dir, err := inspectRuleFuturesDirectory(absolute)
	if err != nil {
		return err
	}
	markerPath := filepath.Join(dir.path, ruleFuturesMarkerName)
	marker, err := readRuleFuturesFile(markerPath, ruleFuturesMarkerLimit)
	if err != nil {
		return fmt.Errorf("Missing or unreadable rule-futures completion record: %w", err)
	}
	sources, err := readRuleFuturesSources(dir)
	if err != nil {
		return err
	}
	host, err := ruleFuturesHost(sources)
	if err != nil {
		return err
	}
	evidence, err := verifyRuleFutures(ctx, dir.path, host, at)
	if err != nil {
		return err
	}
	expected, err := encodeRuleFuturesMarker(evidence)
	if err != nil {
		return err
	}
	if !bytes.Equal(marker.data, expected) {
		return entry.Invalid("The independently replayed histories do not match the saved completion record. The pair may be incomplete or changed.")
	}
	report, err := compareRuleFutures(evidence)
	if err != nil {
		return err
	}

	// Recheck what was explicitly selected after the independent native replay.
	current, err := readRuleFuturesFile(markerPath, ruleFuturesMarkerLimit)
	if err != nil {
		return err
	}
	if !marker.same(current) {
		return entry.Invalid("The completion record changed during verification.")
	}
	after, err := readRuleFuturesSources(dir)
	if err != nil {
		return err
	}
	for i, source := range sources {
		if !source.same(after[i]) {
			return entry.Invalid("A rule source changed during verification.")
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return emitRuleFutures(dir.path, evidence, report, "verified", emit)
}

func ruleFuturesHost(sources [2]ruleFuturesFile) (taskHost, error) {
	original, err := compileTask(sources[0].data)
	if err != nil {
		return taskHost{}, fmt.Errorf("Load original task-v1 rule: %w", err)
	}
	revision, err := compileTask(sources[1].data)
	if err != nil {
		return taskHost{}, fmt.Errorf("Load revision task-v1 rule: %w", err)
	}
	host := newTaskHost(original)
	if !host.appendLaw(revision) {
		return taskHost{}, entry.Invalid("Select two distinct task-v1 rules.")
	}
	return host, nil
}

func encodeRuleFuturesMarker(evidence ruleFuturesEvidence) ([]byte, error) {
	// This is a local completion record, not independent evidence or a
	// signature. Verification derives all of these fields from the replay.
	marker := struct {
		Version        int    `json:"v"`
		OriginalLaw    string `json:"original_law"`
		RevisionLaw    string `json:"revision_law"`
		At             int    `json:"at"`
		Prefix         string `json:"prefix"`
		OriginalHead   int    `json:"original_head"`
		OriginalDigest string `json:"original_digest"`
		ChangedHead    int    `json:"changed_head"`
		ChangedDigest  string `json:"changed_digest"`
	}{
		Version: 1, OriginalLaw: evidence.OriginalLaw, RevisionLaw: evidence.ChangedLaw,
		At: evidence.At, Prefix: evidence.Prefix,
		OriginalHead: evidence.OriginalHead, OriginalDigest: evidence.OriginalDigest,
		ChangedHead: evidence.ChangedHead, ChangedDigest: evidence.ChangedDigest,
	}
	data, err := json.Marshal(marker)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func emitRuleFutures(path string, evidence ruleFuturesEvidence, report ruleFuturesReport, status string, emit entry.Emit) error {
	return emit(entry.Row{
		"v": 1, "ok": true, "type": "rule-futures", "status": status, "path": path, "world": evidence.OriginalLaw,
		"original_history": ruleFuturesOriginal, "changed_history": ruleFuturesChanged, "report": report,
	})
}

func plainRuleFutures(row entry.Row) string {
	report := row["report"].(ruleFuturesReport)
	lines := []string{
		fmt.Sprintf("Rule futures %s: %s", row["status"], row["path"]),
		fmt.Sprintf("World %s. Common cut: step %d, record %d, prefix %s.", row["world"], report.Cut.Step, report.Cut.Position, report.Cut.Prefix),
		fmt.Sprintf("Rule revision takes effect after the cut: %s (change record %d).", report.RuleChange.ChangedLaw, report.RuleChange.Position),
		fmt.Sprintf("Original (main): step %d, digest %s.", report.Original.Head, report.Original.HistoryDigest),
		fmt.Sprintf("Revision (changed): step %d, digest %s.", report.Changed.Head, report.Changed.HistoryDigest),
		fmt.Sprintf("Shared steps compared: %d through %d, inclusive.", report.Overlap.From, report.Overlap.To),
	}
	view := report.PublicView
	switch {
	case view.FirstObservedDifference != nil:
		lines = append(lines, fmt.Sprintf("First observed difference in the public rule view: step %d.", *view.FirstObservedDifference))
	case view.FirstGap != nil:
		lines = append(lines, "No observed public view difference; coverage is incomplete.")
	default:
		lines = append(lines, "No observed public view difference in the overlap.")
	}
	if view.FirstGap != nil {
		lines = append(lines, plainAuthorGap("Authored public view", view.FirstGap, view.FirstObservedDifference))
	}
	if report.Tail != nil {
		side := "original"
		if report.Tail.Side == "right" {
			side = "revision"
		}
		lines = append(lines, fmt.Sprintf("Unpaired %s tail: steps %d through %d; no comparison.", side, report.Tail.From, report.Tail.To))
	}
	return strings.Join(append(lines, report.Limits, ruleFuturesTrust), "\n")
}
