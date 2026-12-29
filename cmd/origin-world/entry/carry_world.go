package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// LocalWorldCarry selects only committed native histories of one installed world.
type LocalWorldCarry struct {
	World, History, Output, ParentHead string
	Parents                            []string
	At                                 *int // nil keeps the selected leaf's current head
}

type CarriedWorldHistory struct {
	History string `json:"history"`
	Role    string `json:"role"`
	Scope   string `json:"scope"`
	Path    string `json:"path"`
	Head    int    `json:"head"`
	Digest  string `json:"digest"`
	Show    string `json:"show"`
}

type CarriedWorld struct {
	Path      string
	Root      string
	Histories []CarriedWorldHistory
	Omitted   []string
}

// CarryInstalledWorld publishes one native lineage without any rule or source
// material. The local CLI supplies its compiled, unmounted installed engine.
func CarryInstalledWorld(ctx context.Context, e Engine, opts LocalWorldCarry) (CarriedWorld, error) {
	if err := ctx.Err(); err != nil {
		return CarriedWorld{}, err
	}
	if _, installed := e.worldFactories(); !installed || len(e.WorldDirs) != 0 ||
		e.LocalWinterRuleID != "" || e.LocalTaskRuleID != "" || e.Residences.Identity() != "" {
		return CarriedWorld{}, bad("This carry accepts only locally installed worlds; external rules and materials are not loaded.")
	}
	if !valid(opts.World) {
		return CarriedWorld{}, bad("carry requires an exact built-in world name")
	}
	if opts.At != nil && (*opts.At < 0 || opts.ParentHead != "") {
		return CarriedWorld{}, bad("--at must be a non-negative integer step number and cannot be combined with --parent-head")
	}
	selection := carrySelection{
		names: append([]string{opts.History}, opts.Parents...), lineage: true, parentHead: opts.ParentHead, at: opts.At,
	}
	seen := make(map[string]bool, len(selection.names))
	for _, name := range selection.names {
		if !valid(name) || seen[name] {
			return CarriedWorld{}, bad("carry history authorization must use exact, non-duplicate local history names")
		}
		seen[name] = true
	}
	if opts.ParentHead != "" && (len(opts.Parents) == 0 || opts.ParentHead != opts.Parents[0]) {
		return CarriedWorld{}, bad("--parent-head must exactly match the first authorized direct-parent name")
	}
	if err := cleanCarryLocations(&e.Root, &opts.Output); err != nil {
		return CarriedWorld{}, err
	}
	if rel, err := filepath.Rel(e.Root, opts.Output); err == nil &&
		rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return CarriedWorld{}, bad("the carry destination must be outside the source root")
	}
	program, err := e.selectProgram(opts.World)
	if err != nil {
		return CarriedWorld{}, bad("carry accepts only the names of installed built-in worlds")
	}
	w := program.world
	if w.BindSources != nil || w.Initial == nil || w.Change == nil || w.Advance == nil {
		return CarriedWorld{}, bad("this built-in world does not use a native rule independent of external materials")
	}

	books := filepath.Join(e.Root, w.ID)
	sourceSession := program.newReader()
	original, err := selection.capture(sourceSession, books)
	if err != nil {
		return CarriedWorld{}, bad("could not verify the explicitly selected native history and complete ordered parent chain; nothing was published")
	}
	if err := checkWorldCarryInputs(ctx, program, selection, original); err != nil {
		return CarriedWorld{}, err
	}
	result := describeCarriedWorld(w.ID, selection, original)
	sourceDirs := append([]string{e.Root}, selection.sourcePaths(books)...)
	published, err := resident.PublishBundle(opts.Output, sourceDirs, func(stage string) error {
		stageRoot, err := selection.writeHistories(stage, w.ID, original)
		if err != nil {
			return err
		}
		stagedSession := program.newReader()
		staged, err := selection.verifyCopies(stagedSession, filepath.Join(stageRoot, w.ID), original)
		if err != nil {
			return bad("the history to publish did not pass cold verification at the explicitly selected physical head and parent chain; nothing was published")
		}
		if err := checkWorldCarryInputs(ctx, program, selection, staged); err != nil {
			return err
		}
		if err := writeWorldBundleManifest(stage, w.ID, result); err != nil {
			return err
		}
		if err := writeWorldCarryReadMe(stage, w.ID, result, selection.at != nil); err != nil {
			return err
		}
		if err := selection.recheckSource(sourceSession, books, original); err != nil {
			return bad("could not re-verify the original cut of the source history or an ancestor; nothing was published")
		}
		return ctx.Err()
	})
	if err != nil {
		if _, safe := err.(problem); safe || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return CarriedWorld{}, err
		}
		return CarriedWorld{}, bad("Cannot verify the source or completely publish to the new destination; nothing was published")
	}
	result.Path = published
	return result, nil
}

