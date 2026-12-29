package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const (
	residentPinPrefix        = "ohref1."
	residentReferenceMeaning = "Verifies only an excerpt from a question opened in this volume. It is not a decision on the full item, grants no permission to act, and does not establish that anyone read, approved, or reviewed it. Byte offsets are zero-based, with an inclusive start and exclusive end. Compare with sourceBytes to see what was left out. Create a new reference after moving the volume."
)

var errResidentReferenceKind = errors.New("Use --kind only with original or words from the registered question, not with --original-verdict. To reference an original verdict, use resident reference --id <task-id> --original-verdict=<review-step>:<prefix-digest>. The review record ref is not the prefix digest. If you do not know the prefix, and have permission in the same volume, run resident reference --id <task-id> without --kind first.")

type residentReferenceRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// A pin carries neither the text nor the task ID, names or directory. Its
// digest binds the locator to the exact quote; it is not a signature.
type residentReferencePin struct {
	Volume   oh.Ref `json:"v"`
	Step     int    `json:"s"`
	Record   oh.Ref `json:"r"`
	Material oh.Ref `json:"m,omitempty"`
	Kind     string `json:"k"`
	Start    int    `json:"a"`
	End      int    `json:"b"`
	Digest   oh.Ref `json:"d"`
	Prefix   string `json:"p,omitempty"`
	Ticket   oh.Ref `json:"t,omitempty"`
}

type residentReferenceView struct {
	Task   string `json:"task"`
	Record struct {
		Step int    `json:"step"`
		Ref  oh.Ref `json:"ref"`
	} `json:"record"`
	Material    oh.Ref                  `json:"materialSha256"`
	Kind        string                  `json:"kind"`
	SourceBytes int                     `json:"sourceBytes"`
	Range       *residentReferenceRange `json:"byteRange,omitempty"`
	Quote       string                  `json:"quote,omitempty"`
	Pin         string                  `json:"pin,omitempty"`
	How         string                  `json:"how,omitempty"`
	Meaning     string                  `json:"meaning"`
}

