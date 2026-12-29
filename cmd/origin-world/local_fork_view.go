package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/catchment"
)

// This is CLI guidance from a verified, native read. It is not world state
// or an admission check: the fork still verifies the actual cut.
func catchmentLessonOmissionHint(row entry.Row) string {
	if row["type"] != "view" || row["verified"] != true {
		return ""
	}
	state, _ := row["state"].(map[string]any)
	collects, _ := state["lesson_collects"].([]catchment.LessonCollect)
	for _, collect := range collects {
		if !collect.Omitted {
			return fmt.Sprintf(`Use one fewer water-collection event (keep --root, choose an unused child-history name): origin-world branch --world catchment --history %s --at 0 --name omit-collect-%d --change '{"omit_collect":%d}'`,
				row["history"], collect.Step, collect.Step)
		}
	}
	return ""
}

func plainHistoryView(r entry.Row) string {
	correspondence, _ := r["correspondence"].(*entry.LocalTaskCorrespondence)
	inspection, _ := r["fork_inspection"].(*entry.LocalTaskForkInspection)
	if inspection != nil && (!inspection.Matched || !inspection.Recorded || inspection.Source == nil ||
		inspection.Summary == nil || inspection.World != r["world"] || inspection.History != r["history"]) {
		inspection = nil
	}
	events, attached, cutVisible := historyViewEventSummaries(r, inspection, true)
	description := describe(r["world"], r["state"].(map[string]any))
	if inspection == nil && correspondence == nil {
		return fmt.Sprintf("Replay verified through step %d; step %d: %s; %s.", r["head"], r["step"], description, strings.Join(events, "; "))
	}
	parts := []string{fmt.Sprintf("Replay verified through step %d", r["head"])}
	if description != "" {
		parts = append(parts, fmt.Sprintf("Step %d: %s", r["step"], description))
	}
	parts = append(parts, events...)
	line := strings.Join(parts, "; ") + "."
	if inspection != nil {
		at, _ := r["step"].(int)
		if !attached && !cutVisible && inspection.At < at {
			line += fmt.Sprintf("\nThis branch starts from %s at step %d (fork record %d in the ledger); this fork source is verified.",
				inspection.Parent, inspection.At, inspection.Position)
			attached = true
		}
		if attached {
			line += "\n" + strings.Join(inspection.Summary.Lines, "\n")
			if witness, ok := r["fork_witness"].(*entry.LocalTaskForkWitness); ok && witness != nil &&
				witness.Parent == inspection.Parent && witness.At == inspection.At && witness.ForkPosition == inspection.Position &&
				witness.RecordedQuestion == inspection.Source.QuestionRef && witness.RecordedWorkDigest == inspection.Source.WorkDigest &&
				witness.RecordedSubmission == inspection.Source.Submission && witness.RecordedReview == inspection.Source.ReviewRef {
				line += "\n" + strings.Join(witness.Lines, "\n")
			}
		}
	}
	if correspondence != nil {
		line += "\n" + strings.Join(correspondence.Lines, "\n")
	}
	return line
}

func historyViewEventSummaries(r entry.Row, inspection *entry.LocalTaskForkInspection, includeControls bool) (events []string, attached, cutVisible bool) {
	for _, ev := range r["events"].([]entry.Row) {
		if inspection != nil && ev["step"] == inspection.At {
			cutVisible = true
		}
		kind := map[string]string{"genesis": " started", "step": " completed", "fork": " branched"}[ev["kind"].(string)]
		detail := ""
		if includeControls {
			if ev["kind"] == "fork" {
				if inspection == nil {
					detail = compact(ev["payload"])
				}
			} else if d, ok := ev["details"].(entry.Row); ok {
				detail = describe(r["world"], d)
			}
		}
		if source, ok := ev["source"].(*entry.RecordedResidentSource); ok && source != nil {
			if inspection == nil && includeControls {
				detail += fmt.Sprintf("; action %s", compact(ev["payload"]))
			}
			detail += fmt.Sprintf("; recorded review ticket %s (work ledger not verified; full fingerprint is in --json)", source.ReviewRef)
		}
		if source, ok := ev["source"].(*entry.RecordedResidentFork); ok && source != nil {
			if matchesViewFork(inspection, ev, source) {
				detail += "; this fork's source is verified"
				attached = true
			} else {
				detail += fmt.Sprintf("; recorded fork review ticket %s (work ledger not verified; verify it with decide --inspect-fork)", source.ReviewRef)
			}
		}
		events = append(events, fmt.Sprintf("Step %d%s (ledger entry %d)%s", ev["step"], kind, ev["position"], detail))
	}
	return events, attached, cutVisible
}

// The explicitly selected task host projects these fields from the verified
// snapshot. Do not print the enclosing state map or any journal payload.
func plainTaskHistoryView(row entry.Row) (string, error) {
	return plainTaskHistoryViewWithSit(row, "")
}

