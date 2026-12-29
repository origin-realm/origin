package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/internal/legacyworld"
	"github.com/origin-realm/origin/proto/spec"
)

const compatHelp = `usage: origin-replay compat -ledger <file or directory> [-out NEW | -check COPY] [-text]
       [-reference FILE] [-aion DIR] [-resident SELF] [-moments FILE] [-events FILE] [-steps N -world DIR]

Inspect read-only by default. A new directory contains the native journal
and origin.json (source SHA-256, converter, any losses and output seals).
To verify the copy independently use -check instead of -out with the SAME
inputs and options, including any -reference used for -out. Never use a
running world as the source.
ATLAS outboxes and resident DLC registries are auxiliary journals, not
world histories. To identify a legacy Genesis Ignite v1 book, pass its
file explicitly with -ledger FILE. This release does not replay it;
genesis-ignite/offline-v1 is a different format.

Examples (replace the sample paths with your own inputs and unused outputs):
  origin-replay compat -ledger old.jsonl -reference retained.jsonl -text
  origin-replay compat -ledger old.jsonl -reference retained.jsonl -out recovered
  origin-replay compat -ledger old.jsonl -reference retained.jsonl -check recovered
  origin-replay compat -ledger old.jsonl -out walk -steps 3 -world "LEGACY_WORLD_DIR"
  origin-replay compat -ledger "ATLAS_ARCHIVE_DIR" -out fork -events new-events.jsonl

-steps   add legacy exploration steps to a separate continued.jsonl, not a
         replay of combat. Requires a surviving resident with a recorded
         position and tier that allows exploration under the supplied world.
-world   required with -steps: the caller supplies a compatible legacy
         world directory with its tier envelope. No legacy world is bundled
         for this option.
-events  apply a local ATLAS outbox to a COPY with paired moments.jsonl,
         under its original v1 or v2 law; no worker is called.
-moments name the paired ATLAS control journal if files were renamed.
-reference compare every byte of the PRIMARY journal with a separately
         retained, trusted original. Refuse at the first changed or missing
         record. Without it no complete original cut can be certified.
-aion    registered aion directory, or METRON author directory (realm.json).
         ATLAS and Basalt Cove are recognized by content hash.
-resident override the standing for registered Realm replay.
-text    show a summary instead of the default single JSON record.

Exit 0 checked within the stated scope; 1 refused data, conflict or I/O;
2 usage; 5 partial. A readable journal can return 5 just because no
retained original was supplied for comparison; this does not mean it is
damaged. Check losses and limitations for the reason. An old inline draw
without its own event is diagnosed but never materialized.
`

type compatOptions struct {
	source, out, check, world, aion, resident, moments, events string
	requestedControl                                           string
	reference                                                  string
	steps                                                      int
	text                                                       bool
}

type fileSeal struct {
	Name   string    `json:"file"`
	Bytes  int64     `json:"bytes"`
	SHA256 spec.Hash `json:"sha256"`
}

type compatReport struct {
	chronos.JournalConversion
	Source            string              `json:"source"`
	Status            string              `json:"status"`
	Checks            []string            `json:"checks"`
	Limitations       []string            `json:"limitations,omitempty"`
	World             string              `json:"world,omitempty"`
	Run               spec.RunID          `json:"run,omitempty"`
	ContentHash       spec.Hash           `json:"content_hash,omitempty"`
	NativeRecords     int                 `json:"native_records,omitempty"`
	OperationsVersion uint32              `json:"operations_version,omitempty"`
	Companion         *fileSeal           `json:"companion,omitempty"`
	Events            *fileSeal           `json:"events,omitempty"`
	Motion            *legacyworld.Report `json:"continuation,omitempty"`
	Files             []fileSeal          `json:"files,omitempty"`
	Error             string              `json:"error,omitempty"`
	Next              string              `json:"next,omitempty"`
}

