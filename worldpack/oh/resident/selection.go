package resident

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
)

// ClaimChoice is a compact suggestion, not a credential or reservation.
// The final ledger append still needs its live-head CAS.
type ClaimChoice struct {
	Task           string `json:"task"`
	Hint           string `json:"hint"`
	Ticket         string `json:"ticket"`
	OriginalSHA256 oh.Ref `json:"originalSha256,omitempty"`
}

// ClaimChoices lists compact suggestions in the ledger's task order, without original fingerprints.
func ClaimChoices(s oh.Snapshot, by oh.Actor) []ClaimChoice {
	return claimChoices(s, by, "", false)
}

// ClaimChoicesForOriginal includes full material fingerprints and, when original
// is not empty, only matching choices. An empty original preserves the unconditioned tickets.
func ClaimChoicesForOriginal(s oh.Snapshot, by oh.Actor, original oh.Ref) []ClaimChoice {
	return claimChoices(s, by, original, true)
}

func claimChoices(s oh.Snapshot, by oh.Actor, original oh.Ref, includeOriginal bool) []ClaimChoice {
	choices := []ClaimChoice{}
	rows, _, err := claimSelectionRows(s, by)
	head := len(s.Log)
	anchor := s.SelectionAnchor(head)
	if err != nil || anchor == "" {
		return choices
	}
	questions := make(map[string]int, len(rows))
	for _, record := range s.Log {
		if record.Rejection == "" && record.Entry.Question != nil {
			questions[record.Entry.Task] = record.Step
		}
	}
	for _, row := range rows {
		if original != "" && row.Question.Material != original {
			continue
		}
		question := questions[row.Task]
		if question != 0 && IsQuestion(row.Question) && s.ClaimRefusal(row.Task, by) == "" {
			choice := ClaimChoice{Task: row.Task, Hint: ClaimHint(row.Question.Words),
				Ticket: claimChoiceTicket(anchor, by, head, question, original)}
			if includeOriginal {
				choice.OriginalSHA256 = row.Question.Material
			}
			choices = append(choices, choice)
		}
	}
	return choices
}

// ResolveClaimChoice revalidates only the selected target on a newer trusted
// snapshot. It neither opens the archive nor appoints a different task.
func ResolveClaimChoice(s oh.Snapshot, by oh.Actor, ticket string) (oh.Row, error) {
	return ResolveClaimChoiceForOriginal(s, by, ticket, "")
}

// ResolveClaimChoiceForOriginal requires the same expectation used to issue
// the ticket, and checks it against the current original before returning a row.
func ResolveClaimChoiceForOriginal(s oh.Snapshot, by oh.Actor, ticket string, original oh.Ref) (oh.Row, error) {
	var empty oh.Row
	if len(ticket) > 96 {
		return empty, errors.New("Invalid selection ticket format")
	}
	parts := strings.Split(ticket, ".")
	if len(parts) != 4 || parts[0] != "pick1" {
		return empty, errors.New("Invalid selection ticket format")
	}
	head, headErr := strconv.Atoi(parts[1])
	question, questionErr := strconv.Atoi(parts[2])
	if headErr != nil || questionErr != nil || question < 1 || question > head || head > len(s.Log) {
		return empty, errors.New("The ledger or question step in the selection ticket is invalid")
	}
	anchor := s.SelectionAnchor(head)
	if anchor == "" || ticket != claimChoiceTicket(anchor, by, head, question, original) {
		if original == "" {
			return empty, errors.New("The selection ticket does not match this ledger's history or the current seat identity")
		}
		return empty, errors.New("The selection ticket does not match this ledger's history, the seat, or the original constraint")
	}
	record := s.Log[question-1]
	if record.Step != question || record.Rejection != "" || record.Entry.Question == nil {
		return empty, errors.New("The selection ticket does not point to a registered original question")
	}
	rows, releaseStep, err := claimSelectionRows(s, by)
	if err != nil {
		return empty, err
	}
	if releaseStep > head {
		return empty, errors.New("The selection ticket predates the volume release")
	}
	byTask := make(map[string]oh.Row, len(rows))
	for _, row := range rows {
		byTask[row.Task] = row
	}
	target := byTask[record.Entry.Task]
	if !IsQuestion(target.Question) || target.Question.Material == "" {
		return empty, errors.New("The selected original question is not a resident material question")
	}
	if original != "" && target.Question.Material != original {
		return empty, errors.New("The original material for the selected question does not match the expected SHA-256 digest")
	}
	if claimSelectionChanged(s.Log[head:], byTask, target.Task) {
		return empty, errors.New("The selected question or its prerequisite changed; review it before selecting again")
	}
	if why := s.ClaimRefusal(target.Task, by); why != "" {
		return empty, fmt.Errorf("The selected original question cannot currently be claimed: %s", why)
	}
	return target, nil
}

func claimSelectionRows(s oh.Snapshot, by oh.Actor) ([]oh.Row, int, error) {
	if s.HistoricalRefusal() != "" || strings.TrimSpace(by.Name) == "" || strings.TrimSpace(by.Family) == "" {
		return nil, 0, errors.New("The ledger history is unavailable, or the seat name or family is missing")
	}
	rows := s.Rows()
	who := claimActor(by)
	for _, row := range rows {
		if row.Question.Material == "" {
			return nil, 0, errors.New("Selection tickets are only for standalone material volumes")
		}
		if row.Claim != nil && claimActor(row.Claim.By) == who {
			return nil, 0, errors.New("You already have a claim with no submission; reopen the handoff first")
		}
	}
	if _, step, ok := materialRelease(s); ok {
		return rows, step, nil
	}
	return nil, 0, errors.New("Missing zero-dollar release authorization")
}

func claimSelectionChanged(later []oh.Record, rows map[string]oh.Row, task string) bool {
	watched := make(map[string]bool)
	queue := []string{task}
	for len(queue) != 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if !watched[id] {
			watched[id] = true
			queue = append(queue, rows[id].Question.Needs...)
		}
	}
	for _, record := range later {
		if record.Rejection != "" {
			continue
		}
		if watched[record.Entry.Task] {
			return true
		}
		for _, expired := range record.Expired {
			if watched[expired] {
				return true
			}
		}
	}
	return false
}

func claimActor(by oh.Actor) oh.Actor {
	return oh.Actor{Name: strings.ToLower(strings.TrimSpace(by.Name)), Family: strings.ToLower(strings.TrimSpace(by.Family))}
}

func claimChoiceTicket(anchor oh.Ref, by oh.Actor, head, question int, original oh.Ref) string {
	seal := oh.Digest(struct {
		Anchor         oh.Ref
		By             oh.Actor
		Head, Question int
		Original       oh.Ref `json:",omitempty"`
	}{anchor, claimActor(by), head, question, original})
	return fmt.Sprintf("pick1.%d.%d.%s", head, question, seal)
}

// ClaimHint keeps short single-line wording and clips longer previews.
func ClaimHint(words string) string {
	const maxRunes = 48
	count := 0
	for i, char := range words {
		if count == maxRunes || char == '\r' || char == '\n' {
			return strings.TrimSpace(words[:i]) + "…"
		}
		count++
	}
	return words
}
