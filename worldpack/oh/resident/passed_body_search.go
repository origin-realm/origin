package resident

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type PassedBodySearch struct {
	Eligible int
	Searched int
	Matches  []PassedBodyMatch
}

type PassedBodyMatch struct {
	Task       string `json:"task"`
	Submission oh.Ref `json:"submission"`
	Body       oh.Ref `json:"bodySha256"` // the original stored answer object, including any appendix
	ReviewStep int    `json:"reviewStep"`
	ReviewRef  oh.Ref `json:"reviewRef"`
}

type passedBodyRecords struct {
	row           oh.Row
	filed, review int
}

func ValidPassedBodyQuery(needle string) bool {
	return len(needle) <= maxMaterial && utf8.ValidString(needle) && strings.TrimSpace(needle) != ""
}

// FindPassedBodyText requires existing permission to query all currently passed
// answers in the selected standalone volume. It opens only each selected
// manifest and its bound body. It does not re-audit other archive objects.
func (a Archive) FindPassedBodyText(ctx context.Context, s oh.Snapshot, needle string) (PassedBodySearch, error) {
	var result PassedBodySearch
	if _, continued := s.Continuation(); continued || s.HistoricalRefusal() != "" || !ValidPassedBodyQuery(needle) {
		return result, errors.New("Could not verify a search of this ledger's current passing answers; no leads were returned")
	}
	current := make(map[string]*passedBodyRecords)
	for _, row := range s.Rows() {
		if !ordinaryMaterialQuestion(row.Question) {
			return result, errors.New("Only current passing answers in a standalone ordinary material ledger can be searched")
		}
		if row.Status == oh.Passed {
			current[row.Task] = &passedBodyRecords{row: row}
		}
	}
	result.Eligible = len(current)
	if len(current) == 0 || a.objects == nil {
		return result, ctx.Err()
	}
	for _, record := range s.Log {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		entry := record.Entry
		selected := current[entry.Task]
		if selected == nil || record.Rejection != "" {
			continue
		}
		if entry.Submission != nil && selected.row.Submission != nil && *entry.Submission == *selected.row.Submission {
			then, ok := s.RowAt(record.Step, entry.Task)
			if ok && then.Ticket == selected.row.Ticket {
				selected.filed = record.Step
			}
		}
		// Preserve the latest admitted decision on this exact ticket.
		if entry.Verification != nil && entry.Verification.Submission == selected.row.Ticket {
			selected.review = record.Step
		}
	}
	for _, selected := range current {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		ref, text, ok := a.passedBodyText(ctx, s, *selected)
		if !ok {
			continue
		}
		result.Searched++
		if strings.Contains(text, needle) {
			result.Matches = append(result.Matches, PassedBodyMatch{
				Task: selected.row.Task, Submission: selected.row.Ticket, Body: ref,
				ReviewStep: selected.review, ReviewRef: s.Log[selected.review-1].Ref,
			})
		}
	}
	sort.Slice(result.Matches, func(i, j int) bool { return result.Matches[i].ReviewStep < result.Matches[j].ReviewStep })
	return result, ctx.Err()
}

func (a Archive) passedBodyText(ctx context.Context, s oh.Snapshot, selected passedBodyRecords) (oh.Ref, string, bool) {
	row := selected.row
	input := row.Submission
	if input == nil || selected.filed < 1 || selected.review <= selected.filed || !rules.ValidRef(row.Ticket) {
		return "", "", false
	}
	ticket, current, err := ProjectHistorySubmission(s, selected.filed)
	if err != nil || !ticket.SameSubmission || ticket.Submission != row.Ticket || current.Status != oh.Passed {
		return "", "", false
	}
	review, reviewed, err := ProjectHistoryReview(s, selected.review)
	if err != nil || !review.Approved || review.Status != oh.Passed || !rules.ValidRef(review.Ref) || reviewed.Ticket != row.Ticket ||
		reviewed.Task != row.Task || reviewed.Reviewer != row.Reviewer {
		return "", "", false
	}

	original := row.Question.Material
	if len(row.Question.Check) != 2 || original != oh.Ref(row.Question.Check[1]) ||
		!rules.ValidRef(original) || input.Scope != original || !rules.ValidRef(input.CheckInput) || !ordinaryMaterialQuestion(row.Question) {
		return "", "", false
	}
	var material Submission
	record := s.Log[selected.filed-1]
	if a.decode(ctx, input.CheckInput, &material) != nil || material.Original != original ||
		material.Packet != "" || !rules.ValidRef(material.Body) || !slices.Equal(material.Upstream, record.Uses) {
		return "", "", false
	}
	full, err := a.submissionBody(ctx, material.Body)
	if err != nil {
		return "", "", false
	}
	answer, ok := portableAnswer(full)
	return material.Body, answer, ok
}
