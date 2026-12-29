package main

import (
	"fmt"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/pack"
)

const replacementOptionsUsage = "Research replacement: available-actions --world <world> --history <parent-ledger> --at <completed-steps> [--to <parent-ledger-endpoint>]. To replace step 10, use --at 9; by default, the lookup ends at step 10. Reads only an already-recorded parent ledger; not for blind answers or direct resident responses. Replay after replacement reuses only parent-ledger inputs; the child ledger may take different actions, so use inspect on the child ledger to see them."

var replacementOptionsCommand = entry.Command{
	Name: "actions", Alias: "available-actions", Kind: "read", Output: "replacement_options", Gate: replacementOptionsUsage,
	Args: []entry.Arg{
		{Name: "world", Kind: "string", Required: true},
		{Name: "history", Kind: "string", Required: true},
		{Name: "at", Kind: "integer", Required: true},
		{Name: "to", Kind: "integer"},
	},
}

// These describe local CLI entry points only. The HTTP command table stays
// in entry.Commands and must not advertise local Go source selection.
const trustedAuthorCLIFlag = "trusted-author"

const trustedAuthorCLIGate = "Local CLI only: --" + trustedAuthorCLIFlag + " explicitly selects a local Go world directory and executes Go source without a sandbox. " +
	"It uses the directory's own histories; do not combine it with --root or other local modes. With this option, --world is optional and must match the declaration if supplied."

const trustedAuthorCLIForkGate = "Trusted-author fork and branch support ordinary branching only, not --replace-input, --borrow-actions or --source-digest."

var compareAuthorsCommand = entry.Command{
	Name: "compare-authors", Kind: "read", Output: "author-comparison", Gate: "Local CLI only. " + compareAuthorsUsage,
	Args: []entry.Arg{
		{Name: "left-trusted-author", Kind: "string", Required: true},
		{Name: "left-history", Kind: "string", Required: true},
		{Name: "right-trusted-author", Kind: "string", Required: true},
		{Name: "right-history", Kind: "string", Required: true},
	},
}

func acceptsTrustedAuthor(command string) bool {
	switch command {
	case "run", "show", "fork":
		return true
	default:
		return false
	}
}

func cliCommands() []entry.Command {
	commands := entry.Commands()
	for i := range commands {
		switch commands[i].Name {
		case "list":
			commands[i].Gate += " " + forecastOriginalListUsage
		case "show":
			commands[i].Gate += " " + forecastOriginalShowUsage
		case "compare":
			commands[i].Gate += " " + comparisonOriginalUsage
		}
		if acceptsTrustedAuthor(commands[i].Name) {
			commands[i].Args = append(commands[i].Args, entry.Arg{Name: trustedAuthorCLIFlag, Kind: "string"})
			commands[i].Gate += " " + trustedAuthorCLIGate
		}
		if commands[i].Name == "fork" {
			commands[i].Gate += " " + trustedAuthorCLIForkGate
		}
	}
	return append(commands, replacementOptionsCommand, compareAuthorsCommand)
}

func plainReplacementOptions(r entry.Row) string {
	lines := []string{fmt.Sprintf("%s/%s step %d research replacement: the original parent-ledger action is excluded; no action was executed and no result was predicted.",
		r["world"], r["history"], r["step"])}
	options := r["options"].([]pack.ReplacementOption)
	if len(options) == 0 {
		return lines[0] + "\nNo different actions are available here."
	}
	for _, option := range options {
		label := option.ID
		if option.Description != "" {
			label += " · " + option.Description
		}
		lines = append(lines, fmt.Sprintf("%s: %s", label, compact(option.Input)))
	}
	lines = append(lines, fmt.Sprintf("Using the same --root, choose one option and a new history name:\n  branch --world %s --history %s --at %d --to %d --source-digest %s --name <new-history-name> --replace-input '<selected JSON>'",
		r["world"], r["history"], r["at"], r["to"], r["source_digest"]))
	return strings.Join(lines, "\n")
}
