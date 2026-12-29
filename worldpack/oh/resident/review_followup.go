package resident

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	reviewQuestionKind      = "oh-review-question/v1"
	reviewFollowupBodyLimit = 4096
	ReviewFollowupBoundary  = "The original ticket stays unchanged. The status applies only to the clarification question: pending means it awaits review; failed means it did not pass. Attributions are self-reported in the ledger, not identity verification. If the body is truncated, its fingerprint still covers the complete body."
)

// ReviewFollowup is a direct question about an exact line of the selected
// verdict. The outer ticket and hash identify the quoted submission, not the answer.
type ReviewFollowup struct {
	Task          string        `json:"task"`
	ReviewRef     oh.Ref        `json:"reviewRef"`
	SubmissionRef oh.Ref        `json:"submissionRef"`
	BodySha256    oh.Ref        `json:"bodySha256"`
	Quote         string        `json:"quote"`
	Status        oh.Status     `json:"status"`
	Answer        *ReviewAnswer `json:"answer,omitempty"`
}

type ReviewAnswer struct {
	SubmissionRef oh.Ref   `json:"submissionRef"`
	BodySha256    oh.Ref   `json:"bodySha256"`
	Body          string   `json:"body"`
	BodyTruncated bool     `json:"bodyTruncated,omitempty"`
	By            oh.Actor `json:"by"`
}

// ReviewFollowups reads later ordinary material questions with the selected
// Detail's ticket as their only dependency. target must come from Detail on s.
// The absence of a verifiable optional attachment must not hide the target.
func (a Archive) ReviewFollowups(ctx context.Context, s oh.Snapshot, target Detail) ([]ReviewFollowup, error) {
	row := target.Task
	if row.Question.Material == "" || row.Submission == nil || target.Submission == nil {
		return nil, nil
	}
	review := currentReviewRecord(s, target)
	if review.Ref == "" {
		return nil, nil
	}
	use := oh.Use{Task: row.Task, Submission: row.Ticket,
		Tree: row.Submission.Tree, CheckInput: row.Submission.CheckInput}
	var out []ReviewFollowup
	for _, record := range s.Log[review.Step:] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		q := record.Entry.Question
		if record.Rejection != "" || q == nil || q.Material == "" || q.MaterialChecker != "" ||
			!IsQuestion(*q) || len(q.Check) != 2 || len(q.Needs) != 1 || q.Needs[0] != row.Task {
			continue
		}
		raw, err := a.Raw(ctx, q.Material)
		if err != nil {
			continue
		}
		fields := reviewQuestionFields(string(raw))
		quote := fields["quote"]
		if fields["task"] != row.Task || fields["reviewRef"] != string(review.Ref) ||
			fields["submissionRef"] != string(row.Ticket) || fields["bodySha256"] != string(target.Submission.Body) ||
			!uniqueReviewQuote(review.Entry.Verification.Reason, quote) {
			continue
		}
		current, ok := s.RowAt(len(s.Log), record.Entry.Task)
		if !ok {
			continue
		}
		detail, err := a.Detail(ctx, s, current)
		if err != nil {
			continue
		}
		followup := ReviewFollowup{Task: current.Task, ReviewRef: review.Ref, SubmissionRef: row.Ticket,
			BodySha256: target.Submission.Body, Quote: quote, Status: current.Status}
		if current.Submission != nil {
			// Detail verifies the stored submission against the admitted
			// record's Uses. A newer claim's packet is not this answer.
			if detail.Submission == nil || len(detail.Submission.Upstream) != 1 || detail.Submission.Upstream[0] != use {
				continue
			}
			body, truncated := reviewAnswerBody(detail.Body)
			followup.Answer = &ReviewAnswer{SubmissionRef: current.Ticket, BodySha256: detail.Submission.Body,
				Body: body, BodyTruncated: truncated, By: current.Submission.By}
		}
		out = append(out, followup)
	}
	return out, ctx.Err()
}

func currentReviewRecord(s oh.Snapshot, target Detail) oh.Record {
	for i := len(s.Log) - 1; i >= 0; i-- {
		record := s.Log[i]
		v := record.Entry.Verification
		if record.Rejection != "" || record.Entry.Task != target.Task.Task || v == nil ||
			v.Submission != target.Task.Ticket || v.After == nil {
			continue
		}
		if target.Native != nil && target.Native.ReceiptRef == record.Ref ||
			target.Receipt != nil && target.ReceiptRef == v.After.Predicate.Output {
			return record
		}
	}
	return oh.Record{}
}

func reviewQuestionFields(raw string) map[string]string {
	if !JSONObject([]byte(raw)) {
		return nil
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	if _, err := decoder.Token(); err != nil {
		return nil
	}
	fields := make(map[string]string, 6)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil
		}
		name, ok := key.(string)
		if !ok {
			return nil
		}
		switch name {
		case "kind", "task", "reviewRef", "submissionRef", "bodySha256", "quote":
		default:
			return nil
		}
		if _, repeated := fields[name]; repeated {
			return nil
		}
		var value string
		if err := decoder.Decode(&value); err != nil || strings.TrimSpace(value) == "" {
			return nil
		}
		fields[name] = value
	}
	if len(fields) != 6 || fields["kind"] != reviewQuestionKind {
		return nil
	}
	return fields
}

func uniqueReviewQuote(reason, quote string) bool {
	if quote == "" {
		return false
	}
	start := strings.Index(reason, quote)
	// Check overlaps too: "ana" occurs twice in "banana".
	return start >= 0 && !strings.Contains(reason[start+1:], quote)
}

func reviewAnswerBody(body string) (string, bool) {
	if len(body) <= reviewFollowupBodyLimit {
		return body, false
	}
	end := reviewFollowupBodyLimit
	for !utf8.RuneStart(body[end]) {
		end--
	}
	return body[:end], true
}
