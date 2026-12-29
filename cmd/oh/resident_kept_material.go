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

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const keptMaterialMeaning = "This is an original you saved locally. It is not a task, submission, verdict, proof of provenance, or read receipt. It is not carried out with a volume or excerpt. It is tied to its original location on this machine and is not a portable backup. Keep your original file."

const keptPageMaterialMeaning = "This is text you saved locally on the selected task page. It is not the original, a submission, a verdict, or a read receipt. It is not carried out with a volume or excerpt."

const keptMaterialStartHelp = `You can keep your own text here without opening a task or authorizing anyone.
  oh --ledger <new-local-volume-absolute-path> --material resident keep --new-ledger --body <utf-8-file-outside-volume>
The release command allows residents to claim tasks. It does not save text.`

const keptMaterialFileUsage = "Usage: oh --ledger <local-volume-absolute-path> --material resident keep --body <utf-8-file-outside-volume> [--label <your-one-line-description>] [--new-ledger | --id <original-task-id> --question-ref <question-digest> --page-anchor <anchor-from-the-same-handoff>]. When saving to a task page, --body - reads the exact bytes from standard input.\n" +
	"To volunteer an original for everyone using this program to see: oh --ledger <local-volume-absolute-path> --material resident keep --compare-with <kept-material-digest> --label <short-introduction-to-share>. This records permission and a proposal for the scope manager; it does not automatically change the work scope."
const keptMaterialReadUsage = "Usage: oh --ledger <local-volume-absolute-path> --material resident original --ref <kept-material-digest> [--id <original-task-id>]"

type residentKeptItem struct {
	resident.KeptMaterialSummary
	ReadCommand string `json:"readCommand"`
}

func (cmd command) keptMaterialItem(summary resident.KeptMaterialSummary) residentKeptItem {
	return residentKeptItem{summary, cmd.residentLedgerCommand() + " resident original --ref " + string(summary.Ref)}
}

func (cmd command) keptPageMaterialItem(summary resident.KeptMaterialSummary, task string) residentKeptItem {
	item := cmd.keptMaterialItem(summary)
	item.ReadCommand += residentPickShellFlag("--id", task)
	return item
}

func runResidentKeptMaterial(ctx context.Context, globals, options []string, output io.Writer, executable func() (string, error), input io.Reader) error {
	action, args := options[0], options[1:]
	cmd, valid := parseResidentMaterialGlobals(globals, output)
	usage := keptMaterialReadUsage
	if action == "keep" {
		usage = keptMaterialFileUsage
	}
	if !valid || cmd.parentDir != "" {
		return errors.New(usage)
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(output, usage)
		return err
	}
	if action == "original" {
		return cmd.readKeptMaterial(ctx, args)
	}
	if executable != nil {
		program, err := executable()
		if err != nil {
			return err
		}
		cmd.executable = program
	}
	return cmd.fileKeptMaterial(ctx, args, input)
}

