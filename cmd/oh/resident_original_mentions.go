package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"iter"
	"os"
	"strings"
	"unicode"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const residentMentionsOption = "mentions-from"
const residentMentionsMeaning = "Use only if authorized to query every question's original in the source volume. This search filters on the declared seat in the ledger, not authenticated identity or permission. It searches only questions opened after the review of each of that seat's still-passing tickets. It matches complete ASCII task IDs of at least 12 bytes and excludes some common path and URL forms. A match is a literal task ID in an original, not proof of an intended mention, dependency, adoption, reading, or agreement. No match does not establish that no one mentioned it. Formal links refer only to the exact upstream ticket registered by a current live submission; consult the current ticket's status to see whether it passed. Attribution to a seat refers to the submission record retained on the current row; returned submissions are not live. Pass reference arguments only to the program with the global arguments for the same source volume. These results do not execute commands."

const residentPageMentionsMeaning = "Use only if authorized to read every question's original in this volume. Starting from the selected task's opening step, search only the originals of later questions in this volume, not submissions, reviews, or attribution. Matches must be complete ASCII task IDs of at least 12 bytes. The search filters some common path and URL forms. A match is a literal clue, not evidence of a citation, dependency, adoption, reading, or agreement. No match does not establish that no one mentioned it. Locator arguments are for the source volume only and do not execute commands."

var errResidentMentionsUsage = errors.New("If authorized to search every question's original, use oh --ledger <standalone-local-ordinary-materials-volume> --material resident handoff --mentions-from originals with either --id=<original-task-id> or --by <public-seat> [--family <registered-family>]. Do not combine with other handoff options")
var errResidentMentionsBook = errors.New("Could not verify the standalone local ordinary materials source volume, or it changed during the query; no mentions returned")

func registerResidentMentions(f *flag.FlagSet, enabled *bool) {
	f.Func(residentMentionsOption, "originals: if authorized to query every question's original in this standalone local ordinary materials volume, find complete task IDs in later questions using --id <original-task-id> or --by <submitting-seat>", func(value string) error {
		if value != "originals" || *enabled {
			return errResidentMentionsUsage
		}
		*enabled = true
		return nil
	})
}

type residentOriginalMentionView struct {
	Meaning           string `json:"meaning"`
	State             string `json:"state"`
	Digest            string `json:"digest"`
	ThroughStep       int    `json:"throughStep"`
	SearchablePassed  int    `json:"searchablePassed"`
	UnsupportedPassed int    `json:"unsupportedPassedIds"`
	residentOriginalMentionCoverage
	Mentions []residentOriginalMention `json:"mentions"`
}

type residentOriginalMentionCoverage struct {
	EligibleLaterOpenings int   `json:"eligibleLaterOpenings"`
	OriginalsScanned      int   `json:"originalsScanned"`
	UnavailableOpenings   []int `json:"unavailableOpeningSteps,omitempty"`
}

type residentPageMentionView struct {
	Meaning     string                     `json:"meaning"`
	State       string                     `json:"state"`
	Digest      string                     `json:"digest"`
	ThroughStep int                        `json:"throughStep"`
	Source      residentPageMentionOpening `json:"source"`
	residentOriginalMentionCoverage
	Mentions []residentPageMentionOpening `json:"mentions"`
}

type residentPageMentionOpening struct {
	Task         string   `json:"task"`
	OpeningStep  int      `json:"openingStep"`
	QuestionRef  oh.Ref   `json:"questionRef"`
	OriginalRef  oh.Ref   `json:"originalSha256"`
	OriginalArgs []string `json:"sameLedgerOriginalReferenceArgs"`
}

type residentOriginalMention struct {
	Task                     string                         `json:"task"`
	OpeningStep              int                            `json:"openingStep"`
	QuestionRef              oh.Ref                         `json:"questionRef"`
	OriginalRef              oh.Ref                         `json:"originalSha256"`
	Status                   oh.Status                      `json:"currentStatus"`
	RecordedSubmissionBySeat bool                           `json:"recordedSubmissionBySeat"`
	OriginalArgs             []string                       `json:"sameLedgerOriginalReferenceArgs"`
	Prior                    []residentOriginalMentionPrior `json:"prior"`
}

