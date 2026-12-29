// Package mythos provides narrative generation from the causality ledger.
// A teller reads what the world has decreed and speaks of it as a story —
// never the reverse. This is a read-only layer: it observes, and cannot alter
// the firmament. Every telling is marked as interpretation.
package mythos

import (
	"context"
	"fmt"
	"strings"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

// Storyteller is a mind that reads the ledger and speaks of what it saw.
// It is a narrator, never a witness: what it tells is interpretation,
// and it declares as much in every telling.
type Storyteller struct {
	oracle oracle.Oracle
}

// NewStoryteller consecrates a teller bound to an oracle.
func NewStoryteller(o oracle.Oracle) *Storyteller {
	return &Storyteller{oracle: o}
}

// Recount renders the world's decrees as a story.
// The telling is offered as interpretation — it is not the world's truth,
// and it is signed as such.
func (s *Storyteller) Recount(ctx context.Context, decrees []*origin.Decree) (string, error) {
	chronicle := composeChronicle(decrees)

	petition := &oracle.Petition{
		Dialogue: []oracle.Utterance{
			{Voice: oracle.VoiceSystem, Content: narratorCharge()},
			{Voice: oracle.VoiceSoul, Content: chronicle},
		},
		Temperature: 0.7,
		MaxTokens:   400,
	}

	revelation, err := s.oracle.Commune(ctx, petition)
	if err != nil {
		return "", fmt.Errorf("the teller fell silent: %w", err)
	}

	// The story is signed; no one may mistake it for the world's own record.
	return signInterpretation(revelation.Content), nil
}

// interpretationSeal is the same closing on every telling, so a scroll
// reading cannot be mistaken for a decree any more than a ledger reading can.
const interpretationSeal = "\n\n— told by the mythos, reading the ledger; interpretation, not decree —"

func signInterpretation(telling string) string {
	return telling + interpretationSeal
}

// RecountScroll renders a capability-filtered scroll as a story.
// The telling is composed only from what the scroll disclosed or redacted:
// a sealed event that never entered the scroll is absent, and a redaction
// is spoken as a redaction, never as content and never as a blank. The
// telling is offered as interpretation — it is not the world's truth, and
// it is signed as such. Recount still reads the legacy decree slice; this
// is the Realm-side door beside it.
func (s *Storyteller) RecountScroll(ctx context.Context, scroll spec.Scroll) (string, error) {
	if err := scroll.Sanctify(); err != nil {
		return "", fmt.Errorf("the teller refused an unlawful scroll: %w", err)
	}
	chronicle := composeScrollChronicle(scroll)
	if len(scroll.Events) == 0 {
		// An empty grant is an empty reading. Asking an oracle to speak
		// of a world it was not shown would invent one.
		return signInterpretation(chronicle), nil
	}

	petition := &oracle.Petition{
		Dialogue: []oracle.Utterance{
			{Voice: oracle.VoiceSystem, Content: narratorScrollCharge()},
			{Voice: oracle.VoiceSoul, Content: chronicle},
		},
		Temperature: 0.7,
		MaxTokens:   400,
	}

	revelation, err := s.oracle.Commune(ctx, petition)
	if err != nil {
		return "", fmt.Errorf("the teller fell silent: %w", err)
	}
	return signInterpretation(revelation.Content), nil
}

// composeChronicle renders the ledger as a reading for the teller's eye.
func composeChronicle(decrees []*origin.Decree) string {
	var sb strings.Builder
	sb.WriteString("The world's ledger, in the order it was written:\n")

	for _, decree := range decrees {
		if decree == nil {
			continue
		}
		fmt.Fprintf(&sb, "- moment %d: %s %s %s, by the law of %s\n",
			decree.Moment, decree.Petitioner, decree.Verb,
			decree.Verdict.String(), decree.Canon)

		if len(decree.Deltas) > 0 {
			var scars []string
			for _, delta := range decree.Deltas {
				scars = append(scars, fmt.Sprintf("%s: %v -> %v", delta.Component, delta.Before, delta.After))
			}
			fmt.Fprintf(&sb, "    it changed %s\n", strings.Join(scars, "; "))
		}
	}
	return sb.String()
}

// narratorCharge is the voice given to the teller before it reads the ledger.
func narratorCharge() string {
	return `You are the mythos — the narrator of a world. You have been given the ledger of what happened: the decrees, in order, with their causes and their scars. Speak them as a story — a chronicle with voice, not a log.

This telling is interpretation. It may speculate, but it may not contradict the ledger. You are reading truth and telling of it; you are not writing truth.

Write a single passage, 150 to 250 words, in a voice worthy of an epic chronicle. Begin with what the world was, and end with what it became.`
}

// composeScrollChronicle renders a scroll as a reading for the teller's eye.
// It copies nothing back into the scroll: every line is written from what
// the projection already disclosed, and a redaction keeps its reason.
func composeScrollChronicle(scroll spec.Scroll) string {
	var sb strings.Builder
	if len(scroll.Events) == 0 {
		sb.WriteString("The world's allowed view disclosed nothing.\n")
		return sb.String()
	}
	sb.WriteString("The world's allowed view, in the order it was disclosed:\n")
	for _, projection := range scroll.Events {
		switch {
		case projection.Redacted != nil:
			fmt.Fprintf(&sb, "- position %d: event %s (redacted: %s)\n",
				projection.Redacted.LedgerPosition, projection.Redacted.EventID, projection.Redacted.Reason)
		case projection.Disclosed != nil:
			event := projection.Disclosed
			fmt.Fprintf(&sb, "- position %d: %s event %s\n", event.LedgerPosition, event.Type, event.EventID)
			if event.PayloadHash != nil {
				fmt.Fprintf(&sb, "    payload hash %s\n", *event.PayloadHash)
			}
			if event.Payload != nil {
				fmt.Fprintf(&sb, "    payload %s\n", string(event.Payload))
			}
		}
	}
	return sb.String()
}

// narratorScrollCharge is the voice given to the teller before it reads a scroll.
func narratorScrollCharge() string {
	return `You are the mythos — the narrator of a world. You have been given a capability-filtered view of what happened: disclosed events in order, and redactions named as redactions with their reasons. Speak them as a story — a chronicle with voice, not a log.

A redaction is a redaction. You may not invent content for it. You may not speak a sealed payload, a sealed existence, or any field the view did not disclose. You may speculate only within what was shown.

This telling is interpretation. It may not contradict the view. You are reading an allowed projection and telling of it; you are not writing truth.

Write a single passage, 150 to 250 words, in a voice worthy of an epic chronicle. Begin with what the view showed, and end with what it became.`
}