func (cmd command) residentReference(ctx context.Context, args []string, diagnostic io.Writer) error {
	f := flag.NewFlagSet("resident reference", flag.ContinueOnError)
	var parseDiagnostic bytes.Buffer
	f.SetOutput(&parseDiagnostic)
	id := f.String("id", "", "Task ID. Without --quote, show only the question locator and instructions for selecting an excerpt")
	quote := f.String("quote", "", "Verbatim UTF-8 quotation. Do not change spaces, punctuation, or line breaks")
	kind := f.String("kind", "original", "original for the original material or words for the registered task instructions")
	token := f.String("pin", "", "Reference pin from this volume. Only original verdict pins allow --out")
	anchor := f.String("original-verdict", "", "review-step:prefix-digest. Without --range this only locates a record")
	span := f.String("range", "", "Select original verdict bytes as start:end, zero-based with an inclusive start and exclusive end")
	out := f.String("out", "", "Save only JSON from an explicitly selected original verdict excerpt or a reloaded verdict pin, to a new file outside the volume")
	if err := f.Parse(args); err != nil {
		if residentVerdictReferenceArgs(args) {
			return errResidentVerdictReference
		}
		f.SetOutput(diagnostic)
		_, _ = io.Copy(f.Output(), &parseDiagnostic)
		return err
	}
	if !cmd.materialOnly || f.NArg() != 0 {
		return errors.New("Usage: oh --ledger <volume> --material resident reference --id <task-id> [--kind original|words] [--quote <verbatim-quotation>] or resident reference --pin <pin>")
	}
	var pinMode, quoteMode, kindMode, verdictMode, rangeMode, outMode bool
	verdictFlags := 0
	f.Visit(func(option *flag.Flag) {
		pinMode = pinMode || option.Name == "pin"
		quoteMode = quoteMode || option.Name == "quote"
		kindMode = kindMode || option.Name == "kind"
		verdictMode = verdictMode || option.Name == "original-verdict"
		rangeMode = rangeMode || option.Name == "range"
		outMode = outMode || option.Name == "out"
		switch option.Name {
		case "id", "original-verdict", "range", "out":
			verdictFlags++
		}
	})
	var pin residentReferencePin
	if verdictMode {
		if kindMode {
			return errResidentReferenceKind
		}
		step, prefix, ok := parseResidentVerdictAnchor(*anchor)
		if !ok || strings.TrimSpace(*id) == "" || f.NFlag() != verdictFlags ||
			outMode && !rangeMode || validateResidentPickFlags(f, args) != nil {
			return errResidentVerdictReference
		}
		pin.Step, pin.Prefix, pin.Kind = step, prefix, residentVerdictReferenceKind
		if rangeMode {
			start, end, ok := parseResidentVerdictRange(*span)
			if !ok {
				return errResidentVerdictRange
			}
			pin.Start, pin.End = start, end
		}
		return cmd.residentReferenceVerdict(ctx, *id, pin, *out)
	}
	if rangeMode || outMode && !pinMode {
		return errResidentVerdictReference
	}
	if pinMode {
		if f.NFlag() != 1 && !(outMode && f.NFlag() == 2) {
			return errors.New("Do not combine --pin with --id, --kind, or --quote")
		}
		var err error
		pin, err = decodeResidentReferencePin(*token)
		if err != nil {
			return err
		}
		if pin.Kind == residentVerdictReferenceKind {
			if validateResidentPickFlags(f, args) != nil {
				return errResidentVerdictReference
			}
			return cmd.residentReferenceVerdict(ctx, "", pin, *out)
		}
		if outMode {
			return errResidentVerdictReference
		}
		*kind = pin.Kind
	} else {
		if !residentReferenceKind(*kind) {
			return errResidentReferenceKind
		}
		if strings.TrimSpace(*id) == "" {
			return errors.New("Specify --id <task-id>. --kind accepts only original or words")
		}
		if quoteMode && !residentReferenceText(*quote) {
			return errors.New("The quotation must be nonblank, valid UTF-8")
		}
	}
	root, err := filepath.EvalSymlinks(cmd.dir)
	if err != nil {
		return fmt.Errorf("Could not locate this materials volume: %w", err)
	}
	volume := residentReferenceVolume(root)
	if pinMode && pin.Volume != volume {
		return errors.New("This pin belongs to a different materials volume. Select the original volume, or create a new reference after moving the volume")
	}

	s, _, err := cmd.stageScoped(ctx, false, true, "")
	if err != nil {
		return err
	}
	if s.HistoricalRefusal() != "" {
		return errors.New("This volume has historical evidence rejections and cannot be referenced")
	}
	record, err := residentReferenceRecord(s, *id, pin)
	if err != nil {
		return err
	}
	question := record.Entry.Question
	if !resident.OnlyMaterial(*question) || question.Material == "" {
		return errors.New("The selected question is not a referenceable resident materials task")
	}
	if pinMode && pin.Material != question.Material {
		return errors.New("The pin does not match this question's version of the original")
	}
	row, ok := s.RowAt(record.Step, record.Entry.Task)
	if !ok {
		return errors.New("Could not find an accepted record opening this question")
	}
	archive, err := resident.Open(root)
	if err != nil {
		return err
	}
	detail, err := archive.DetailAt(ctx, s, row, record.Step)
	if err != nil {
		return fmt.Errorf("Could not verify the original of the question opened at step %d: %w", record.Step, err)
	}
	text := detail.Original
	taskArg := residentShellArg(row.Task)
	how := fmt.Sprintf("In the same volume, use resident extract --id %s --kind original --ref %s --out <new-file> to see the context in this version of the original. ", taskArg, detail.OriginalRef)
	if *kind == "words" {
		text = row.Question.Words
		how = fmt.Sprintf("In the same volume, use resident handoff --id %s to see the complete registered instructions in task.question.words. ", taskArg)
	}
	view := residentReferenceView{
		Task: row.Task, Material: detail.OriginalRef, Kind: *kind, SourceBytes: len(text),
		How: how, Meaning: residentReferenceMeaning,
	}
	view.Record.Step, view.Record.Ref = record.Step, detail.QuestionRef
	switch {
	case pinMode:
		if pin.End > len(text) {
			return errors.New("The pin's byte range falls outside the selected text")
		}
		part := text[pin.Start:pin.End]
		start, unique := resident.ExactQuoteOffset(text, part)
		if !residentReferenceText(part) || !unique || start != pin.Start || residentReferenceDigest(pin, part) != pin.Digest {
			return errors.New("The pinned bytes or digest do not match, or the quotation is not unique in the selected text")
		}
		view.Pin, view.Quote = *token, part
	case quoteMode:
		start, unique := resident.ExactQuoteOffset(text, *quote)
		if start < 0 {
			return errors.New("The selected text does not contain that exact quotation")
		}
		if !unique {
			return errors.New("The quotation occurs more than once in the selected text. Include more adjacent text verbatim and try again")
		}
		pin = residentReferencePin{
			Volume: volume, Step: view.Record.Step, Record: view.Record.Ref, Material: view.Material,
			Kind: *kind, Start: start, End: start + len(*quote),
		}
		pin.Digest = residentReferenceDigest(pin, *quote)
		view.Pin, view.Quote = encodeResidentReferencePin(pin), *quote
	default:
		view.How += "Once you have selected a quotation, add --quote to this command."
		if !kindMode {
			if citation := cmd.currentResidentVerdictCitation(s, row.Task); citation != "" {
				view.How += " If authorized to view this task's original verdict in the same volume, locate it with " + citation + ". The review record ref is not the prefix digest. Do not add --kind."
			}
		}
		return cmd.write(view)
	}
	view.Range = &residentReferenceRange{Start: pin.Start, End: pin.End}
	return cmd.write(view)
}