func (cmd command) fileKeptMaterial(ctx context.Context, args []string, input io.Reader) error {
	flags := flag.NewFlagSet("resident keep", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	body := flags.String("body", "", "")
	label := flags.String("label", "", "")
	offerRef := flags.String("compare-with", "", "")
	newVolume := flags.Bool("new-ledger", false, "")
	task := flags.String("id", "", "")
	question := flags.String("question-ref", "", "")
	pageAnchor := flags.String("page-anchor", "", "")
	checked := make([]string, 0, len(args))
	separateDash := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--new-ledger" || arg == "-new-ledger":
			arg += "=true"
		case (arg == "--body" || arg == "-body") && i+1 < len(args) && args[i+1] == "-":
			arg += "=-"
			separateDash = true
			i++
		}
		checked = append(checked, arg)
	}
	if validateResidentPickFlags(flags, checked) != nil || parse(flags, args) != nil || (*body == "") == (*offerRef == "") {
		return errors.New(keptMaterialFileUsage)
	}

	var specifiedNewVolume bool
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "new-ledger" {
			specifiedNewVolume = true
		}
	})
	onPage := *task != "" || *question != "" || *pageAnchor != ""
	if *offerRef != "" {
		if onPage || specifiedNewVolume {
			return errors.New(keptMaterialFileUsage)
		}
		offer, err := resident.OfferKeptWalkOriginal(ctx, cmd.executable, cmd.dir, oh.Ref(*offerRef), *label)
		if err != nil {
			return err
		}
		return cmd.write(offer)
	}
	if onPage && (specifiedNewVolume || *task == "" || *question == "" || *pageAnchor == "") ||
		separateDash && !onPage && validateResidentPickFlags(flags, args) != nil {
		return errors.New(keptMaterialFileUsage)
	}
	var item residentKeptItem
	meaning := keptMaterialMeaning
	if onPage {
		page := resident.KeptMaterialPage{Task: *task, QuestionRef: oh.Ref(*question), PageAnchor: oh.Ref(*pageAnchor)}
		summary, err := resident.FileKeptPageMaterial(ctx, cmd.dir, page, *label, func() ([]byte, error) {
			if *body == "-" {
				return keptPageInput(input)
			}
			return keptMaterialInput(cmd.dir, *body)
		})
		if err != nil {
			return err
		}
		item, meaning = cmd.keptPageMaterialItem(summary, *task), keptPageMaterialMeaning
	} else {
		summary, err := cmd.fileOrdinaryKeptMaterial(ctx, *newVolume, *label, *body)
		if err != nil {
			return err
		}
		item = cmd.keptMaterialItem(summary)
	}
	return cmd.write(struct {
		residentKeptItem
		Meaning string `json:"meaning"`
	}{item, meaning})
}

func (cmd command) fileOrdinaryKeptMaterial(ctx context.Context, newVolume bool, label, body string) (resident.KeptMaterialSummary, error) {
	var anchor oh.Ref
	var err error
	if !newVolume {
		anchor, err = resident.KeptMaterialAnchor(ctx, cmd.dir)
		if err != nil {
			return resident.KeptMaterialSummary{}, err
		}
	}
	raw, err := keptMaterialInput(cmd.dir, body)
	if err != nil {
		return resident.KeptMaterialSummary{}, err
	}
	if newVolume {
		if err := resident.ValidateKeptMaterial(label, raw); err != nil {
			return resident.KeptMaterialSummary{}, err
		}
		anchor, err = resident.InitializeKeptMaterialVolume(ctx, cmd.dir)
		if err != nil {
			return resident.KeptMaterialSummary{}, err
		}
	}
	return resident.FileKeptMaterial(ctx, cmd.dir, anchor, label, raw)
}

func keptPageInput(input io.Reader) ([]byte, error) {
	if input == nil {
		return nil, errors.New("No standard input was provided; nothing saved")
	}
	if standard, ok := input.(*os.File); ok {
		info, err := standard.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return nil, errors.New("To save text to a task page, pipe it to standard input. File redirection and interactive input are not accepted")
		}
	}
	raw, err := resident.ReadBytes(input)
	if err != nil {
		return nil, errors.New("Could not read the complete UTF-8 input within the 2 MiB limit; nothing saved")
	}
	return raw, nil
}

func keptMaterialInput(dir, source string) ([]byte, error) {
	failure := errors.New("Only regular, non-linked UTF-8 files outside the volume can be kept. The file was not read in full")
	path, err := filepath.Abs(source)
	if err != nil || !resident.ScopeLocalPath(path) {
		return nil, failure
	}
	sourceDir := filepath.Dir(path)
	if timeline.CheckPortableDirectory(sourceDir) != nil {
		return nil, failure
	}
	physicalDir, err := filepath.EvalSymlinks(sourceDir)
	if err != nil {
		return nil, failure
	}
	relative, relErr := filepath.Rel(dir, filepath.Join(physicalDir, filepath.Base(path)))
	if relErr == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, failure
	}
	f, err := timeline.OpenPortableFile(sourceDir, filepath.Base(path))
	if err != nil {
		return nil, failure
	}
	defer f.Close()
	raw, err := resident.ReadBytes(f)
	if err != nil || timeline.RecheckPortableFile(f) != nil {
		return nil, failure
	}
	return raw, nil
}

