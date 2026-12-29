package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
)

const compareAuthorsUsage = "Compare independent Go histories: origin-world compare-authors --left-trusted-author <absolute-directory> --left-history <name> --right-trusted-author <absolute-directory> --right-history <name> [--json].\n" +
	"Each directory supplies its own rule and histories. Select only local Go source you trust; it is not sandboxed. The host does not write the histories.\n" +
	"Compare the public state from show by shared step number and report matching declared numeric quantities separately. For each quantity with an observed difference, see whether the two readings agree, differ, or cannot be compared at the last shared step. This does not compare raw journal events, prove a shared clock, or test causation."

type authorComparisonSelection struct {
	directory, history string
}

type authorComparisonSide struct {
	Role          string `json:"role"`
	World         string `json:"world"`
	History       string `json:"history"`
	SourceDigest  string `json:"source_digest"`
	HistoryDigest string `json:"history_digest"`
	Head          int    `json:"head"`
	Position      int    `json:"position"`
}

type authorComparisonReport struct {
	Left  authorComparisonSide `json:"left"`
	Right authorComparisonSide `json:"right"`
	entry.AuthorComparison
	Alignment string `json:"alignment"`
	Limits    string `json:"limits"`
}

func runCompareAuthors(ctx context.Context, args []string, emit entry.Emit) error {
	var left, right authorComparisonSelection
	flags := flag.NewFlagSet("compare-authors", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bind := func(name string, target *string) {
		flags.Func(name, "", func(value string) error {
			if *target != "" || strings.TrimSpace(value) == "" {
				return entry.Invalid("Select each author directory and history exactly once.")
			}
			*target = value
			return nil
		})
	}
	bind("left-trusted-author", &left.directory)
	bind("left-history", &left.history)
	bind("right-trusted-author", &right.directory)
	bind("right-history", &right.history)
	bindWorldCLIJSON(ctx, flags, "One JSON object")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return emit(entry.Row{"v": 1, "ok": true, "type": "help", "message": compareAuthorsUsage})
	} else if err != nil || flags.NArg() != 0 {
		return entry.Invalid(compareAuthorsUsage)
	}
	for _, side := range []authorComparisonSelection{left, right} {
		if !filepath.IsAbs(side.directory) || strings.HasPrefix(filepath.VolumeName(side.directory), "\\\\") || !nativeio.ValidName(side.history) {
			return entry.Invalid(compareAuthorsUsage)
		}
	}

	leftPin, leftView, err := readAuthorComparisonSide(ctx, "left", left)
	if err != nil {
		return err
	}
	rightPin, rightView, err := readAuthorComparisonSide(ctx, "right", right)
	if err != nil {
		return err
	}
	report := authorComparisonReport{
		Left: leftPin, Right: rightPin,
		AuthorComparison: entry.CompareAuthorHistoryViews(leftView, rightView),
		Alignment:        "Steps are aligned by number, not by synchronized time.",
		Limits: "Source digests pin the rules selected for this read. History digests pin the verified native heads. " +
			"The reads are separate snapshots. No common ancestry, action correspondence or causal effect is inferred.",
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return emit(entry.Row{"v": 1, "ok": true, "type": "author-comparison", "report": report})
}

func readAuthorComparisonSide(ctx context.Context, role string, selection authorComparisonSelection) (authorComparisonSide, entry.AuthorHistoryView, error) {
	var view entry.AuthorHistoryView
	var sourceDigest string
	err := withTrustedAuthor(ctx, selection.directory, "show", entry.Request{History: selection.history}, func(version *authorVersion, snapshot authorSnapshot, request entry.Request, _ string) error {
		var err error
		view, err = version.engine.ReadAuthorHistory(request.World, request.History)
		sourceDigest = fmt.Sprintf("sha256:%x", snapshot.sum)
		return err
	})
	if err != nil {
		if ctx.Err() != nil {
			return authorComparisonSide{}, entry.AuthorHistoryView{}, ctx.Err()
		}
		// Errors from Go source, the application and the journal may contain
		// private paths, diagnostics, or payloads. Only the chosen role is
		// public here; use the ordinary local show to diagnose that one side.
		code, reason := "history", "could not be verified and read"
		switch {
		case errors.Is(err, chronos.ErrJournalOwned), errors.Is(err, chronos.ErrJournalLockTimeout):
			code, reason = "busy", "could not be read because it is locked"
		case errors.Is(err, os.ErrNotExist):
			reason = "could not be read because the source, history or required data is missing"
		}
		return authorComparisonSide{}, entry.AuthorHistoryView{}, nativeio.Problem{
			Code: code, Message: fmt.Sprintf("The %s author/history %s. No comparison was produced.", role, reason),
			Next: "For local diagnostics, use show with that directory's --trusted-author and --history arguments.",
		}
	}
	return authorComparisonSide{
		Role: role, World: view.World, History: view.History, SourceDigest: sourceDigest,
		HistoryDigest: view.HistoryDigest, Head: view.Head, Position: view.Position,
	}, view, nil
}

func plainAuthorComparison(report authorComparisonReport) string {
	lines := make([]string, 0, 10)
	for _, side := range []authorComparisonSide{report.Left, report.Right} {
		lines = append(lines, fmt.Sprintf("%s: %s/%s, head step %d (record %d)\n  Rule source: %s\n  Verified history: %s",
			side.Role, side.World, side.History, side.Head, side.Position, side.SourceDigest, side.HistoryDigest))
	}
	lines = append(lines, fmt.Sprintf("Shared step numbers: %d through %d, inclusive.", report.Overlap.From, report.Overlap.To))
	if report.Tail != nil {
		lines = append(lines, fmt.Sprintf("Unpaired %s tail: steps %d through %d; no comparison.", report.Tail.Side, report.Tail.From, report.Tail.To))
	}
	public := report.PublicView
	switch {
	case public.FirstObservedDifference != nil:
		lines = append(lines, fmt.Sprintf("First observed difference in the public show state: step %d.", *public.FirstObservedDifference))
	case public.FirstGap == nil:
		lines = append(lines, "No public show state difference in the overlap.")
	default:
		lines = append(lines, "No observed public show state difference; coverage is incomplete.")
	}
	if public.FirstGap != nil {
		lines = append(lines, plainAuthorGap("Public show state", public.FirstGap, public.FirstObservedDifference))
	}
	quantities := report.Quantities
	switch {
	case quantities.Unavailable != "":
		lines = append(lines, quantities.Unavailable)
	case quantities.FirstObservedDifference != nil:
		difference := quantities.FirstObservedDifference
		lines = append(lines, fmt.Sprintf("First observed shared quantity difference: step %d, %q (left %g; right %g).",
			difference.Step, difference.Quantity, difference.Left, difference.Right))
		if quantities.FirstGap != nil {
			lines = append(lines, plainAuthorGap("Shared quantities", quantities.FirstGap, &difference.Step))
		}
	case quantities.FirstGap != nil:
		lines = append(lines, "No observed shared quantity difference; coverage is incomplete.", plainAuthorGap("Shared quantities", quantities.FirstGap, nil))
	default:
		lines = append(lines, "No difference among matching declared numeric quantities in the overlap.")
	}
	for _, observation := range quantities.ObservedDifferences {
		lines = append(lines, plainAuthorQuantityObservation(observation))
	}
	return strings.Join(append(lines, report.Alignment, report.Limits, "To inspect a step, add --at N --json to each side's ordinary show command."), "\n")
}

func plainAuthorQuantityObservation(observation entry.AuthorQuantityObservation) string {
	first, end := observation.FirstObservedDifference, observation.AtOverlapEnd
	result := "differ"
	switch end.Comparison {
	case "equal":
		result = "agree"
	case "missing":
		result = "cannot be compared because a reading is unavailable"
	case "incompatible_space":
		result = "cannot be compared because the observation spaces differ"
	}
	line := fmt.Sprintf("Quantity %q: first observed difference at step %d; last observed difference at step %d. Readings %s at the last shared step %d (left %s; right %s).",
		first.Quantity, first.Step, observation.LastObservedDifference, result, end.Step, plainAuthorQuantityValue(end.Left), plainAuthorQuantityValue(end.Right))
	if equal := observation.FirstObservedEqualAfterDifference; equal != nil {
		line += fmt.Sprintf(" First later observed equality: step %d.", *equal)
	}
	if gap := observation.FirstGap; gap != nil && gap.Step < first.Step {
		line += fmt.Sprintf(" An earlier gap at step %d means an earlier difference cannot be ruled out.", gap.Step)
	}
	if gap := observation.FirstGapAfterDifference; gap != nil {
		line += fmt.Sprintf(" A gap after the first difference (step %d) leaves the intervening course unknown.", gap.Step)
	} else if end.Comparison == "different" && first.Step < end.Step && observation.FirstObservedEqualAfterDifference == nil {
		line += " The readings differed at every shared step from the first observed difference through the end."
	}
	return line
}

func plainAuthorQuantityValue(value *float64) string {
	if value == nil {
		return "unavailable"
	}
	return fmt.Sprint(*value)
}

func plainAuthorGap(layer string, gap *entry.AuthorComparisonGap, difference *int) string {
	detail := "both sides unavailable"
	switch {
	case gap.SpaceMismatch:
		detail = "the public observation spaces differ"
	case !gap.RightUnavailable:
		detail = "left unavailable"
	case !gap.LeftUnavailable:
		detail = "right unavailable"
	}
	if gap.Quantity != "" {
		detail += " for " + fmt.Sprintf("%q", gap.Quantity)
	}
	line := fmt.Sprintf("%s: coverage gap at step %d (%s).", layer, gap.Step, detail)
	if difference != nil && gap.Step < *difference {
		line += " An earlier difference cannot be ruled out."
	}
	return line
}