type residentOriginalMentionPrior struct {
	Task                 string `json:"task"`
	Ticket               oh.Ref `json:"passedTicket"`
	ReviewStep           int    `json:"passageStep"`
	ExactCurrentFiledUse *bool  `json:"exactCurrentFiledUse"`
}

type residentMentionTarget struct {
	row        oh.Row
	reviewStep int
}

func (cmd command) residentOriginalMentions(ctx context.Context, by oh.Actor, id string) error {
	return cmd.readOrdinaryResidentBook(ctx, errResidentMentionsUsage, errResidentMentionsBook, func(book command, s oh.Snapshot) (any, error) {
		if id == "" {
			return book.projectResidentOriginalMentions(ctx, s, by)
		}
		return book.projectResidentPageMentions(ctx, s, id)
	})
}

// readOrdinaryResidentBook pins one explicitly selected volume and publishes a
// projection only after another check of the same directory and journal head.
func (cmd command) readOrdinaryResidentBook(ctx context.Context, usage, bookError error, project func(command, oh.Snapshot) (any, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !cmd.materialOnly || cmd.parentDir != "" || !cmd.explicitLedger {
		return usage
	}
	root, identity := residentScopeDirectory(cmd.dir)
	if identity == nil {
		return bookError
	}
	cmd.dir = root
	// These are bounded material projections, not a re-verification.
	// Do not run fixed native validators on embedded proofs.
	cmd.ledger = oh.NewLedger(root)
	s, replayErr, volumeErr := cmd.replayScoped()
	if replayErr != nil || volumeErr != nil || s.HistoricalRefusal() != "" ||
		len(s.Log) == 0 || !resident.OrdinaryMaterialWork(s) {
		return bookError
	}

	view, err := project(cmd, s)
	if err != nil {
		return err
	}
	_, current := residentScopeDirectory(root)
	if current == nil || !os.SameFile(identity, current) || !cmd.residentHeadUnchanged(s) {
		return bookError
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return cmd.write(view)
}

func (cmd command) projectResidentOriginalMentions(ctx context.Context, s oh.Snapshot, by oh.Actor) (residentOriginalMentionView, error) {
	view := residentOriginalMentionView{
		Meaning: residentMentionsMeaning, State: "searched", Digest: s.Digest,
		ThroughStep: len(s.Log), Mentions: []residentOriginalMention{},
	}
	var selection residentResumeSelection
	selection.scan(0, s, by)
	if len(selection.families) > 1 {
		return view, errors.New("This seat name is registered to more than one family. Supply the originally registered --family; no mentions returned")
	}
	if len(selection.families) == 0 {
		view.State = "no-registered-seat"
		return view, nil
	}
	for family := range selection.families {
		by.Family = family
	}

	rows := make(map[string]oh.Row)
	wanted := make(map[oh.Ref]string)
	for _, row := range s.Rows() {
		rows[row.Task] = row
		if (row.Status == oh.Passed || row.Status == oh.Pending) && row.Claim == nil && row.Submission != nil {
			wanted[row.Ticket] = row.Task
		}
	}
	tickets := findMaterialTicketRecords(s, wanted, rows)
	targets := make(map[string]residentMentionTarget)
	earliest := len(s.Log) + 1
	for _, row := range rows {
		if row.Status != oh.Passed || row.Submission == nil || row.Submission.By != by {
			continue
		}
		if !residentMentionSearchableID(row.Task) {
			view.UnsupportedPassed++
			continue
		}
		review, ok := tickets[row.Ticket].passage(s)
		if !ok {
			return view, errors.New("Could not verify the currently passing ticket for this seat; no mentions returned")
		}
		targets[row.Task] = residentMentionTarget{row: row, reviewStep: review.Step}
		earliest = min(earliest, review.Step)
	}
	view.SearchablePassed = len(targets)
	if len(targets) == 0 {
		view.State = "no-searchable-passed"
		return view, nil
	}

	for record, raw := range cmd.residentLaterOriginals(ctx, s, earliest, &view.residentOriginalMentionCoverage) {
		q := record.Entry.Question
		row := rows[record.Entry.Task]
		file := tickets[row.Ticket].filed
		prior := residentFindOriginalMentions(s, record.Step, raw, targets, row, file)
		if len(prior) == 0 {
			continue
		}
		view.Mentions = append(view.Mentions, residentOriginalMention{
			Task: row.Task, OpeningStep: record.Step, QuestionRef: record.Ref, OriginalRef: q.Material,
			Status: row.Status, RecordedSubmissionBySeat: row.Submission != nil && row.Submission.By == by,
			OriginalArgs: residentMentionOriginalArgs(row.Task), Prior: prior,
		})
	}
	if len(view.UnavailableOpenings) != 0 || view.UnsupportedPassed != 0 {
		view.State = "partial"
	}
	return view, ctx.Err()
}

func (cmd command) projectResidentPageMentions(ctx context.Context, s oh.Snapshot, id string) (residentPageMentionView, error) {
	var view residentPageMentionView
	if !residentMentionSearchableID(id) {
		return view, errors.New("Searching by task requires a complete ID of at least 12 bytes, using only ASCII letters, digits, dots, hyphens, or underscores. No query was run")
	}
	source, err := residentReferenceRecord(s, id, residentReferencePin{})
	if err != nil {
		return view, err
	}
	if !residentMentionOriginalBound(*source.Entry.Question, source.Ref) {
		return view, errors.New("This task has no accepted opening record for ordinary materials; no mentions returned")
	}
	view = residentPageMentionView{
		Meaning: residentPageMentionsMeaning, State: "searched", Digest: s.Digest,
		ThroughStep: len(s.Log), Source: residentPageMentionLocation(source), Mentions: []residentPageMentionOpening{},
	}
	for record, raw := range cmd.residentLaterOriginals(ctx, s, source.Step, &view.residentOriginalMentionCoverage) {
		for token := range residentMentionTokens(raw) {
			if token == id {
				view.Mentions = append(view.Mentions, residentPageMentionLocation(record))
				break
			}
		}
	}
	if len(view.UnavailableOpenings) != 0 {
		view.State = "partial"
	}
	return view, ctx.Err()
}

func (cmd command) residentLaterOriginals(ctx context.Context, s oh.Snapshot, after int, coverage *residentOriginalMentionCoverage) iter.Seq2[oh.Record, []byte] {
	return func(yield func(oh.Record, []byte) bool) {
		archive, archiveErr := resident.Open(cmd.dir)
		for _, record := range s.Log {
			if ctx.Err() != nil {
				return
			}
			q := record.Entry.Question
			if record.Step <= after || record.Rejection != "" || q == nil {
				continue
			}
			coverage.EligibleLaterOpenings++
			raw, ok := readResidentMentionOriginal(ctx, archive, archiveErr, *q, record.Ref)
			if !ok {
				coverage.UnavailableOpenings = append(coverage.UnavailableOpenings, record.Step)
				continue
			}
			coverage.OriginalsScanned++
			if !yield(record, raw) {
				return
			}
		}
	}
}

func residentPageMentionLocation(record oh.Record) residentPageMentionOpening {
	return residentPageMentionOpening{
		Task: record.Entry.Task, OpeningStep: record.Step, QuestionRef: record.Ref,
		OriginalRef: record.Entry.Question.Material, OriginalArgs: residentMentionOriginalArgs(record.Entry.Task),
	}
}

func residentMentionOriginalArgs(id string) []string {
	return []string{"resident", "reference", "--id=" + id, "--kind", "original"}
}

func residentMentionOriginalBound(q oh.Question, ref oh.Ref) bool {
	return resident.OnlyMaterial(q) && rules.ValidRef(q.Material) && rules.ValidRef(ref) &&
		len(q.Check) >= 2 && q.Material == oh.Ref(q.Check[1])
}

func readResidentMentionOriginal(ctx context.Context, archive resident.Archive, archiveErr error, q oh.Question, ref oh.Ref) ([]byte, bool) {
	if archiveErr != nil || !residentMentionOriginalBound(q, ref) {
		return nil, false
	}
	contract, err := resident.QuestionContract(q)
	if err != nil {
		return nil, false
	}
	raw, err := archive.Raw(ctx, q.Material)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 || bytes.IndexFunc(raw, residentMentionNonText) >= 0 ||
		(contract != "" && !resident.JSONObject(raw)) {
		return nil, false
	}
	return raw, true
}

func residentMentionNonText(r rune) bool {
	return unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r'
}

// Match case-sensitive ASCII ID tokens, not abbreviations or pieces of longer
// IDs. A dot inside a token stays part of that token; a terminal period does not.
func residentMentionIDByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' ||
		b == '-' || b == '_' || b == '.'
}

func residentMentionSearchableID(id string) bool {
	if len(id) < 12 || strings.Trim(id, ".") != id {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !residentMentionIDByte(id[i]) {
			return false
		}
	}
	return strings.Trim(id, "-_.") != ""
}

// Treat common path/URL-like spans as out of scope. Do not restart inside
// an ASCII URL at a comma, semicolon, exclamation point or apostrophe.
func residentMentionTokens(source []byte) iter.Seq[string] {
	return func(yield func(string) bool) {
		raw := source
		for len(raw) != 0 {
			raw = bytes.TrimLeftFunc(raw, residentMentionSpanBreak)
			end := bytes.IndexFunc(raw, residentMentionSpanBreak)
			if end < 0 {
				end = len(raw)
			}
			span := raw[:end]
			raw = raw[end:]
			if bytes.ContainsAny(span, "/\\") {
				continue
			}
			for end := 0; end < len(span); {
				if !residentMentionIDByte(span[end]) {
					end++
					continue
				}
				start := end
				for end < len(span) && residentMentionIDByte(span[end]) {
					end++
				}
				if end-start < 12 ||
					start > 0 && residentMentionAttached(span[start-1]) ||
					end < len(span) && residentMentionAttached(span[end]) {
					continue
				}
				if !yield(strings.TrimSuffix(string(span[start:end]), ".")) {
					return
				}
			}
		}
	}
}

func residentMentionSpanBreak(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("\"<>\uFF0C\u3002\uFF01\uFF1F\uFF1B\uFF1A\u3001\u2018\u2019\u201C\u201D", r)
}

func residentMentionAttached(b byte) bool {
	return strings.ContainsRune("@#=:%?&+", rune(b))
}

func residentFindOriginalMentions(s oh.Snapshot, openingStep int, raw []byte, targets map[string]residentMentionTarget, row oh.Row, filed *oh.Record) []residentOriginalMentionPrior {
	var result []residentOriginalMentionPrior
	seen := make(map[string]bool)
	var uses map[oh.Ref]oh.Use
	if filed != nil {
		uses = uniqueMaterialUses(filed.Uses)
	}
	for id := range residentMentionTokens(raw) {
		target, tracked := targets[id]
		if !tracked || seen[id] || target.reviewStep >= openingStep {
			continue
		}
		seen[id] = true
		then, ok := s.RowAt(openingStep-1, id)
		if !ok || then.Status != oh.Passed || then.Ticket != target.row.Ticket {
			continue
		}
		item := residentOriginalMentionPrior{Task: id, Ticket: target.row.Ticket, ReviewStep: target.reviewStep}
		if filed != nil {
			use := uses[target.row.Ticket]
			exact := passedRowMatchesUse(target.row, use) &&
				materialUseAtFiling(s, filed.Step, row.Ticket, target.reviewStep, use)
			item.ExactCurrentFiledUse = &exact
		}
		result = append(result, item)
	}
	return result
}
