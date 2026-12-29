package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const residentPageNoteUsage = "Usage: oh --ledger <local-ordinary-materials-volume> --material resident note --id=<task-id> --question-ref=<questionRef-from-handoff> --page-anchor=<pageAnchor-from-same-handoff> --quote=<unique-verbatim-excerpt-from-original> --body=<utf-8-note-file>"
const residentPageNoteMeaning = "This note sits beside a quotation from the original. It is not a fact, submission, verdict, or read receipt. " + residentPageNoteCompatibility
const residentPageNoteWarning = "Some notes on this page could not be verified and are not shown. The original task, claiming, and reviewing are unaffected."

const residentPageNoteCompatibility = "Older Oh versions do not show or carry page notes. Use the same Oh version that can read them, add --include-notes after the carry destination (older versions reject it), and check the original page in the copy."

const residentPageNoteReadBeforeWrite = `No note saved: the source page anchor --page-anchor is missing. Another volume may have the same question digest.
Confirm which volume you originally opened, then reopen the source page with these PowerShell commands. Check the original before running the last line:
$volume = Read-Host 'Absolute path to the source volume you actually read'
$id = Read-Host 'Original task ID'
$q = %s --ledger "$volume" --material resident handoff --id="$id" | ConvertFrom-Json
$q.original
$quote = Read-Host 'Check the original, then enter a verbatim excerpt that appears exactly once'
$noteFile = Read-Host 'UTF-8 note file outside the volume'
%s --ledger "$volume" --material resident note --id="$id" --question-ref="$($q.questionRef)" --page-anchor="$($q.pageAnchor)" --quote="$quote" --body="$noteFile"`

const residentPageNoteSourcesUsage = "Usage: oh --ledger <standalone-local-ordinary-materials-volume-absolute-path> --material resident notes. Pass --ledger and its path as separate arguments. Do not add other arguments."

var errResidentPageNotesUsage = errors.New("Use only if authorized to read the entire task page in this volume: oh --ledger <standalone-local-ordinary-materials-volume-absolute-path> --material resident handoff --id=<task-id> --page-notes. Optionally use --page-notes=<page-anchor> to verify the same page in the same volume. Do not combine with other options.")
var errResidentPageNotesTarget = errors.New("Could not verify the selected ordinary materials source page. Check --ledger, --id, and the optional page anchor. Read only if authorized for the entire task page.")

func (o *residentOptions) selectPageNotes(value string) error {
	if o.pageNotes {
		return errResidentPageNotesUsage
	}
	o.pageNotes = true
	if value == "true" {
		return nil // Bare --page-notes deliberately selects the live page by book and ID.
	}
	o.pageNotesAnchor = oh.Ref(value)
	if !rules.ValidRef(o.pageNotesAnchor) {
		return errResidentPageNotesUsage
	}
	return nil
}

func validResidentPageNotesRequest(globals, args []string, flags *flag.FlagSet, id string) bool {
	if flags.NFlag() != 2 || strings.TrimSpace(id) == "" {
		return false
	}
	if _, ok := residentPageNoteBook(globals, io.Discard); !ok {
		return false
	}
	idArgs := slices.DeleteFunc(slices.Clone(args), func(arg string) bool {
		name, value, inline := strings.Cut(arg, "=")
		return name == "--page-notes" && (!inline || rules.ValidRef(oh.Ref(value)))
	})
	return len(idArgs) < len(args) && validateResidentPickFlags(flags, idArgs) == nil
}

type residentPageNotesRead struct {
	ID               string              `json:"id"`
	QuestionRef      oh.Ref              `json:"questionRef"`
	OriginalRef      oh.Ref              `json:"originalSha256"`
	PageAnchor       oh.Ref              `json:"pageAnchor"`
	PageNotes        []resident.PageNote `json:"pageNotes"`
	PageNotesMeaning string              `json:"pageNotesMeaning"`
	PageNotesWarning string              `json:"pageNotesWarning,omitempty"`
	FullHandoff      string              `json:"fullHandoff"`
}

// The caller has selected the live original page and verified its Detail just
// like full handoff. Do not build the other handoff projections or consult the index.
func (cmd command) writeResidentPageNotes(ctx context.Context, archive resident.Archive, s oh.Snapshot, detail resident.Detail, anchor oh.Ref) error {
	id := detail.Task.Task
	notes, skipped := archive.ReadPageNotes(ctx, cmd.dir, s, id)
	if err := ctx.Err(); err != nil {
		return err
	}
	if notes == nil {
		notes = []resident.PageNote{}
	}
	view := residentPageNotesRead{
		ID: id, QuestionRef: detail.QuestionRef, OriginalRef: detail.OriginalRef, PageAnchor: anchor, PageNotes: notes,
		PageNotesMeaning: residentPageNoteMeaning + " Requires permission to read the entire task page. This does not claim or review a task or extend permissions.",
		FullHandoff:      residentPickReadCommand(cmd.residentLedgerCommand()+" resident", "handoff", id),
	}
	if skipped {
		view.PageNotesWarning = residentPageNoteWarning
	}
	return cmd.write(view)
}