func plainTaskHistoryViewWithSit(row entry.Row, offer string) (string, error) {
	projected, _ := row["state"].(map[string]any)
	raw, viewOK := projected["view"].(json.RawMessage)
	actions, actionsOK := projected["actions"].([]string)
	done, doneOK := projected["done"].(bool)
	var view map[string]json.RawMessage
	if !viewOK || !actionsOK || !doneOK || json.Unmarshal(raw, &view) != nil || view == nil {
		return "", entry.Invalid("Cannot read the task-v1 public view")
	}

	var text strings.Builder
	fmt.Fprintf(&text, "World %s; history %s; ledger head at step %d (replay verified); viewing step %d (ledger entry %d)\nFull ledger-head fingerprint: %s\n",
		row["world"], row["history"], row["head"], row["step"], row["position"], row["digest"])
	events, _, _ := historyViewEventSummaries(row, nil, false)
	if len(events) != 0 {
		fmt.Fprintln(&text, strings.Join(events, "; ")+".")
	}
	if offer != "" {
		fmt.Fprintln(&text, offer)
	}
	for _, key := range slices.Sorted(maps.Keys(view)) {
		if offer != "" && key == "sit" {
			continue // The validated author's menu is already shown above.
		}
		value := escapeTaskTerminal(string(view[key]))
		var literal string
		if view[key][0] == '"' && json.Unmarshal(view[key], &literal) == nil {
			value = strconv.Quote(literal)
		}
		fmt.Fprintf(&text, "%s: %s\n", escapeTaskTerminal(key), value)
	}
	fmt.Fprintf(&text, "Terminal state: %t\nAvailable actions: %s", done, escapeTaskTerminal(compact(actions)))
	if row["step"] != row["head"] {
		text.WriteString("\nThis is a past step; to act, use inspect without --at to view the current ledger head.")
		text.WriteString("\nTo reconstruct the next question as it was at an earlier cut, try decide --past-offer --at N; explicitly select the original ledger, the history active then, and the original rule. See decide --help.")
	} else if !done && len(actions) != 0 && row["head"] != taskMaxSteps {
		fmt.Fprintf(&text, "\nNext: decide --world %s --history %s --at %d --digest %s",
			row["world"], row["history"], row["head"], row["digest"])
		text.WriteString("\nExplicitly provide --root (when inspect omits it, histories is used); reuse --trusted-rule and explicitly select successor rules in order, then provide --action <public action> --data '<JSON object>'. For field definitions, see the world documentation.")
	}
	return text.String(), nil
}

// Use only the head already verified by show and the host bound before that
// replay. An unavailable menu is not an error in show.
func plainTaskSitOffer(row entry.Row, host taskHost, r entry.Request, explicitRoot bool) string {
	if r.At != nil || len(host.laws) == 0 || host.laws[0].id != r.World {
		return ""
	}
	history := r.History
	if history == "" {
		history = "main" // The same default as entry.Engine.
	}
	head, err := sitHeadFromRow(row, r.World, history)
	if err != nil || head.done {
		return ""
	}
	menu, err := head.menu(host)
	if err != nil || len(menu.choices) == 0 {
		return ""
	}

	var text strings.Builder
	fmt.Fprintf(&text, "Author scene: %s\nAuthor preview (not a write result):\n", strconv.Quote(menu.scene))
	for _, choice := range menu.choices {
		data, err := json.Marshal(choice.data)
		if err != nil {
			return ""
		}
		fmt.Fprintf(&text, "  - %s; action %s; fixed data %s", strconv.Quote(choice.say),
			strconv.Quote(choice.action), escapeTaskTerminal(string(data)))
		if choice.write != "" {
			fmt.Fprintf(&text, "; text key to fill in: %s", strconv.Quote(choice.write))
		}
		fmt.Fprintln(&text)
	}

	fmt.Fprintln(&text, "Host entry point: only join from a local interactive terminal if you already have read/write access to the same history (not through a pipe or redirection).")
	fmt.Fprintf(&text, `  origin-world sit --world %s --history %s --root "<absolute path to the original ledger directory>" --trusted-rule "<absolute path to the original root rule>"`, r.World, history)
	if len(host.laws) > 1 {
		text.WriteString(` --trusted-fork "<absolute path to the original first successor rule>"`)
	}
	for i := 2; i < len(host.laws); i++ {
		fmt.Fprintf(&text, ` --trusted-next "<absolute path to original successor rule %d>"`, i)
	}
	fmt.Fprintln(&text)
	fmt.Fprintln(&text, "Replace each angle-bracket placeholder with the corresponding path from the same batch authorized for this run; keep successor rules in their original order.")
	if !explicitRoot {
		fmt.Fprintln(&text, "inspect omitted --root: the ledger directory is the absolute path to histories under this working directory.")
	}
	text.WriteString("Joining rechecks the current state; choose from the newly shown options, not the ones displayed here.")
	return text.String()
}

func escapeTaskTerminal(text string) string {
	var safe strings.Builder
	for _, r := range text {
		if strconv.IsPrint(r) {
			safe.WriteRune(r)
		} else {
			quoted := strconv.QuoteRune(r)
			safe.WriteString(quoted[1 : len(quoted)-1])
		}
	}
	return safe.String()
}

func matchesViewFork(check *entry.LocalTaskForkInspection, event entry.Row, source *entry.RecordedResidentFork) bool {
	return check != nil && event["kind"] == "fork" && event["step"] == check.At && event["position"] == check.Position &&
		event["parent"] == check.Parent && event["parent_digest"] == check.ParentDigest &&
		source != nil && *source == *check.Source
}
