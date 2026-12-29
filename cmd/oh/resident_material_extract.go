package main

import (
	"context"
	"errors"
	"flag"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentMaterialCatalogPageSize = 12

const residentMaterialExtractMeaning = "For local material discovery by readers authorized for the entire volume. An excerpt from external verification output is ordinary material; taking it out of context may lose the conditions under which the original verification applied. The original verdict applies to the original submission only, not the excerpt. Nothing was rerun, reverified, adopted automatically, or written to the ledger."
const residentMaterialExtractExample = "resident extract --id <task-id> --kind stdout --original-verdict=<review-step>:<prefix-digest> --pointer=<catalog-path> --out <new-file-outside-volume>"

var (
	errResidentMaterialExtractUsage  = errors.New("Explicitly select a standalone local materials volume: resident extract --catalog [--after <next-page-step>] or " + residentMaterialExtractExample + ". Do not combine with other extraction options")
	errResidentMaterialExtractReview = errors.New("Could not verify the selected original verdict against this task's historical external review and archived output; no file saved")
	errResidentMaterialExtractOutput = errors.New("No file saved. --out must name a new file in a local directory outside the volume")
)

type residentMaterialExtractFlags struct {
	hasCatalog, hasAfter, catalog bool
	after, anchor, pointer        string
}

type residentMaterialExtractSelection struct {
	catalog     bool
	after, step int
	prefix      string
	parts       []string
}

func registerResidentMaterialExtractFlags(f *flag.FlagSet, opts *residentMaterialExtractFlags) {
	f.BoolFunc("catalog", "For readers authorized for the entire volume: list available top-level JSON Pointers and types by external review step without showing values. Pass the returned nextAfter for the next page", func(value string) error {
		if opts.hasCatalog {
			return errResidentMaterialExtractUsage
		}
		opts.hasCatalog = true
		var err error
		opts.catalog, err = strconv.ParseBool(value)
		return err
	})
	f.Func("after", "Only with --catalog: resume after the original review step returned as nextAfter on the previous page", func(value string) error {
		if opts.hasAfter {
			return errResidentMaterialExtractUsage
		}
		opts.hasAfter, opts.after = true, value
		return nil
	})
	f.StringVar(&opts.anchor, "original-verdict", "", "External review JSON excerpts only: choose a review-step:prefix-digest from the catalog. This anchor does not change on resubmission or reconsideration. Do not use --ref")
	f.StringVar(&opts.pointer, "pointer", "", "External review JSON excerpts only: a nonempty JSON Pointer such as /items/0. Use with --id, --kind stdout, --original-verdict, and --out")
}

func (cmd command) prepareResidentMaterialExtract(f *flag.FlagSet, args []string, opts residentOptions) (*residentMaterialExtractSelection, error) {
	requested := false
	f.Visit(func(option *flag.Flag) {
		switch option.Name {
		case "catalog", "after", "original-verdict", "pointer":
			requested = true
		}
	})
	if !requested {
		return nil, nil
	}
	if !cmd.liveVerdictScope(oh.Snapshot{}) {
		return nil, errResidentMaterialExtractUsage
	}

	extract := opts.extract
	if extract.catalog {
		selection := &residentMaterialExtractSelection{catalog: true}
		count := 1
		if extract.hasAfter {
			count++
			after, err := strconv.Atoi(extract.after)
			if err != nil || after < 0 || strconv.Itoa(after) != extract.after {
				return nil, errResidentMaterialExtractUsage
			}
			selection.after = after
		}
		if f.NFlag() != count {
			return nil, errResidentMaterialExtractUsage
		}
		return selection, nil
	}
	if extract.hasCatalog || extract.hasAfter || f.NFlag() != 5 || validateResidentPickFlags(f, args) != nil ||
		strings.TrimSpace(opts.id) == "" || opts.kind != "stdout" || strings.TrimSpace(opts.out) == "" {
		return nil, errResidentMaterialExtractUsage
	}
	step, prefix, ok := parseResidentVerdictAnchor(extract.anchor)
	if !ok {
		return nil, errResidentMaterialExtractUsage
	}
	parts, err := parseResidentMaterialPointer(extract.pointer)
	if err != nil {
		return nil, err
	}
	return &residentMaterialExtractSelection{step: step, prefix: prefix, parts: parts}, nil
}

type residentMaterialExtractSource struct {
	Task       residentMaterialLabel   `json:"task"`
	Anchor     string                  `json:"anchor"`
	Review     resident.OriginalReview `json:"review"`
	Submission oh.Ref                  `json:"submission"`
	ReceiptRef oh.Ref                  `json:"receiptSha256,omitempty"`
	StdoutRef  oh.Ref                  `json:"stdoutSha256,omitempty"`
}

type residentMaterialCatalogEntry struct {
	residentMaterialExtractSource
	Branches    []residentMaterialBranch `json:"branches"`
	Omitted     int                      `json:"omittedKeys"`
	Unavailable string                   `json:"unavailable,omitempty"`
}

type residentMaterialExtractReceipt struct {
	Source  residentMaterialExtractSource `json:"source"`
	Pointer residentMaterialLabel         `json:"pointer"`
	Type    string                        `json:"type"`
	SHA256  oh.Ref                        `json:"sha256"`
	Bytes   int                           `json:"bytes"`
	Range   residentReferenceRange        `json:"sourceByteRange"`
	Meaning string                        `json:"meaning"`
}

// The archive checks the historical filing, receipt and stdout together.
// Today's detail could have a different receipt (or none while refiled).
func readResidentMaterialExtractSource(ctx context.Context, archive resident.Archive, s oh.Snapshot, then oh.Row, review resident.OriginalReview, prefix string) (residentMaterialExtractSource, []byte, error) {
	source := residentMaterialExtractSource{
		Task: residentMaterialLabel(then.Task), Anchor: strconv.Itoa(review.Step) + ":" + prefix,
		Review: review, Submission: then.Ticket,
	}
	detail, err := archive.DetailAt(ctx, s, then, review.Step)
	if err != nil || detail.Receipt == nil || !rules.ValidRef(detail.ReceiptRef) || !rules.ValidRef(detail.Receipt.Stdout) {
		if err := ctx.Err(); err != nil {
			return source, nil, err
		}
		return source, nil, errResidentMaterialExtractReview
	}
	source.ReceiptRef = detail.ReceiptRef
	source.StdoutRef = detail.Receipt.Stdout
	return source, []byte(detail.Stdout), nil
}

func (cmd command) residentMaterialExtract(ctx context.Context, s oh.Snapshot, opts residentOptions, selection residentMaterialExtractSelection) error {
	if !cmd.liveVerdictScope(s) {
		return errResidentMaterialExtractUsage
	}
	if selection.catalog {
		return cmd.residentMaterialCatalog(ctx, s, selection.after)
	}
	review, then, err := projectResidentVerdictReference(s, selection.step, selection.prefix)
	if err != nil || then.Task != opts.id || then.Question.MaterialChecker != "" {
		return errResidentMaterialExtractReview
	}
	destination, err := residentOutputOutside(opts.out, cmd.dir)
	if err != nil || !residentScopeLocalPath(destination) || !filepath.IsLocal(filepath.Base(destination)) ||
		residentScopeFileInfo(filepath.Dir(destination), true) == nil {
		return errResidentMaterialExtractOutput
	}
	archive, err := resident.Open(cmd.dir)
	if err != nil {
		return errResidentMaterialExtractReview
	}
	source, raw, err := readResidentMaterialExtractSource(ctx, archive, s, then, review, selection.prefix)
	if err != nil {
		return err
	}
	scan, err := scanResidentMaterialJSON(raw, selection.parts)
	if err != nil {
		return err
	}
	span := scan.selected
	part := raw[span.start:span.end]
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := saveResidentBytes(destination, part); err != nil {
		return errResidentMaterialExtractOutput
	}
	return cmd.write(residentMaterialExtractReceipt{
		Source: source, Pointer: residentMaterialLabel(opts.extract.pointer), Type: span.kind,
		SHA256: oh.BytesDigest(part), Bytes: len(part),
		Range:   residentReferenceRange{Start: span.start, End: span.end},
		Meaning: residentMaterialExtractMeaning + " Source byte offsets are zero-based, with an inclusive start and exclusive end. Sibling values are not saved.",
	})
}

func (cmd command) residentMaterialCatalog(ctx context.Context, s oh.Snapshot, after int) error {
	if after > len(s.Log) {
		return errResidentMaterialExtractUsage
	}
	page := struct {
		Entries     []residentMaterialCatalogEntry `json:"entries"`
		NextAfter   int                            `json:"nextAfter,omitempty"`
		TakeExample string                         `json:"takeExample"`
		Meaning     string                         `json:"meaning"`
	}{
		Entries: []residentMaterialCatalogEntry{}, TakeExample: residentMaterialExtractExample,
		Meaning: residentMaterialExtractMeaning + " Shows top-level keys and types, not values. Each review lists up to 32 pointers of up to 160 bytes each; omittedKeys records truncation. Pages are ordered by review step. Use nextAfter as the value for --after. Distinct original reviews are not merged.",
	}
	var archive resident.Archive
	for _, record := range s.Log[after:] {
		if err := ctx.Err(); err != nil {
			return err
		}
		if record.Rejection != "" || record.Entry.Verification == nil {
			continue
		}
		then, ok := s.RowAt(record.Step, record.Entry.Task)
		if !ok || !resident.OnlyMaterial(then.Question) || then.Question.Material == "" || then.Question.MaterialChecker != "" {
			continue
		}
		if len(page.Entries) == residentMaterialCatalogPageSize {
			page.NextAfter = page.Entries[len(page.Entries)-1].Review.Step
			break
		}
		if len(page.Entries) == 0 {
			var err error
			archive, err = resident.Open(cmd.dir)
			if err != nil {
				return errResidentMaterialExtractReview
			}
		}
		prefix := s.PrefixDigest(record.Step)
		review, then, err := projectResidentVerdictReference(s, record.Step, prefix)
		if err != nil {
			return errResidentMaterialExtractReview
		}
		source, raw, err := readResidentMaterialExtractSource(ctx, archive, s, then, review, prefix)
		entry := residentMaterialCatalogEntry{residentMaterialExtractSource: source, Branches: []residentMaterialBranch{}}
		if err == nil {
			var scan residentMaterialJSONScan
			scan, err = scanResidentMaterialJSON(raw, nil)
			entry.Branches, entry.Omitted = scan.branches, scan.omitted
		}
		if err != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			entry.Unavailable = err.Error()
			entry.Branches = []residentMaterialBranch{}
		}
		page.Entries = append(page.Entries, entry)
	}
	return cmd.write(page)
}
