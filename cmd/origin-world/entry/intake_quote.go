package entry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const (
	quoteIDPrefix    = "kquote-v1-"
	citeStepPrefix   = "Volume citation v1: step "
	citeDigestPrefix = " record; prefix "
)

var quoteIDShape = regexp.MustCompile("^" + quoteIDPrefix + "[a-f0-9]{48}$")

type intakeQuote struct {
	from    originSelection
	ref     oh.Ref
	version int
}

func quoteInput() problem {
	return problem{"intake-input", "Confirm the cited reference from the local handoff verbatim; do not send the body separately.", "Refresh the page and preview the full text and citation from the exact handoff."}
}

func decodeIntakeQuote(fields map[string]json.RawMessage, rawQuote, from json.RawMessage) (*intakeQuote, error) {
	var quote intakeQuote
	version := fields["citeVersion"]
	if len(fields) != 4 && (len(fields) != 5 || version == nil) ||
		version != nil && json.Unmarshal(version, &quote.version) != nil ||
		fields["material"] != nil || len(from) > maxOriginJSON || len(residenceObject(from)) != 4 ||
		strict(from, &quote.from) != nil || !quote.from.valid() || quote.from.Task == "" ||
		residenceName(quote.from.Task) != quote.from.Task || json.Unmarshal(rawQuote, &quote.ref) != nil ||
		!residenceRef(string(quote.ref)) {
		return nil, quoteInput()
	}
	return &quote, nil
}

func (q intakeQuote) selection() submissionSelection {
	return submissionSelection{task: q.from.Task, step: q.from.Step, recordRef: q.from.Ref, bodyRef: q.ref, ordinary: true}
}

func quoteID(words string, source, body oh.Ref) string {
	digest := oh.BytesDigest([]byte("origin-kquote-v1\n" + string(source) + "\n" + string(body) + "\n" + words))
	return quoteIDPrefix + string(digest[:48])
}

func citeLine(snapshot oh.Snapshot, step int) string {
	prefix := snapshot.PrefixDigest(step)
	if prefix == "" {
		return ""
	}
	return citeStepPrefix + strconv.Itoa(step) + citeDigestPrefix + prefix + "."
}

func finalCitationLine(words string) string {
	end := strings.LastIndexByte(words, '\n')
	if end < 0 || strings.TrimSpace(words[:end]) == "" {
		return ""
	}
	return words[end+1:]
}

func quoteTicket(row oh.Row, submission *oh.Submission) bool {
	return submission != nil && row.Status == oh.Pending && row.Ticket != "" && row.Submission != nil &&
		row.Submission.CheckInput == submission.CheckInput
}

func quoteStillPending(snapshot oh.Snapshot, source verifiedSubmission) bool {
	current, found := snapshot.RowAt(len(snapshot.Log), source.record.Entry.Task)
	return found && quoteTicket(source.row, source.record.Entry.Submission) &&
		quoteTicket(current, source.record.Entry.Submission) && current.Ticket == source.row.Ticket
}

func quoteStale() problem {
	return problem{"intake-quote-stale", "This handoff is no longer the pending original for the selected local question, or its origin cannot be verified; no question was added.", "Refresh the local residence, verify the question and handoff, and then decide."}
}

// citedOrigin checks the immutable record and ticket shared by both directions.
// The caller also checks the body hash using the checked historical manifest.
func (r Residences) citedOrigin(snapshot oh.Snapshot, record oh.Record, question *oh.Question) (intakeQuote, string, bool) {
	if !quoteIDShape.MatchString(record.Entry.Task) || question.MaterialChecker != "" ||
		len(question.Needs) != 0 || len(question.Check) != 2 || !r.uniqueLocalResidence(r.local.ID) {
		return intakeQuote{}, "", false
	}
	line := finalCitationLine(question.Words)
	digits, _, ok := strings.Cut(strings.TrimPrefix(line, citeStepPrefix), citeDigestPrefix)
	step, err := strconv.Atoi(digits)
	if !ok || err != nil || step < 1 || step >= record.Step || step > len(snapshot.Log) || line != citeLine(snapshot, step) {
		return intakeQuote{}, "", false
	}
	source := snapshot.Log[step-1]
	if source.Step != step || source.Rejection != "" || record.Entry.Task != quoteID(question.Words, source.Ref, question.Material) {
		return intakeQuote{}, "", false
	}
	row, found := snapshot.RowAt(step, source.Entry.Task)
	if !found || !resident.OnlyMaterial(row.Question) || row.Question.Material == "" ||
		row.Question.MaterialChecker != "" || !quoteTicket(row, source.Entry.Submission) {
		return intakeQuote{}, "", false
	}
	// A citation may still be read after a verdict, but the actual ticket
	// had to be pending immediately before the child entered the ledger.
	beforeChild, found := snapshot.RowAt(record.Step-1, source.Entry.Task)
	if !found || !quoteTicket(beforeChild, source.Entry.Submission) || beforeChild.Ticket != row.Ticket {
		return intakeQuote{}, "", false
	}
	from := originSelection{originPosition: originPosition{ID: r.local.ID, Step: step, Ref: source.Ref},
		Task: residenceTask(source.Entry.Task)}
	return intakeQuote{from: from, ref: question.Material, version: 1}, line, true
}