func describeCarriedWorld(world string, sel carrySelection, captured []*timeline.Committed) CarriedWorld {
	result := CarriedWorld{Root: "histories", Histories: make([]CarriedWorldHistory, len(captured)), Omitted: []string{
		"unselected ancestor suffix", "sibling history", "other worlds", "work books and external files", "external rules", "model materials",
	}}
	if sel.at != nil {
		result.Omitted = append(result.Omitted, "leaf-history suffix after the selected cutoff step")
	}
	for i, committed := range captured {
		head, digest := committed.Head()
		name, role, scope := sel.names[i], "ancestor", "dependency-prefix"
		switch {
		case i == 0:
			role, scope = "leaf", "full-head"
		case i == 1 && sel.parentHead != "":
			role, scope = "direct-parent", "full-head"
		case i == 1:
			role = "direct-parent"
		}
		result.Histories[i] = CarriedWorldHistory{
			History: name, Role: role, Scope: scope, Path: path.Join(result.Root, world, name),
			Head: head, Digest: digest,
			Show: fmt.Sprintf("origin-world show --root %s --world %s --history %s --json", result.Root, world, name),
		}
	}
	return result
}

func writeWorldCarryReadMe(stage, world string, result CarriedWorld, cut bool) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Built-in world: %s\nBundled history root: %s\n", world, result.Root)
	if cut {
		fmt.Fprintln(&text, "full-head is the selected leaf's bundled cutoff physical head, not the source history's current head; dependency-prefix is the parent dependency prefix. Verification read and checked the selected leaf and its parent chain through each one's committed current head. The sender must already have read access to the full history.")
		fmt.Fprintln(&text, "A cutoff step does not cut any route already written before it or any future plans; required original bytes are not redacted. Check the outgoing bundle yourself first. If you do not want to hand over any required bytes, do not use this mode; do not give it to anyone without authorization to read those original bytes.")
		leaf := result.Histories[0]
		fmt.Fprintf(&text, "A recipient can create a new branch from the bundled cutoff in the root of their own package copy: origin-world fork --root %s --world %s --history %s --at %d --name recipient-branch\n",
			result.Root, world, leaf.History, leaf.Head)
	} else {
		fmt.Fprintln(&text, "In the table below, full-head is the explicitly selected full head; dependency-prefix is the dependency prefix, not the source ancestor's current head. Verification read and checked the entire explicitly selected ancestor history.")
	}
	fmt.Fprintln(&text, "Not carried: "+strings.Join(result.Omitted, ", "))
	fmt.Fprintln(&text, "This package retains the bytes of the explicitly selected source ledger without redaction; give it only to someone who already has permission to read the full history. It is not a limited-view prompt for a resident at that point in time.")
	fmt.Fprintln(&text, "Use origin-world open --bundle with the absolute path of this package. It displays completed steps without advancing the history.")
	fmt.Fprintln(&text, "Verify each entry individually: from the package root, use the matching built-in program to run each show command and check the world, step count, and root.")
	for _, h := range result.Histories {
		fmt.Fprintf(&text, "\n%s %s (%s): %d steps, root %s\n%s\n", h.Path, h.Role, h.Scope, h.Head, h.Digest, h.Show)
	}
	return writeCarryFile(filepath.Join(stage, "READ-ME.txt"), []byte(text.String()))
}

