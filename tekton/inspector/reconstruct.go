package inspector

import (
	"fmt"

	"github.com/origin-realm/origin"
)

// --- Raising the Past ---
//
// The legacy world expects the same proposals against the same state to
// produce the same history. Reconstruction lets callers compare the state
// recovered from the journal with the state the world held at the time.
//
// The firmament is not stored. It is derived: every decree carries the scars it
// left, so replaying the scars in order rebuilds the world at any moment.

// A Tableau is the firmament as it stood at one moment, raised from the record
// alone. It holds no more than the decrees could tell.
type Tableau struct {
	Moment    origin.Moment
	Beings    map[origin.Sigil]origin.ComponentSet
	Dissolved map[origin.Sigil]origin.Moment
	Applied   int // decrees consulted in the raising
}

// Census counts the beings dwelling in the raised world.
func (t *Tableau) Census() int { return len(t.Beings) }

// Behold reveals one being's components as they stood, if it then dwelt there.
func (t *Tableau) Behold(sigil origin.Sigil) (origin.ComponentSet, bool) {
	components, dwelling := t.Beings[sigil]
	return components, dwelling
}

// Reconstruct raises the firmament as it stood at the close of a given moment.
//
// The rite is mechanical: take the decrees in the order they were written,
// admit each being at its founding, release it at its dissolution, and lay every
// scar upon it as it was recorded. Nothing is inferred; nothing is assumed.
func (c *Chronicle) Reconstruct(moment origin.Moment) *Tableau {
	tableau := &Tableau{
		Moment:    moment,
		Beings:    make(map[origin.Sigil]origin.ComponentSet),
		Dissolved: make(map[origin.Sigil]origin.Moment),
	}

	for _, decree := range c.decrees {
		if decree.Moment > moment {
			continue // this hour has not yet come
		}
		// A refused decree left no scar; the world did not move for it.
		if decree.Verdict != origin.VerdictGranted && decree.Verdict != origin.VerdictPartial {
			continue
		}
		tableau.Applied++

		if decree.Canon == "genesis" {
			switch decree.Verb {
			case "manifest":
				for _, subject := range decree.Subjects {
					if _, already := tableau.Beings[subject]; !already {
						tableau.Beings[subject] = origin.ComponentSet{}
					}
					delete(tableau.Dissolved, subject)
				}
			case "dissolve":
				for _, subject := range decree.Subjects {
					delete(tableau.Beings, subject)
					tableau.Dissolved[subject] = decree.Moment
				}
			}
		}

		for _, delta := range decree.Deltas {
			components, dwelling := tableau.Beings[delta.Subject]
			if !dwelling {
				// A scar upon a being this record never saw founded. The audit
				// names such things; the raising simply cannot place them.
				continue
			}
			components[delta.Component] = origin.Component{
				Name:     delta.Component,
				Value:    delta.After,
				Modified: decree.Moment,
				Cause:    decree.Seal,
			}
		}
	}

	return tableau
}

// --- Asking Whether the Record Is Whole ---

// A Finding is one way in which the record fails to account for itself.
type Finding struct {
	Kind    string
	Seal    origin.Sigil
	Moment  origin.Moment
	Details string
}

func (f Finding) String() string {
	return fmt.Sprintf("[%s] moment %d, seal %s: %s", f.Kind, f.Moment, short(f.Seal), f.Details)
}

// The kinds of silence a record may keep.
const (
	FINDING_ORPHAN_ANCESTRY   = "orphan-ancestry"
	FINDING_TIME_REVERSED     = "time-reversed"
	FINDING_SCAR_MISMATCH     = "scar-mismatch"
	FINDING_SCAR_ON_ABSENT    = "scar-on-absent"
	FINDING_TWICE_FOUNDED     = "twice-founded"
	FINDING_TWICE_DISSOLVED   = "twice-dissolved"
	FINDING_RAISED_AFTER_FALL = "raised-after-fall"
)