func (r Residences) fileQuote(ctx context.Context, input intakeRequest) (Row, error) {
	quote := *input.quote
	line := finalCitationLine(input.words)
	if quote.version != 1 || line == "" || input.id != quoteID(input.words, quote.from.Ref, quote.ref) {
		return nil, quoteInput()
	}
	if !r.uniqueLocalResidence(quote.from.ID) {
		return nil, quoteStale()
	}
	l := r.local
	l.mu.Lock()
	defer l.mu.Unlock()
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil {
		return nil, err
	}
	source, status, err := l.boundSubmission(ctx, snapshot, quote.selection())
	if err != nil {
		if status == http.StatusNotFound {
			return nil, quoteStale()
		}
		if status == http.StatusForbidden {
			return nil, problem{"intake-private", "This body falls outside the local display boundary; nothing was written.", "Verify the original safely on this device."}
		}
		return nil, err
	}
	if line != citeLine(snapshot, source.record.Step) {
		return nil, quoteStale()
	}
	input.material = []byte(source.body)
	if existing, found, err := l.intakeResult(snapshot, input); found {
		if err != nil {
			return nil, err
		}
		return r.confirmQuote(snapshot, existing, quote, line)
	}
	if !quoteStillPending(snapshot, source) {
		return nil, quoteStale()
	}
	updated, err := resident.FileMaterialAt(ctx, l.dir, input.id, input.words, input.material, snapshot)
	if err != nil {
		// Another writer may have just filed the very same confirmed text.
		// Read the current head once; do not append again or change source.
		if current, _, _, readErr := l.openLocal(ctx); readErr == nil {
			if row, found, matchErr := l.intakeResult(current, input); found {
				if matchErr != nil {
					return nil, matchErr
				}
				return r.confirmQuote(current, row, quote, line)
			}
			if errors.Is(err, resident.ErrFileMaterialStale) {
				return nil, quoteStale()
			}
		}
		return nil, problem{"intake-not-filed", "Could not confirm that this citation was added to the volume.", "Refresh and check the local residence first; do not resubmit directly."}
	}
	row, found, err := l.intakeResult(updated, input)
	if err != nil || !found {
		return nil, invalidResidence()
	}
	return quoteFiled(row, quote.ref, line, "saved"), nil
}

func (r Residences) confirmQuote(snapshot oh.Snapshot, row Row, quote intakeQuote, line string) (Row, error) {
	record := snapshot.Log[row["step"].(int)-1]
	found, recordedLine, ok := r.citedOrigin(snapshot, record, record.Entry.Question)
	if !ok || found != quote || recordedLine != line {
		return nil, quoteStale()
	}
	return quoteFiled(row, quote.ref, line, "same"), nil
}

func quoteFiled(row Row, ref oh.Ref, line, state string) Row {
	row["quoteRef"] = ref
	row["citeLine"] = line
	row["citationState"] = state
	return row
}

func (r Residences) quotedOrigin(ctx context.Context, snapshot oh.Snapshot, question *oh.Question, bookmark originBookmark) (originSelection, bool) {
	if !r.uniqueLocalResidence(bookmark.ID) || question.Material != bookmark.QuoteRef {
		return originSelection{}, false
	}
	source, ok := originRecord(snapshot, bookmark.originPosition)
	if !ok || originTaskKey(source.Entry.Task) != bookmark.TaskKey {
		return originSelection{}, false
	}
	from := originSelection{originPosition: bookmark.originPosition, Task: residenceTask(source.Entry.Task)}
	quote := intakeQuote{from: from, ref: bookmark.QuoteRef}
	_, _, err := r.local.boundSubmission(ctx, snapshot, quote.selection())
	return from, err == nil
}