func residentPageNoteBook(globals []string, output io.Writer) (command, bool) {
	cmd, ok := parseResidentMaterialGlobals(globals, output)
	if !ok || cmd.parentDir != "" {
		return command{}, false
	}
	_, info := residentScopeDirectory(cmd.dir)
	return cmd, info != nil
}

func readResidentPageNoteSources(ctx context.Context, globals, options []string, output io.Writer, executable func() (string, error)) error {
	if len(options) != 0 {
		return errors.New(residentPageNoteSourcesUsage)
	}
	cmd, ok := residentPageNoteBook(globals, output)
	if !ok {
		return errors.New(residentPageNoteSourcesUsage)
	}
	cmd.initializeLedgerWithChecks(nil, nil)
	s, replayErr, volumeErr := cmd.replayScoped()
	if replayErr != nil || volumeErr != nil || !cmd.liveVerdictScope(s) || !resident.OrdinaryMaterialWork(s) {
		return errors.New("Could not verify a standalone ordinary materials volume. No source page or quotation shown")
	}
	if executable != nil {
		program, err := executable()
		if err != nil {
			return err
		}
		cmd.executable = program
	}
	sources, incomplete := resident.ReadPageNoteSources(ctx, cmd.dir, s)
	if err := ctx.Err(); err != nil {
		return err
	}
	type page struct {
		resident.PageNoteSource
		ReadCommand      string `json:"readCommand"`
		PageNotesCommand string `json:"pageNotesCommand"`
	}
	pages := make([]page, 0, len(sources))
	base := cmd.residentLedgerCommand() + " resident"
	for _, source := range sources {
		read := residentPickReadCommand(base, "handoff", source.ID)
		anchor := resident.PageNoteAnchor(s, source.ID)
		pages = append(pages, page{
			PageNoteSource:   source,
			ReadCommand:      read,
			PageNotesCommand: read + " --page-notes=" + string(anchor),
		})
	}
	warning := ""
	if incomplete {
		warning = "Some notes could not be verified; the results may be incomplete."
	}
	return cmd.write(struct {
		Pages   []page `json:"pages"`
		Meaning string `json:"meaning"`
		Warning string `json:"warning,omitempty"`
	}{pages, "Lists only verified original tasks and quotations. It omits the note bodies and records no reads, claims, or reviews. " + residentPageNoteCompatibility, warning})
}

func (cmd command) residentPageNote(ctx context.Context, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(cmd.stdout, residentPageNoteUsage)
		return err
	}
	flags := flag.NewFlagSet("resident note", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("id", "", "")
	question := flags.String("question-ref", "", "")
	anchor := flags.String("page-anchor", "", "")
	quote := flags.String("quote", "", "")
	body := flags.String("body", "", "")
	if !cmd.materialOnly || !cmd.explicitLedger || cmd.parentDir != "" ||
		validateResidentPickFlags(flags, args) != nil || parse(flags, args) != nil {
		return errors.New(residentPageNoteUsage)
	}
	if *anchor == "" && flags.NFlag() >= 4 {
		program := cmd.residentProgramCommand()
		return fmt.Errorf(residentPageNoteReadBeforeWrite, program, program)
	}
	if flags.NFlag() != 5 {
		return errors.New(residentPageNoteUsage)
	}
	path, err := filepath.Abs(*body)
	if err != nil {
		return errors.New("The note body must be a regular, non-linked UTF-8 file")
	}
	f, err := timeline.OpenPortableFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return errors.New("The note body must be a regular, non-linked UTF-8 file")
	}
	defer f.Close()
	bodyBytes, err := resident.ReadBytes(f)
	if err != nil || timeline.RecheckPortableFile(f) != nil {
		return errors.New("Could not read the complete note body")
	}
	ref, err := resident.FilePageNote(ctx, cmd.ledger, *id, oh.Ref(*question), oh.Ref(*anchor), resident.PageNote{
		Quote: *quote, Body: string(bodyBytes),
	})
	if err != nil {
		return err
	}
	return cmd.write(struct {
		Ref     oh.Ref `json:"pageNoteRef"`
		Meaning string `json:"meaning"`
	}{ref, "Note saved on this page. Use resident handoff --id in the same volume to read it. No read receipt was recorded. " + residentPageNoteCompatibility})
}
