package entry

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var (
	submissionPath     = regexp.MustCompile(`(?i)(?:[a-z]:[\\/]|\\\\|file:|(?:^|[^\p{L}\p{N}_.])~?/[\p{L}\p{N}_.~/])`)
	submissionShell    = regexp.MustCompile(`(?im)(?:\$[({]|(?:^|[\s("'“‘])(?:--[a-z0-9_]|-[a-z_])|(?:^|\s)(?:\|\|?|&&)\s|(?:^|[;` + "`" + `])[ \t]*(?:cd|ls|dir|cat|type|echo|rm|del|copy|mv|start|set|export|source|get-item|invoke-expression|invoke-webrequest)[ \t]+\S)`)
	submissionRedirect = regexp.MustCompile(`(?:^|\s)([<>]{1,2})\s`)
	submissionNumber   = regexp.MustCompile(`^\p{Han}*[+\-−]?(?:\p{Nd}+(?:\.\p{Nd}+)?|\.\p{Nd}+)(?:[eE][+\-−]?\p{Nd}+)?(?:[°℃℉%][CF]?)?\p{Han}*$`)
	submissionVariable = regexp.MustCompile(`^(?:\p{Han}+|\p{Han}*[A-Za-z\p{Greek}]\p{Nd}*\p{Han}*)$`)
)

type submissionSelection struct {
	task      string
	step      int
	recordRef oh.Ref
	bodyRef   oh.Ref
	ordinary  bool
}

type verifiedSubmission struct {
	record oh.Record
	row    oh.Row
	body   string
}

func (r Residences) readSubmissionMaterial(ctx context.Context, rawQuery string) (Row, int, error) {
	id, selection, err := parseSubmissionSelection(rawQuery)
	if err != nil {
		return nil, http.StatusBadRequest, err
	}
	if !r.uniqueLocalResidence(id) {
		return nil, http.StatusNotFound, missingSubmissionMaterial()
	}
	return r.local.submissionMaterial(ctx, selection)
}

func parseSubmissionSelection(rawQuery string) (string, submissionSelection, error) {
	if len(rawQuery) > 1024 {
		return "", submissionSelection{}, bad("Select a specific submission record from the local resident's home")
	}
	query, err := url.ParseQuery(rawQuery)
	id, task := query.Get("id"), query.Get("task")
	stepText, recordRef, bodyRef := query.Get("step"), query.Get("recordRef"), query.Get("ref")
	step, stepErr := strconv.Atoi(stepText)
	if err != nil || len(query) != 5 || len(query["id"]) != 1 || len(query["task"]) != 1 || len(query["step"]) != 1 ||
		len(query["recordRef"]) != 1 || len(query["ref"]) != 1 || !residenceRef(id) || task == "" || residenceName(task) != task ||
		stepErr != nil || step < 1 || strconv.Itoa(step) != stepText || !residenceRef(recordRef) || !residenceRef(bodyRef) {
		return "", submissionSelection{}, bad("Provide the local resident's home ID, question ID, submission step, and both record fingerprints")
	}
	return id, submissionSelection{task: task, step: step, recordRef: oh.Ref(recordRef), bodyRef: oh.Ref(bodyRef)}, nil
}

func (r Residences) uniqueLocalResidence(id string) bool {
	if r.local == nil || id != r.local.ID {
		return false
	}
	for _, mount := range r.mounts {
		if id == mount.ID {
			return false
		}
	}
	return true
}

func missingSubmissionMaterial() problem {
	return problem{"submission-material-missing", "The local submission content does not match the selected question or record.", "Select the submission to check again from the local resident's home."}
}

func (l *localResidence) submissionMaterial(ctx context.Context, selection submissionSelection) (Row, int, error) {
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	return l.submissionMaterialAt(ctx, snapshot, selection, true)
}

func (l *localResidence) submissionMaterialAt(ctx context.Context, snapshot oh.Snapshot, selection submissionSelection, includeCitation bool) (Row, int, error) {
	verified, status, err := l.boundSubmission(ctx, snapshot, selection)
	if err != nil {
		return nil, status, err
	}
	row := Row{"v": 1, "ok": true, "type": "submission-material", "id": l.ID, "task": selection.task,
		"step": verified.record.Step, "recordRef": verified.record.Ref, "ref": selection.bodyRef, "body": verified.body}
	if includeCitation && verified.row.Question.MaterialChecker == "" && quoteStillPending(snapshot, verified) {
		if line := citeLine(snapshot, verified.record.Step); line != "" {
			row["citeLine"] = line
		}
	}
	return row, http.StatusOK, nil
}