func runCompat(args []string, stdout, stderr io.Writer) int {
	var opt compatOptions
	fs := flag.NewFlagSet("origin-replay compat", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opt.source, "ledger", "", "")
	fs.StringVar(&opt.out, "out", "", "")
	fs.StringVar(&opt.check, "check", "", "")
	fs.StringVar(&opt.reference, "reference", "", "")
	fs.StringVar(&opt.aion, "aion", "", "")
	fs.StringVar(&opt.resident, "resident", "", "")
	fs.StringVar(&opt.moments, "moments", "", "")
	fs.StringVar(&opt.events, "events", "", "")
	fs.StringVar(&opt.world, "world", "", "")
	fs.IntVar(&opt.steps, "steps", 0, "")
	fs.BoolVar(&opt.text, "text", false, "")
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, compatHelp)
		return 0
	}
	r := compatReport{Source: filepath.Base(opt.source), Status: "refused"}
	if err == nil {
		switch {
		case opt.source == "" || fs.NArg() != 0:
			err = errors.New("supply -ledger FILE or -ledger DIRECTORY; no positional arguments")
		case opt.check != "" && opt.out != "":
			err = errors.New("choose -out NEW or -check COPY, not both")
		case opt.steps < 0 || (opt.steps > 0) != (opt.world != ""):
			err = errors.New("use -steps 3 together with -world <world directory>")
		case opt.steps > 0 && opt.events != "":
			err = errors.New("use either legacy -steps or ATLAS -events")
		case (opt.events != "" || opt.steps != 0) && opt.out == "" && opt.check == "":
			err = errors.New("continuation requires -out NEW or -check COPY")
		}
	}
	code := 2
	if err == nil {
		code = 1
		err = opt.inspect(&r)
		if err == nil {
			code = 0
		}
		if errors.Is(err, chronos.ErrInlineDraw) || err == nil && r.Status == "partial" {
			code = 5
		}
	}
	if err != nil {
		r.Status = "refused"
		if code == 5 {
			r.Status = "partial"
		}
		r.Error = err.Error()
		if errors.Is(err, chronos.ErrJournalLockTimeout) {
			// Preserve the legacy ownership classification when the error becomes text.
			r.Error += " (ownership classification: " + chronos.ErrJournalOwned.Error() + ")"
		}
		if r.Next == "" {
			r.Next = "origin-replay compat -h"
			if code == 1 {
				r.Next = opt.nextForError(err)
			}
		}
		if code == 5 {
			r.Next = "Keep the original and inspect it with the historical inline-draw reader; no copy was published."
		}
		fmt.Fprintf(stderr, "origin-replay compat: %s\n%s\n", r.Error, r.Next)
	}
	var data []byte
	if opt.text {
		data = []byte(fmt.Sprintf("%s: %s  %v  %s\nchecks: %v\nsource: %s  losses: %d\n", r.Source, r.Status, r.Formats, r.World, r.Checks, r.SourceSHA256, len(r.Notes)))
		for _, why := range r.Limitations {
			data = fmt.Appendf(data, "%s\n", why)
		}
		if len(r.Notes) > 0 {
			data = fmt.Appendf(data, "line %d %s: %s (omit -text for all entries)\n", r.Notes[0].Line, r.Notes[0].Field, r.Notes[0].Reason)
		}
		if r.Motion != nil {
			data = fmt.Appendf(data, "continued.jsonl: %d new exploration steps verified\n", r.Motion.ContinuedDecrees)
		}
		if err == nil && r.Next != "" {
			data = fmt.Appendf(data, "next: %s\n", r.Next)
		}
	} else {
		var encodeErr error
		data, encodeErr = json.Marshal(r)
		if encodeErr != nil {
			fmt.Fprintln(stderr, encodeErr)
			return 1
		}
		data = append(data, '\n')
	}
	if n, err := stdout.Write(data); err != nil || n != len(data) {
		fmt.Fprintln(stderr, "cannot deliver the complete report; check stdout")
		return 1
	}
	return code
}

func (o compatOptions) nextForError(err error) string {
	inspect := "origin-replay compat -ledger " + hostQuote(o.source) + " -text"
	var changed referenceMismatch
	var pathErr *os.PathError
	switch {
	case errors.Is(err, chronos.ErrJournalLockTimeout):
		return "Wait for the journal lock to clear, then retry. If a writer is active, stop it before retrying."
	case errors.As(err, &changed):
		return "The separately retained reference and input differ. Preserve both; choose the intended stopped copy before converting. To compare without writing:\n" +
			inspect + " -reference " + hostQuote(o.reference)
	case errors.Is(err, os.ErrNotExist) && errors.As(err, &pathErr):
		check := "ls -ld -- "
		if runtime.GOOS == "windows" {
			check = "Get-Item -LiteralPath "
		}
		return "Check the missing path, then correct the corresponding option and retry.\n" + check + hostQuote(pathErr.Path)
	case errors.Is(err, os.ErrExist):
		return "Keep every option in the original command; change only -out to an unused directory."
	default:
		return "Check the reported line and confirm the format and version. If this reader does not support it, use the original host; keep the file unchanged. To inspect without writing:\n" + inspect
	}
}

