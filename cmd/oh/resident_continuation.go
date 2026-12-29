package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentContinuationParentMeaning = "Based only on the specified tickets from the parent ledger. Later amendments and objections were not carried forward; this is not the latest determination."

func residentContinuationCommand(verb string, options []string) bool {
	return verb == "replay" || verb == "resident" && (len(options) == 0 ||
		slices.Contains([]string{"handoff", "next", "pending-review", "claim", "extract", "submit", "review", "return"}, options[0]))
}

func registerResidentContinuationFlags(f *flag.FlagSet, target *string, ids *[]string) {
	f.Func("to", "New continuation ledger directory; the target must not exist", func(value string) error {
		if *target != "" || strings.TrimSpace(value) == "" {
			return errors.New("Specify a new, nonempty directory once with --to")
		}
		*target = value
		return nil
	})
	f.Func("id", "Select a remaining task by ID; repeat --id for different tasks", func(value string) error {
		if strings.TrimSpace(value) == "" || slices.Contains(*ids, value) {
			return errors.New("Each --id must name a different remaining task and must not be empty")
		}
		*ids = append(*ids, value)
		return nil
	})
}

func (cmd command) residentContinue(ctx context.Context, args []string, diagnostic io.Writer) error {
	if !cmd.materialOnly || cmd.parentDir != "" {
		return errors.New("Create a continuation only from a sealed ordinary material ledger, not a Git ledger or another continuation")
	}
	f := flag.NewFlagSet("resident continue", flag.ContinueOnError)
	f.SetOutput(diagnostic)
	var target string
	var ids []string
	registerResidentContinuationFlags(f, &target, &ids)
	// Go's string flags would otherwise allow --to to consume --id, or vice versa.
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-to", "--to", "-id", "--id":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
				return errors.New("Give explicit values for --to and --id. For a value starting with a hyphen, use --option=value")
			}
			i++
		}
	}
	if err := parse(f, args); err != nil {
		return err
	}
	if target == "" || len(ids) == 0 {
		return errors.New("Specify a new directory with --to and list each --id individually. Remaining tasks are not carried over automatically")
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	s, err := resident.ContinueMaterial(ctx, cmd.dir, target, ids)
	if err != nil {
		return err
	}
	source, ok := s.Continuation()
	if !ok {
		return errors.New("Could not confirm the continuation's parent fingerprint. Inspect the new directory read-only before doing anything else; do not recreate or overwrite it")
	}
	child := cmd
	child.dir, child.parentDir = target, cmd.dir
	base := child.residentLedgerCommand()
	return cmd.write(struct {
		Ledger        string        `json:"ledger"`
		Digest        string        `json:"digest"`
		Source        oh.PageSource `json:"continuation"`
		NextCommand   string        `json:"nextCommand"`
		ReplayCommand string        `json:"replayCommand"`
		Meaning       string        `json:"meaning"`
	}{Ledger: target, Digest: s.Digest, Source: source, NextCommand: base + " resident", ReplayCommand: base + " replay",
		Meaning: "Only the selected remaining ordinary material tasks are carried forward. The original ledger is read-only; its existing prerequisites are not claimed or reviewed again here. " + residentContinuationParentMeaning})
}

func (cmd command) residentTakeParentBody(ctx context.Context, s oh.Snapshot, o residentOptions) error {
	if cmd.parentDir == "" || !rules.ValidRef(oh.Ref(o.ref)) || o.ticket != "" {
		return errors.New("To read a parent prerequisite body, specify --parent-volume explicitly for the continuation and use --kind parent-body --ref <verified-body-fingerprint>")
	}
	raw, err := resident.TakeInherited(ctx, s, o.id, "body", oh.Ref(o.ref))
	if err != nil {
		return err
	}
	ref := oh.BytesDigest(raw)
	if string(ref) != o.ref {
		return errors.New("The verified parent prerequisite body fingerprint did not match; no file was saved")
	}
	if err := saveResidentBytes(o.out, raw); err != nil {
		return err
	}
	return cmd.write(map[string]any{"file": o.out, "sha256": ref, "bytes": len(raw), "origin": "verified-parent"})
}

func (cmd command) residentContinuationLinks(detail *resident.Detail) {
	if cmd.parentDir == "" {
		return
	}
	hasParent := false
	for i := range detail.Upstream {
		link := &detail.Upstream[i]
		if link.Parent != nil && link.Body != "" {
			hasParent = true
			link.Take = cmd.residentLedgerCommand() + " resident extract --id " + residentShellArg(link.Task) +
				" --kind parent-body --ref " + residentShellArg(string(link.Body)) + " --out " + residentPromptNewFile()
		}
	}
	if hasParent && !strings.Contains(detail.Boundary, residentContinuationParentMeaning) {
		detail.Boundary += residentContinuationParentMeaning
	}
}

func (cmd command) checkContinuationOutput(out string) error {
	_, err := residentOutputOutside(out, cmd.dir, cmd.parentDir)
	return err
}

func residentOutputOutside(out string, volumes ...string) (string, error) {
	if strings.TrimSpace(out) == "" {
		return "", errors.New("Use --out to specify a new file outside both ledgers")
	}
	absolute, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(filepath.Dir(absolute))
	if err != nil {
		return "", errors.New("Save to a verified existing directory outside both the original and continuation ledgers")
	}
	for _, dir := range volumes {
		root, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", errors.New("Could not verify the original or continuation ledger directory; no file was saved")
		}
		relative, err := filepath.Rel(root, target)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return "", errors.New("Save the file outside the original and continuation ledger directories")
		}
	}
	return filepath.Join(target, filepath.Base(absolute)), nil
}