func (l *localResidence) boundSubmission(ctx context.Context, snapshot oh.Snapshot, selection submissionSelection) (verifiedSubmission, int, error) {
	verified, status, err := l.checkedSubmission(ctx, snapshot, selection)
	if err != nil {
		return verified, status, err
	}
	if !safeSubmissionBody(verified.body) {
		return verifiedSubmission{}, http.StatusForbidden, problem{"submission-material-private", "The submission may contain local paths, commands, access credentials, or non-text content and will not be displayed on the page.", "Check the original material safely on this machine."}
	}
	return verified, status, nil
}

// checkedSubmission identifies historical materials; only boundSubmission
// may release the body to a caller that will display it.
func (l *localResidence) checkedSubmission(ctx context.Context, snapshot oh.Snapshot, selection submissionSelection) (verifiedSubmission, int, error) {
	if selection.step < 1 || selection.step > len(snapshot.Log) {
		return verifiedSubmission{}, http.StatusNotFound, missingSubmissionMaterial()
	}
	record := snapshot.Log[selection.step-1]
	if record.Step != selection.step || record.Ref != selection.recordRef || record.Rejection != "" || record.Entry.Submission == nil ||
		residenceTask(record.Entry.Task) != selection.task {
		return verifiedSubmission{}, http.StatusNotFound, missingSubmissionMaterial()
	}
	row, found := snapshot.RowAt(selection.step, record.Entry.Task)
	if !found || row.Question.Material == "" || !resident.OnlyMaterial(row.Question) || selection.ordinary && row.Question.MaterialChecker != "" {
		return verifiedSubmission{}, http.StatusNotFound, missingSubmissionMaterial()
	}
	archive, err := resident.Open(l.dir)
	if err != nil {
		return verifiedSubmission{}, http.StatusUnprocessableEntity, invalidResidence()
	}
	detail, err := archive.DetailAt(ctx, snapshot, row, record.Step)
	if err != nil || detail.Submission == nil {
		return verifiedSubmission{}, http.StatusUnprocessableEntity, invalidResidence()
	}
	if detail.Submission.Body != selection.bodyRef {
		return verifiedSubmission{}, http.StatusNotFound, missingSubmissionMaterial()
	}
	if oh.BytesDigest([]byte(detail.Body)) != selection.bodyRef {
		return verifiedSubmission{}, http.StatusUnprocessableEntity, invalidResidence()
	}

	return verifiedSubmission{record: record, row: row, body: detail.Body}, http.StatusOK, nil
}

func safeSubmissionBody(body string) bool {
	if !utf8.ValidString(body) || containsIntakeCredential(body) || submissionPath.MatchString(body) ||
		commandProse.MatchString(body) || commandShape.MatchString(body) || submissionShell.MatchString(body) || submissionHasRedirect(body) {
		return false
	}
	for _, r := range body {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

func submissionHasRedirect(body string) bool {
	// A spaced angle operator needs two recognizable operands, at least one
	// numeric, to count as a comparison. Check each operator independently;
	// an equation elsewhere does not make a redirect safe.
	for offset := 0; offset < len(body); {
		match := submissionRedirect.FindStringSubmatchIndex(body[offset:])
		if match == nil {
			break
		}
		start, end := offset+match[2], offset+match[3]
		if end-start != 1 {
			return true
		}

		left := strings.TrimRight(body[:start], " \t")
		if i := strings.LastIndexFunc(left, submissionOperandBoundary); i >= 0 {
			_, width := utf8.DecodeRuneInString(left[i:])
			operandStart := i + width
			// An extra ASCII word can make the apparent operand a program
			// argument instead, even if both sides of the operator are numeric.
			prev, _ := utf8.DecodeLastRuneInString(strings.TrimRight(left[:operandStart], " \t"))
			if prev < utf8.RuneSelf && (unicode.IsLetter(prev) || unicode.IsDigit(prev) || prev == '_') {
				return true
			}
			left = left[operandStart:]
		}
		right := strings.TrimLeft(body[end:], " \t")
		if i := strings.IndexFunc(right, submissionOperandBoundary); i >= 0 {
			right = right[:i]
		}
		right = strings.TrimSuffix(right, ".")

		leftNumber, rightNumber := submissionNumber.MatchString(left), submissionNumber.MatchString(right)
		comparison := leftNumber && (rightNumber || submissionVariable.MatchString(right)) ||
			rightNumber && submissionVariable.MatchString(left)
		if !comparison {
			return true
		}
		offset = end
	}
	return false
}

func submissionOperandBoundary(r rune) bool {
	return unicode.IsSpace(r) || strings.ContainsRune("()[]{}<>≤≥,;:=!?（）【】，。；：、！？", r)
}
