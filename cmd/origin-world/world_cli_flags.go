package main

import (
	"context"
	"encoding/json"
	"flag"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

type selectedFlags map[string]bool

func (s selectedFlags) only(allowed ...string) bool {
	for name := range s {
		if !slices.Contains(allowed, name) {
			return false
		}
	}
	return true
}

func selectedFlagSet(flags *flag.FlagSet) selectedFlags {
	selected := selectedFlags{}
	flags.Visit(func(f *flag.Flag) { selected[f.Name] = true })
	return selected
}

func isBoolFlag(f *flag.Flag) bool {
	if f == nil {
		return false
	}
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

func parseWorldCLIFlags(opts *flag.FlagSet, args []string, serve bool) (selectedFlags, error) {
	seen := selectedFlags{}
	for i := 0; i < len(args); i++ {
		key, _, paired := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		bound := opts.Lookup(key)
		repeatable := (key == "trusted-next" || key == "allow-parent") && bound != nil || serve && key == "residence"
		if seen[key] && !repeatable {
			return nil, entry.Invalid("A parameter can be provided only once.")
		}
		seen[key] = true
		// These bare spellings used to pass the pre-scan even for commands
		// that do not bind them; let Parse keep reporting them as unknown.
		legacyBare := bound == nil && (key == "preview" || key == "compare-proposals")
		if !paired && !isBoolFlag(bound) && !legacyBare {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") || args[i] == "" {
				return nil, entry.Invalid("Missing parameter value; check the command and JSON quoting.")
			}
		}
	}
	if err := opts.Parse(args); err != nil || opts.NArg() != 0 {
		return nil, entry.Invalid("Invalid command arguments; check spelling, step numbers, and JSON quoting." + usage)
	}
	return seen, nil
}

func worldCLIFlagName(field string) string {
	switch field {
	case "replace_input", "source_digest", "borrow_actions", "seen_parent":
		return strings.ReplaceAll(field, "_", "-")
	default:
		return field
	}
}

// fields contains the explicitly parsed cmd.Args bindings. The selections
// left after those bindings and the common CLI options are local-only.
func worldLocalSelections(seen selectedFlags, fields map[string]json.RawMessage) selectedFlags {
	local := maps.Clone(seen)
	delete(local, "root")
	delete(local, "json")
	for name := range fields {
		delete(local, worldCLIFlagName(name))
	}
	return local
}

func checkWorldForkMode(seen selectedFlags, fields map[string]json.RawMessage) (bool, error) {
	usingLesson := seen["lesson-from"] || seen["lesson-digest"]
	replace := seen["replace-input"]
	digest := seen["source-digest"]
	borrow := seen["borrow-actions"]
	if seen["seen-parent"] && (replace || digest || borrow || !worldLocalSelections(seen, fields).only("trusted-rule")) {
		return false, entry.Invalid("--seen-parent is only for ordinary native branching; it cannot be used with step replacement, borrowed actions, or local branch options")
	}
	if usingLesson {
		if !seen["lesson-from"] || !seen["lesson-digest"] {
			return false, entry.Invalid(catchmentLessonUsage)
		}
		if seen["change"] || seen["input"] || replace || digest || borrow ||
			!worldLocalSelections(seen, fields).only("lesson-from", "lesson-digest") {
			return false, entry.Invalid("Catchment lessons cannot be combined with ordinary changes, research actions, forecasts, or local task and rule options")
		}
	}
	if digest && !replace {
		return false, entry.Invalid("--source-digest can only be used with --replace-input")
	}
	if (replace || borrow) && len(worldLocalSelections(seen, fields)) != 0 {
		return false, entry.Invalid("--replace-input and --borrow-actions cannot be combined with previews, forecasts, or local task and rule options")
	}
	return usingLesson, nil
}

// Output mode belongs to a single command execution. Select it from the real
// parser, not from tokens that might be values for an unrelated option.
type cliJSONModeKey struct{}
type cliJSONMode struct{ enabled bool }

func enableWorldCLIJSON(ctx context.Context, enabled bool) {
	if mode, ok := ctx.Value(cliJSONModeKey{}).(*cliJSONMode); ok && enabled {
		mode.enabled = true
	}
}

func worldCLIJSONEnabled(ctx context.Context) bool {
	mode, _ := ctx.Value(cliJSONModeKey{}).(*cliJSONMode)
	return mode != nil && mode.enabled
}

func bindWorldCLIJSON(ctx context.Context, flags *flag.FlagSet, usage string) {
	flags.BoolFunc("json", usage, func(value string) error {
		enabled, err := strconv.ParseBool(value)
		if err == nil {
			enableWorldCLIJSON(ctx, enabled)
		}
		return err
	})
}