func (o compatOptions) inspect(r *compatReport) error {
	if err := o.resolve(); err != nil {
		return err
	}
	r.Source = filepath.Base(o.source)
	var referenceHash spec.Hash
	if o.reference != "" {
		var err error
		referenceHash, err = compareReference(o.source, o.reference)
		if err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "origin-replay-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	names, err := o.read(dir, r)
	if err != nil {
		return fmt.Errorf("%s: %w", o.source, err)
	}
	if referenceHash != "" && r.SourceSHA256 != referenceHash {
		return errors.New("journal changed during verification; stop its writer and compare a stable copy")
	}
	if o.requestedControl != "" {
		checked := false
		for _, name := range names {
			if name == o.requestedControl {
				checked = true
			}
		}
		if !checked {
			return fmt.Errorf("%s is not a control journal for this world; supply the matching world and its original host", o.requestedControl)
		}
	}
	if len(names) == 0 {
		// Recognition-only formats have no converted payload or receipt.
		r.Status = "partial"
		if referenceHash != "" {
			r.Checks = append(r.Checks, "primary journal bytes match the trusted original")
		}
		return nil
	}
	for _, name := range names {
		info, err := sealFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if o.check != "" {
			existing, err := sealFile(filepath.Join(o.check, name))
			if err != nil {
				return err
			}
			if info != existing {
				return fmt.Errorf("%s differs from the verified conversion (use the original input and the same options)", name)
			}
		}
		r.Files = append(r.Files, info)
	}
	r.Status = "checked"
	if len(r.Notes) > 0 || len(r.Limitations) > 0 {
		r.Status = "partial"
	}
	// The old receipt shape remains checkable, byte for byte. A receipt alone
	// still cannot prove that its source was the complete original cut.
	oldReceipt := *r
	if referenceHash == "" {
		r.Status = "partial"
		r.Limitations = append(r.Limitations, "no trusted original supplied: this journal may have lost whole records or contain byte changes; supply -reference FILE")
	} else {
		r.Checks = append(r.Checks, "primary journal bytes match the trusted original")
	}
	// Host guidance is not part of the sealed receipt: an absolute copy can
	// be moved and the same bytes verified at its new location.
	receipt, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	receipt = append(receipt, '\n')
	if o.check != "" {
		if err := checkCopyCompanions(o.check, names); err != nil {
			return err
		}
		path := filepath.Join(o.check, "origin.json")
		stored, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(stored, receipt) {
			matches, err := matchesOlderCompatReceipt(stored, *r, oldReceipt)
			if err != nil {
				return err
			}
			if !matches {
				return fmt.Errorf("%s: source, converter, continuation or receipt changed; repeat with the same options", path)
			}
		}
		r.Checks = append(r.Checks, "source and output hashes + receipt")
	}
	if o.out != "" {
		if err := os.WriteFile(filepath.Join(dir, "origin.json"), receipt, 0600); err != nil {
			return err
		}
		if err := publish(dir, o.out, append(names, "origin.json")); err != nil {
			return err
		}
	}
	if r.Next == "" {
		r.Next = o.hostNext(r, names[0])
	}
	return nil
}

func matchesOlderCompatReceipt(stored []byte, current, priorToReference compatReport) (bool, error) {
	older := []compatReport{priorToReference}
	if current.Formats[lab1] != 0 || current.Formats[lab2] != 0 {
		older = append(older, labEnvelopeReceipt(current), labEnvelopeReceipt(priorToReference))
	}
	for _, report := range older {
		expected, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return false, err
		}
		if bytes.Equal(stored, append(expected, '\n')) {
			return true, nil
		}
	}
	return false, nil
}

// Only write to a new directory. Every file is created exclusively and the
// receipt is the last file; never replace or recursively remove a user's tree.
func publish(stage, out string, names []string) (err error) {
	if err = os.Mkdir(out, 0700); err != nil {
		return err
	}
	var written []string
	defer func() {
		if err != nil {
			for _, path := range written {
				_ = os.Remove(path)
			}
			_ = os.Remove(out)
		}
	}()
	for _, name := range names {
		path := filepath.Join(out, name)
		if _, err = copyFile(filepath.Join(stage, name), path); err != nil {
			return err
		}
		written = append(written, path)
	}
	return nil
}