// On parse errors, keep the stricter route's operands out of diagnostics even
// if FlagSet stopped before it reached the anchor or pin.
func residentVerdictReferenceArgs(args []string) bool {
	for i, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, _ := residentWriteOption(arg)
		switch name {
		case "original-verdict", "range", "out":
			return true
		case "pin":
			_, value, inline := strings.Cut(arg, "=")
			if !inline && i+1 < len(args) {
				value = args[i+1]
			}
			if pin, err := decodeResidentReferencePin(value); err == nil && pin.Kind == residentVerdictReferenceKind {
				return true
			}
		}
	}
	return false
}

func residentReferenceRecord(s oh.Snapshot, id string, pin residentReferencePin) (oh.Record, error) {
	if pin.Step != 0 {
		if pin.Step > len(s.Log) {
			return oh.Record{}, errors.New("The pin's question opening step is outside this volume")
		}
		record := s.Log[pin.Step-1]
		if record.Step != pin.Step || record.Ref != pin.Record || record.Rejection != "" || record.Entry.Question == nil {
			return oh.Record{}, errors.New("The pin does not match this volume's accepted question record")
		}
		return record, nil
	}
	for _, record := range s.Log {
		if record.Entry.Task == id && record.Rejection == "" && record.Entry.Question != nil {
			return record, nil
		}
	}
	return oh.Record{}, errors.New("This volume has no accepted question record for that task ID")
}

func residentReferenceKind(kind string) bool { return kind == "original" || kind == "words" }

func residentReferenceVolume(root string) oh.Ref {
	return oh.BytesDigest([]byte(residentPinPrefix + filepath.ToSlash(root)))
}

func residentReferenceText(text string) bool {
	return utf8.ValidString(text) && strings.TrimSpace(text) != ""
}

func residentReferenceDigest(pin residentReferencePin, quote string) oh.Ref {
	pin.Digest = ""
	return oh.Digest(struct {
		Format string
		Pin    residentReferencePin
		Text   string
	}{residentPinPrefix, pin, quote})
}

func encodeResidentReferencePin(pin residentReferencePin) string {
	raw, _ := json.Marshal(pin) // The pin only contains strings and integers.
	return residentPinPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeResidentReferencePin(token string) (residentReferencePin, error) {
	var pin residentReferencePin
	payload, ok := strings.CutPrefix(token, residentPinPrefix)
	if !ok || len(payload) > 1024 {
		return pin, errors.New("The pin is not in the supported ohref1 format")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(raw, &pin) != nil || encodeResidentReferencePin(pin) != token ||
		!rules.ValidRef(pin.Volume) || !rules.ValidRef(pin.Record) || !rules.ValidRef(pin.Digest) ||
		!pin.validSource() || pin.Step < 1 || pin.Start < 0 || pin.End <= pin.Start {
		return residentReferencePin{}, errors.New("The pin format, digest, or range is invalid")
	}
	return pin, nil
}

func (pin residentReferencePin) validSource() bool {
	if pin.Kind == residentVerdictReferenceKind {
		return pin.Material == "" && rules.ValidRef(pin.Ticket) && residentScopeAnchor.MatchString(pin.Prefix)
	}
	return residentReferenceKind(pin.Kind) && rules.ValidRef(pin.Material) && pin.Ticket == "" && pin.Prefix == ""
}