// Audit asks the chronicle whether it accounts for itself, and reports every
// place it does not.
//
// The sharpest question is the continuity of scars. Every delta declares both
// what a component was and what it became. If the world moved between two
// decrees without a third decree to witness the moving, then the later decree's
// "before" will not match the earlier decree's "after" — and that gap is the
// signature of a change that had no cause.
//
// A change without a cause is the one thing this protocol exists to forbid.
func (c *Chronicle) Audit() []Finding {
	var findings []Finding

	// The last witnessed value of every component of every being.
	lastSeen := map[string]any{}
	seenAt := map[string]origin.Sigil{}

	founded := map[origin.Sigil]origin.Moment{}
	dissolved := map[origin.Sigil]origin.Moment{}
	var previousMoment origin.Moment
	firstDecree := true

	for _, decree := range c.decrees {
		// Time may stand still within a moment, but it may never walk backward.
		if !firstDecree && decree.Moment < previousMoment {
			findings = append(findings, Finding{
				Kind:    FINDING_TIME_REVERSED,
				Seal:    decree.Seal,
				Moment:  decree.Moment,
				Details: fmt.Sprintf("follows moment %d in the written order", previousMoment),
			})
		}
		previousMoment = decree.Moment
		firstDecree = false

		// Every named forebear must dwell in this record.
		for _, ancestor := range decree.Ancestry {
			if _, err := c.ledger.Recall(ancestor); err != nil {
				findings = append(findings, Finding{
					Kind:    FINDING_ORPHAN_ANCESTRY,
					Seal:    decree.Seal,
					Moment:  decree.Moment,
					Details: fmt.Sprintf("names forebear %s, which this chronicle does not hold", short(ancestor)),
				})
			}
		}

		if decree.Verdict != origin.VerdictGranted && decree.Verdict != origin.VerdictPartial {
			continue // a refusal leaves no scar, and none is expected of it
		}

		if decree.Canon == "genesis" {
			for _, subject := range decree.Subjects {
				switch decree.Verb {
				case "manifest":
					if when, already := founded[subject]; already {
						findings = append(findings, Finding{
							Kind:    FINDING_TWICE_FOUNDED,
							Seal:    decree.Seal,
							Moment:  decree.Moment,
							Details: fmt.Sprintf("being %s was already founded at moment %d", short(subject), when),
						})
					}
					if when, fell := dissolved[subject]; fell {
						findings = append(findings, Finding{
							Kind:    FINDING_RAISED_AFTER_FALL,
							Seal:    decree.Seal,
							Moment:  decree.Moment,
							Details: fmt.Sprintf("being %s was dissolved at moment %d", short(subject), when),
						})
						delete(dissolved, subject)
					}
					founded[subject] = decree.Moment
				case "dissolve":
					if _, everLived := founded[subject]; !everLived {
						findings = append(findings, Finding{
							Kind:    FINDING_SCAR_ON_ABSENT,
							Seal:    decree.Seal,
							Moment:  decree.Moment,
							Details: fmt.Sprintf("being %s was released, yet was never founded", short(subject)),
						})
					}
					if when, already := dissolved[subject]; already {
						findings = append(findings, Finding{
							Kind:    FINDING_TWICE_DISSOLVED,
							Seal:    decree.Seal,
							Moment:  decree.Moment,
							Details: fmt.Sprintf("being %s already passed at moment %d", short(subject), when),
						})
					}
					dissolved[subject] = decree.Moment
				}
			}
		}

		for _, delta := range decree.Deltas {
			trail := string(delta.Subject) + "\x00" + delta.Component

			if _, everLived := founded[delta.Subject]; !everLived {
				findings = append(findings, Finding{
					Kind:    FINDING_SCAR_ON_ABSENT,
					Seal:    decree.Seal,
					Moment:  decree.Moment,
					Details: fmt.Sprintf("marks %s.%s, a being never founded here", short(delta.Subject), delta.Component),
				})
			}

			// The continuity of scars: what a decree found must be what the last
			// decree left. Where it is not, the world moved unwitnessed.
			if witnessed, seen := lastSeen[trail]; seen {
				if !sameValue(witnessed, delta.Before) {
					findings = append(findings, Finding{
						Kind:   FINDING_SCAR_MISMATCH,
						Seal:   decree.Seal,
						Moment: decree.Moment,
						Details: fmt.Sprintf("finds %s.%s as %v, but decree %s left it %v — "+
							"the world moved with nothing to witness the moving",
							short(delta.Subject), delta.Component, delta.Before,
							short(seenAt[trail]), witnessed),
					})
				}
			}

			lastSeen[trail] = delta.After
			seenAt[trail] = decree.Seal
		}
	}

	return findings
}

// Whole reports whether the chronicle accounts for itself entirely.
func (c *Chronicle) Whole() bool { return len(c.Audit()) == 0 }

// sameValue judges two witnessed values equal for the purpose of continuity.
// Script forgets a value's nature — a Position carved to stone returns as a
// nameless map — so comparison is made by appearance rather than by type.
func sameValue(left, right any) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return fmt.Sprintf("%v", left) == fmt.Sprintf("%v", right)
}

// short renders a sigil briefly, as a reader would speak it aloud.
func short(sigil origin.Sigil) string {
	if len(sigil) <= 8 {
		return string(sigil)
	}
	return string(sigil[:8])
}
