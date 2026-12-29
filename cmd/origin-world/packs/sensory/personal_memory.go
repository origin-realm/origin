package sensory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	rules "github.com/origin-realm/origin/worldpack/sensory"
)

// PersonalMemory is a view of one delivery stream, not a ledger or a history ID.
// The caller supplies the last choice only after its same-turn receipt arrived.
type PersonalMemory struct {
	cards []rules.SeatView
}

func (m *PersonalMemory) AcceptQuestion(raw []byte, lastChoice string) error {
	var card rules.SeatView
	if json.Unmarshal(raw, &card) != nil || card.Step < 1 || card.Step > rules.MomentBudget || len(card.Choices) == 0 {
		return fmt.Errorf("Cannot recognize this as an authentic question for this sensory-seat run")
	}
	canonical, err := json.Marshal(card)
	if err != nil || !bytes.Equal(raw, canonical) {
		return fmt.Errorf("The authentic question is not in the native public-question format")
	}
	if len(m.cards) != 0 {
		prior := m.cards[len(m.cards)-1]
		last := card.PreviousAction
		if card.Step != prior.Step+1 || last == nil || last.Step != prior.Step || last.Choice != lastChoice ||
			last.Sensed != prior.Observation || (last.Outcome != "granted" && last.Outcome != "denied") {
			return fmt.Errorf("The next question does not follow the previous turn in this run; do not infer a denial")
		}
	}
	m.cards = append(m.cards, card)
	return nil
}

func (m *PersonalMemory) Offers(choice string) bool {
	if len(m.cards) != 0 {
		for _, offer := range m.cards[len(m.cards)-1].Choices {
			if choice == offer.ID {
				return true
			}
		}
	}
	return false
}

type personalFootprint struct {
	action        rules.SeatExperience
	before, after int
}

// positions starts in an arbitrary direction; only differences relative to the
// selected card's own heading are shown. The first card's pre-session action is ignored.
func (m *PersonalMemory) positions() ([]int, []int) {
	positions := make([]int, len(m.cards))
	headings := make([]int, len(m.cards))
	headings[0] = 1
	for i := 1; i < len(m.cards); i++ {
		positions[i], headings[i] = positions[i-1], headings[i-1]
		action := m.cards[i].PreviousAction
		if action.Outcome != "granted" {
			continue
		}
		switch action.Choice {
		case rules.ChoiceRun:
			positions[i] += headings[i]
		case rules.ChoiceTumble:
			headings[i] = -headings[i]
		}
	}
	return positions, headings
}

func (m *PersonalMemory) Report(anchor int) (string, error) {
	if len(m.cards) == 0 {
		return "", fmt.Errorf("The first authentic question in this run has not been seen yet")
	}
	first, end := m.cards[0].Step, m.cards[len(m.cards)-1].Step
	if anchor == 0 {
		anchor = end
	}
	if anchor < first || anchor > end {
		return "", fmt.Errorf("Can only review questions %d–%d actually received in this run", first, end)
	}
	pivot := anchor - first
	positions, headings := m.positions()
	var marks []personalFootprint
	for i := 1; i < len(m.cards); i++ {
		marks = append(marks, personalFootprint{
			action: *m.cards[i].PreviousAction,
			before: (positions[i-1] - positions[pivot]) * headings[pivot],
			after:  (positions[i] - positions[pivot]) * headings[pivot],
		})
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Only for this connection, using the location and heading at question %d as the reference (not the ledger head). Does not authenticate people or history.\n", anchor)
	fmt.Fprintf(&out, "What was known at the time (through question %d):\n", anchor)
	writePersonalFootprints(&out, marks[:pivot], false)
	if anchor < end {
		fmt.Fprintf(&out, "Hindsight increment (after question %d through question %d; not backfilled into the earlier view):\n", anchor, end)
		writePersonalFootprints(&out, marks[pivot:], true)
	}
	fmt.Fprintln(&out, "A nonzero value is a net relative step difference; it does not prove a different location. Past grants and denials do not guarantee the same result on replay.")
	fmt.Fprintf(&out, "Through question %d, feed at the location of question %d (only totals verified in this run): %s.\n", end, anchor, personalFeedSummary(marks, anchor))
	return out.String(), nil
}

func writePersonalFootprints(out *strings.Builder, marks []personalFootprint, later bool) {
	if len(marks) == 0 {
		fmt.Fprintln(out, "There are no verified footprints in this segment.")
	}
	for _, mark := range marks {
		action := mark.action
		learned := ""
		if later {
			learned = fmt.Sprintf(" (learned only at question %d)", action.Step+1)
		}
		site := personalOffset(mark.before)
		if mark.before != mark.after {
			site += " → " + personalOffset(mark.after)
		}
		outcome := "denied"
		if action.Outcome == "granted" {
			outcome = "granted"
		}
		fmt.Fprintf(out, "Turn %d%s | %s | signal=%d vigor=%d | %s %s\n", action.Step, learned,
			site, action.Sensed.Signal, action.Sensed.Vigor, action.Choice, outcome)
	}
	label := "Known at the time"
	if later {
		label = "Hindsight increment (excluding what was known at the time)"
	}
	fmt.Fprintf(out, "%s · feed at the same location: %s.\n", label, personalFeedSummary(marks, 0))
}

func personalOffset(offset int) string {
	if offset == 0 {
		return "same location"
	}
	if offset < 0 {
		return fmt.Sprintf("behind by %d steps", -offset)
	}
	return fmt.Sprintf("ahead by %d steps", offset)
}

func personalFeedSummary(marks []personalFootprint, anchor int) string {
	var granted, denied []string
	for _, mark := range marks {
		if mark.before != 0 || mark.action.Choice != rules.ChoiceFeed {
			continue
		}
		name := fmt.Sprintf("Turn %d", mark.action.Step)
		if anchor > 0 {
			if mark.action.Step < anchor {
				name += "(at the time)"
			} else {
				name += "(in hindsight)"
			}
		}
		if mark.action.Outcome == "granted" {
			granted = append(granted, name)
		} else {
			denied = append(denied, name)
		}
	}
	if len(granted) == 0 {
		granted = []string{"no verified records"}
	}
	if len(denied) == 0 {
		denied = []string{"no verified records"}
	}
	return "Granted: " + strings.Join(granted, ", ") + "; denied: " + strings.Join(denied, ", ")
}
