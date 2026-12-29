package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/engine"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func carryTask(ctx context.Context, args []string, emit entry.Emit) error {
	var options entry.LocalTaskCarry
	var rule, fork, world, mapFile, at, parentHead, excerptSteps, excerptQuote string
	var next, excerptField []string
	flags := flag.NewFlagSet("carry", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	bind := func(name string, destination *string) {
		flags.Func(name, "", func(value string) error {
			if *destination != "" || value == "" {
				return entry.Invalid("carry parameter must not be empty or repeated")
			}
			*destination = value
			return nil
		})
	}
	bind("trusted-rule", &rule)
	bind("trusted-fork", &fork)
	bind("world", &world)
	bind("local-map", &mapFile)
	bind("at", &at)
	bind("parent-head", &parentHead)
	flags.Func("trusted-next", "", collectTrustedNext(&next))
	bind("root", &options.Root)
	bind("history", &options.History)
	bind("work-root", &options.WorkRoot)
	bind("out", &options.Output)
	bind("excerpt-steps", &excerptSteps)
	bind("excerpt-quote", &excerptQuote)
	flags.Func("excerpt-field", "", func(key string) error {
		if key == "" {
			return entry.Invalid("Every excerpt-field segment must be explicitly specified and nonempty.")
		}
		excerptField = append(excerptField, key)
		return nil
	})
	flags.BoolFunc("references-only", "", func(value string) error {
		if value != "true" || options.ReferencesOnly {
			return entry.Invalid("--references-only must be explicitly specified once")
		}
		options.ReferencesOnly = true
		return nil
	})
	flags.Func("allow-parent", "", func(name string) error {
		options.Parents = append(options.Parents, name)
		return nil
	})
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || options.History == "" ||
		options.Root == "" || options.Output == "" {
		return entry.Invalid(carryUsage)
	}
	if mapFile != "" {
		if !selectedFlagSet(flags).only("local-map", "root", "history", "out", "at") {
			return entry.Invalid("--local-map may be used only with --root, --history, --out, and --at 0;" + mapCarryUsage)
		}
		if at != "" && at != "0" {
			return entry.Invalid("Local-map carry accepts only explicitly selected --at 0;" + mapCarryUsage)
		}
		return carryLocalMap(ctx, entry.LocalMapCarry{
			Map: mapFile, Root: options.Root, History: options.History, Output: options.Output,
			AtGenesis: at == "0",
		}, emit)
	}
	if at != "" && world == "" {
		return entry.Invalid("carry --at is only for explicitly selected --local-map or built-in-world --references-only;" + mapCarryUsage + " " + installedCarryUsage)
	}
	if len(excerptField) != 0 || excerptSteps != "" || excerptQuote != "" {
		if rule == "" || world != "" || fork != "" || parentHead != "" || len(next) != 0 ||
			options.WorkRoot != "" || options.ReferencesOnly || len(options.Parents) != 0 {
			return entry.Invalid(excerptCarryUsage)
		}
		return carryExcerpt(ctx, options, rule, excerptField, excerptSteps, excerptQuote, emit)
	}
	if world != "" {
		if !options.ReferencesOnly || rule != "" || fork != "" || len(next) != 0 || options.WorkRoot != "" {
			return entry.Invalid("Built-in-world carry requires explicitly selecting --references-only and cannot be combined with --trusted-* or --work-root")
		}
		var cut *int
		if at != "" {
			step, err := strconv.Atoi(at)
			if err != nil || step < 0 || strconv.Itoa(step) != at || parentHead != "" {
				return entry.Invalid("--at must be a nonnegative integer step number and cannot be combined with --parent-head;" + installedCarryUsage)
			}
			cut = &step
		}
		return carryInstalled(ctx, options.Root, entry.LocalWorldCarry{
			World: world, History: options.History, Output: options.Output,
			Parents: options.Parents, ParentHead: parentHead, At: cut,
		}, emit)
	}
	if rule == "" || parentHead != "" || (fork == "" && len(next) != 0) {
		return entry.Invalid(carryUsage)
	}
	options.RulePaths = []string{rule}
	if fork != "" {
		options.RulePaths = append(append(options.RulePaths, fork), next...)
	}
	options.ABI = taskABI + " / " + engine.ABI
	options.OpenRule = openCarryRule
	options.CompileRule = compileCarryTask
	published, err := entry.CarryLocalTask(ctx, options)
	if err != nil {
		if options.ReferencesOnly {
			var pathError *os.PathError
			if errors.As(err, &pathError) {
				return entry.Invalid("Could not verify the local file or directory required for a references-only carry; nothing was published")
			}
			message := filepath.ToSlash(strings.ReplaceAll(err.Error(), "\\\\", "\\"))
			for _, path := range append([]string{options.Root}, options.RulePaths...) {
				if strings.Contains(message, filepath.ToSlash(path)) {
					return entry.Invalid("Could not verify the local file or directory required for a references-only carry; nothing was published")
				}
			}
		}
		return err
	}
	return emit(entry.Row{"v": 1, "ok": true, "type": "carried", "path": published})
}