func checkWorldCarryInputs(ctx context.Context, program worldProgram, sel carrySelection, captured []*timeline.Committed) error {
	for i, committed := range captured {
		book := committed.History()
		for _, event := range book.Events {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !program.portableNativeInput(book, event) {
				return bad(fmt.Sprintf("Built-in world history %s contains non-portable original input at step %d (physical position %d); nothing was published",
					sel.names[i], event.Step, event.Position))
			}
		}
	}
	return nil
}

func (program worldProgram) portableNativeInput(book timeline.History, event timeline.Event) bool {
	record, err := program.readGenesisFork(event)
	if err != nil || record != nil {
		// The selected program has replayed the exact native event. A
		// private record cannot fall back to ordinary control admission.
		return err == nil && record.Portable
	}
	if event.Kind == "fork" && reservedGenesisFork(program.world, event.Step, event.Payload) {
		return false
	}
	return safeWorldCarryInput(program.world, book, event)
}

func safeWorldCarryInput(w pack.World, book timeline.History, event timeline.Event) bool {
	// The replay adapter strips model wrappers before Advance. Always
	// inspect the actual event bytes, not an action lifted from the state.
	if !utf8.Valid(event.Payload) || object(event.Payload) != nil {
		return false
	}
	if event.Kind == "fork" {
		selection, err := decodeActionBorrow(w, event.Step, event.Payload)
		if err != nil || selection != nil {
			return err == nil
		}
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(event.Payload, &fields) != nil || fields["model"] != nil {
		return false
	}
	if fields[pack.LocalAnswerKey] != nil {
		// This is export of a verified receipt, not research input admission.
		return event.Kind == "step" && event.Step > 0 && event.Step < len(book.States) &&
			w.LocalChoice != nil && w.PortableLocalAnswer != nil &&
			w.PortableLocalAnswer(event.Step, book.States[event.Step], event.Payload)
	}
	switch event.Kind {
	case "fork":
		return safeCarryControls(w.ForkControls(), fields, false) && w.AllowsFork(event.Step, event.Payload) == nil
	case "step":
		if safeCarryControls(w.Controls, fields, true) && w.Allows(event.Payload) == nil {
			return true
		}
		if w.StepIntent == nil || event.Step < 1 || event.Step >= len(book.States) ||
			!uniqueCarryJSON(json.NewDecoder(bytes.NewReader(event.Payload))) {
			return false
		}
		intent, err := w.StepIntent(event.Step, book.States[event.Step-1], event.Payload)
		return err == nil && intent.Explicit && intent.SingleUse && intent.Identity != ""
	default:
		return false
	}
}

func safeCarryControls(controls []pack.Control, fields map[string]json.RawMessage, step bool) bool {
	for name, raw := range fields {
		i := slices.IndexFunc(controls, func(c pack.Control) bool { return c.Key == name })
		if i < 0 || (step && controls[i].AtStart) {
			return false
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return false
		}
		switch value.(type) {
		case float64, bool:
		case string:
			if len(controls[i].Choices) == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// An installed one-shot validator must see the original research object, not a
// last-wins equivalent. Check nested keys too before invoking that validator.
func uniqueCarryJSON(d *json.Decoder) bool {
	d.UseNumber()
	token, err := d.Token()
	if err != nil {
		return false
	}
	switch token {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || name == "model" || seen[name] || !uniqueCarryJSON(d) {
				return false
			}
			seen[name] = true
		}
	case json.Delim('['):
		for d.More() {
			if !uniqueCarryJSON(d) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}