func (cmd command) readKeptMaterial(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("resident original", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	ref := flags.String("ref", "", "")
	task := flags.String("id", "", "")
	if validateResidentPickFlags(flags, args) != nil || parse(flags, args) != nil || *ref == "" {
		return errors.New(keptMaterialReadUsage)
	}
	var item resident.KeptMaterial
	var err error
	meaning := keptMaterialMeaning
	if *task == "" {
		anchor, anchorErr := resident.KeptMaterialAnchor(ctx, cmd.dir)
		if anchorErr != nil {
			return anchorErr
		}
		item, err = resident.ReadKeptMaterial(ctx, cmd.dir, anchor, oh.Ref(*ref))
	} else {
		page, pageErr := cmd.readKeptMaterialPage(ctx, *task)
		if pageErr != nil {
			return pageErr
		}
		item, err = resident.ReadKeptPageMaterial(ctx, cmd.dir, page, oh.Ref(*ref))
		meaning = keptPageMaterialMeaning
	}
	if err != nil {
		return err
	}
	return cmd.write(struct {
		resident.KeptMaterialSummary
		Body    string `json:"body"`
		Meaning string `json:"meaning"`
	}{item.KeptMaterialSummary, string(item.Body), meaning})
}

func (cmd command) readKeptMaterialPage(ctx context.Context, task string) (resident.KeptMaterialPage, error) {
	unavailable := errors.New("Could not verify this original task page locally. Reopen it with resident handoff --id first")
	cmd.initializeLedgerWithChecks(nil, nil)
	s, replayErr, volumeErr := cmd.replayScoped()
	if replayErr != nil || volumeErr != nil || !cmd.liveVerdictScope(s) {
		return resident.KeptMaterialPage{}, unavailable
	}
	row, err := lookup(s, task)
	if err != nil {
		return resident.KeptMaterialPage{}, unavailable
	}
	anchor := resident.PageNoteAnchor(s, row.Task)
	archive, err := resident.Open(cmd.dir)
	if anchor == "" || err != nil {
		return resident.KeptMaterialPage{}, unavailable
	}
	detail, err := archive.Detail(ctx, s, row)
	if err != nil {
		return resident.KeptMaterialPage{}, unavailable
	}
	return resident.KeptMaterialPage{Task: row.Task, QuestionRef: detail.QuestionRef, PageAnchor: anchor}, nil
}

func (cmd command) keptPageMaterialIndex(ctx context.Context, page resident.KeptMaterialPage) ([]residentKeptItem, string) {
	summaries, incomplete, err := resident.ListKeptPageMaterials(ctx, cmd.dir, page)
	if err != nil {
		return nil, "Could not verify locally kept text for this page. The original task is unchanged."
	}
	items := make([]residentKeptItem, 0, len(summaries))
	for _, summary := range summaries {
		items = append(items, cmd.keptPageMaterialItem(summary, page.Task))
	}
	if incomplete {
		return items, "Some locally kept text for this page could not be verified and is not listed."
	}
	return items, ""
}

func (cmd command) keptMaterialMenu(ctx context.Context) ([]residentKeptItem, string) {
	anchor, err := resident.KeptMaterialAnchor(ctx, cmd.dir)
	if err != nil {
		return nil, "No standalone local zero-cost materials volume could be verified. Kept materials are not listed."
	}
	summaries, incomplete, err := resident.ListKeptMaterials(ctx, cmd.dir, anchor)
	if err != nil {
		return nil, "Could not verify the location of kept materials. They are not listed."
	}
	items := make([]residentKeptItem, 0, len(summaries))
	for _, summary := range summaries {
		items = append(items, cmd.keptMaterialItem(summary))
	}
	if incomplete {
		return items, "Some kept materials could not be verified. The list is incomplete."
	}
	return items, ""
}

func (cmd command) canStartKeptMaterial() bool {
	dir := residentCarryPath(cmd.dir)
	name := filepath.Base(dir)
	if dir == "" || !filepath.IsLocal(name) || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.ContainsAny(name, ":\x00\r\n") ||
		resident.ScopeFileInfo(filepath.Dir(dir), true) == nil {
		return false
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return true
	}
	if resident.ScopeFileInfo(dir, true) == nil {
		return false
	}
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	entries, err := f.ReadDir(1)
	return len(entries) == 0 && errors.Is(err, io.EOF)
}