func compileCarryTask(root string, sources [][]byte) (entry.Engine, string, error) {
	var host taskHost
	for i, source := range sources {
		law, err := compileTask(source)
		if err != nil {
			return entry.Engine{}, "", fmt.Errorf("The explicitly selected carry rule %d is not a usable task-v1 rule: %w", i+1, err)
		}
		if i == 0 {
			host = newTaskHost(law)
		} else if !host.appendLaw(law) {
			return entry.Engine{}, "", entry.Invalid("The explicitly selected carry rules contain a duplicate")
		}
	}
	return host.bind(entry.Engine{Root: root}), host.laws[len(host.laws)-1].id, nil
}

const installedCarryUsage = "Installed worlds: carry --world built-in-name --root absolute-library-directory --history history-name --references-only [--allow-parent parent-name ...] [--parent-head direct-parent | --at step-number] --out new-absolute-directory." +
	" --root is a library containing a subdirectory named for the world, not a history directory; repeat --allow-parent for each parent from the direct parent to the root; full-history read access is required. By default, only parent dependency prefixes are carried; --parent-head can explicitly select the full head of that same direct parent." +
	" --at, after verifying the selected full history, carries only the selected leaf's bundled cut and its parent dependencies. Selecting a step does not change arrangements already written earlier; check the destination yourself first. Do not give it to anyone who is not authorized to read the original text." +
	" Use histories_dir from the receipt, or use --root histories from the bundle directory. Machine receipts use origin-world --json carry."

const carryUsage = "Usage: origin-world carry --trusted-rule absolute-rule-path.star --root absolute-history-library-path --history history-name --out new-absolute-directory; usually main [--work-root work-root]; for a references-only carry, use --references-only and optionally specify --allow-parent history-name, --trusted-fork, and --trusted-next in order. " + installedCarryUsage + " " + mapCarryUsage + " " + excerptCarryUsage

const mapCarryUsage = "Local map: carry --local-map absolute-map-path.json --root absolute-history-library-path --history explicitly-selected-history-name --out new-absolute-directory [--at 0]. --at 0 carries only a committed native genesis ledger that is still at step 0; it does not initialize or excerpt a history. Give it only to someone already authorized to read the complete map and history. The recipient copies the entire bundle, including empty owner.lock, to a new directory, first verifies against the original head and digest, then resumes the copy with decide --at. This is not an open --bundle package."

func carryLocalMap(ctx context.Context, options entry.LocalMapCarry, emit entry.Emit) error {
	bundle, err := entry.CarryLocalMap(ctx, options)
	if err != nil {
		return err
	}
	return emit(entry.Row{
		"v": 1, "ok": true, "type": "carried", "kind": "local-map",
		"path": bundle.Path, "world": bundle.World, "history": options.History,
		"root": bundle.Root, "histories_dir": filepath.Join(bundle.Path, bundle.Root),
		"map": bundle.Map, "map_path": filepath.Join(bundle.Path, bundle.Map),
		"head": bundle.Head, "digest": bundle.Digest, "message": bundle.Guide,
	})
}

func carryInstalled(ctx context.Context, root string, options entry.LocalWorldCarry, emit entry.Emit) error {
	e := installedWorldEngine(root, entry.Residences{})
	bundle, err := entry.CarryInstalledWorld(ctx, e, options)
	if err != nil {
		return err
	}
	row := entry.Row{
		"v": 1, "ok": true, "type": "carried", "path": bundle.Path, "world": options.World,
		"root": bundle.Root, "histories_dir": filepath.Join(bundle.Path, bundle.Root),
		"histories": bundle.Histories, "omitted": bundle.Omitted,
	}
	if options.At != nil {
		row["at"] = *options.At
	}
	return emit(row)
}

// The installed commands use a fixed relative root; the map receipt instead
// supplies instructions for a new local copy, where absolute paths are needed.
func plainInstalledCarry(r entry.Row, root string) string {
	if r["kind"] == "local-map" {
		return fmt.Sprintf("Local map carry bundle published: %s\n%s", r["path"], r["message"])
	}
	histories, _ := r["histories"].([]entry.CarriedWorldHistory)
	var text strings.Builder
	fmt.Fprintf(&text, "Carry bundle published: %s\nHistory library (--root): %s\n", r["path"], root)
	fmt.Fprintln(&text, "In the bundle directory, run the following command with the same-version built-in program:")
	_, cut := r["at"]
	for _, h := range histories {
		scope := "dependency prefix"
		if h.Scope == "full-head" {
			scope = "full head"
			if cut {
				scope = "bundled cut"
			}
		}
		fmt.Fprintf(&text, "%s (%s, %s), step %d, root %s\n%s\n", h.History, h.Role, scope, h.Head, h.Digest, h.Show)
	}
	fmt.Fprint(&text, "See the carry boundary in the in-bundle READ-ME.txt.")
	return text.String()
}

func openCarryRule(path string) ([]byte, os.FileInfo, error) {
	if filepath.Ext(path) != ".star" {
		return nil, nil, entry.Invalid("carry requires an explicitly selected .star rule")
	}
	file, err := timeline.OpenPortableFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > trustedRuleSourceLimit {
		return nil, nil, entry.Invalid("carry requires a regular .star file no larger than 16 KiB")
	}
	source, err := io.ReadAll(io.LimitReader(file, trustedRuleSourceLimit+1))
	if err != nil {
		return nil, nil, err
	}
	if len(source) > trustedRuleSourceLimit {
		return nil, nil, entry.Invalid("The explicitly selected .star file for carry exceeds 16 KiB")
	}
	if err := timeline.RecheckPortableFile(file); err != nil {
		return nil, nil, err
	}
	return source, info, nil
}
