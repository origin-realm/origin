// The scheduler is the clockwork of long desire.
// A will that spans many moments is not adjudicated once and forgotten;
// the world carries it, and in each moment the canon speaks again —
// mechanically, without counsel, until the wish is naturally spent.
// This clockwork is the legacy Sovereign line — Sovereign.Settle, after
// Elapse — and not the Realm path, whose moments kernel.Runtime orders.
package genesis

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
)

// ScheduledWill is a desire the world has agreed to carry across moments.
// Its shape is the temporal nature the world declared for its verb —
// sustained until accomplished, periodic at the world's rhythm, or reactive
// to a condition of the world. The seal is the decree that first accepted it.
type ScheduledWill struct {
	Will        *origin.Will
	Shape       TimeShape
	Seal        origin.Sigil
	LastTrigger origin.Moment
	Remaining   int // occurrences left; -1 means without end
}

// Settle advances every accepted desire that outlasts a single moment.
// It is the ritual after Elapse and before the next collection of wills.
// No oracle is consulted; the canon alone speaks, and its word is law.
func (s *Sovereign) Settle() {
	s.mu.Lock()
	defer s.mu.Unlock()

	moment := s.moment
	carried := s.schedules[:0]

	for _, sched := range s.schedules {
		switch sched.Shape.Mode {
		case origin.WillSustained:
			// A sustained desire endures until the world says it is spent —
			// the aim is accomplished, or the world refuses it.
			outcome := s.executeScheduled(sched, moment)
			if !outcome.granted || outcome.accomplished {
				continue // the desire has reached its natural end
			}
			carried = append(carried, sched)

		case origin.WillPeriodic:
			if sched.Remaining == 0 {
				continue
			}
			if moment-sched.LastTrigger < sched.Shape.Interval {
				carried = append(carried, sched)
				continue
			}
			outcome := s.executeScheduled(sched, moment)
			sched.LastTrigger = moment
			if !outcome.granted {
				continue // the world refused the pulse; the rhythm stops
			}
			if sched.Remaining > 0 {
				sched.Remaining--
			}
			if sched.Remaining != 0 {
				carried = append(carried, sched)
			}

		case origin.WillReactive:
			if s.resolveCondition(sched) {
				outcome := s.executeScheduled(sched, moment)
				if !outcome.retry {
					continue // the reaction is spent
				}
			}
			carried = append(carried, sched)
		}
	}

	s.schedules = carried
}

type scheduledOutcome struct {
	granted      bool
	accomplished bool
	retry        bool // the attempt could not be inscribed
}

// executeScheduled bids the governing canon speak once more for a desire
// that spans the moments. Its fruit is inscribed in the ledger like any other.
// An inscription failure keeps the old continuation signal for sustained and
// periodic wills; retry separately marks an unwitnessed attempt for reactions.
func (s *Sovereign) executeScheduled(sched *ScheduledWill, moment origin.Moment) scheduledOutcome {
	will := sched.Will

	canon, governed := s.canons[will.Verb]
	if !governed {
		return scheduledOutcome{} // the law has since been lifted; the desire dies unheard
	}

	decree, err := canon.Adjudicate(s.firmament, will, moment)
	if err != nil {
		// A wish the world now refuses is history too — recorded, not forgotten.
		decree = &origin.Decree{
			Seal:       origin.MintSigil(),
			Moment:     moment,
			WillSigil:  will.Sigil,
			Petitioner: will.Petitioner,
			Verb:       will.Verb,
			Verdict:    origin.VerdictDenied,
			Canon:      canon.Name(),
			Subjects:   []origin.Sigil{will.Petitioner},
			Ancestry:   []origin.Sigil{sched.Seal},
			Enacted:    time.Now(),
		}
	} else {
		decree.Moment = moment
		decree.Ancestry = appendUnique(decree.Ancestry, sched.Seal)
		// A carried desire contends like any other will. The conflict ends it
		// if recorded; only a failed inscription leaves it eligible to retry.
		if delta, contended := s.contendedDelta(decree); contended {
			recorded, err := s.inscribeConflict(will, canon.Name(), delta)
			if err != nil && recorded == nil {
				// The conflict never reached the stone, so the desire was
				// never contended out of existence. It endures and asks
				// again, rather than vanishing with no witness at all.
				return scheduledOutcome{granted: true, retry: true}
			}
			return scheduledOutcome{}
		}
	}

	prepared := prepareDeltaNatures(decree.Deltas)

	// Eternity first, as in every other chamber of this kernel. A world that
	// moved where the stone bears no witness has no cause for having moved,
	// and there is no such thing as remembering in spirit alone.
	if s.ledger != nil {
		if lament := s.ledger.InscribeWithWill(will, decree); lament != nil {
			// The stone refused the inscription: the desire is neither
			// granted nor accomplished, and the world is left exactly as the
			// last witnessed decree left it. The carried wish endures; it
			// will ask again next moment.
			return scheduledOutcome{granted: true, retry: true}
		}
	}

	s.firmament.applyDeltas(moment, decree.Seal, prepared)

	return scheduledOutcome{granted: err == nil, accomplished: err == nil && decree.Accomplished}
}

// resolveCondition weighs a reactive will's condition against the firmament.
// The tongue is small: "self.health < 50" or "target.morale <= 30".
// The subject and component may stand joined as one word or twain.
func (s *Sovereign) resolveCondition(sched *ScheduledWill) bool {
	fields := strings.Fields(sched.Shape.Condition)

	var subject, component, op, value string
	switch len(fields) {
	case 3:
		// "self.health < 50"
		head := strings.SplitN(fields[0], ".", 2)
		if len(head) != 2 {
			return false
		}
		subject, component, op, value = head[0], head[1], fields[1], fields[2]
	case 4:
		// "self health < 50"
		subject, component, op, value = fields[0], fields[1], fields[2], fields[3]
	default:
		return false
	}

	var being *origin.Being
	switch subject {
	case "self":
		being = s.firmament.Behold(sched.Will.Petitioner)
	case "target":
		if len(sched.Will.Targets) == 0 {
			return false
		}
		being = s.firmament.Behold(sched.Will.Targets[0])
	default:
		return false
	}
	if being == nil {
		return false
	}

	comp, present := being.Components[component]
	if !present {
		return false
	}
	actual, measurable := toFloat(comp.Value)
	if !measurable {
		return false
	}
	threshold, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return false
	}

	switch op {
	case "<":
		return actual < threshold
	case "<=":
		return actual <= threshold
	case ">":
		return actual > threshold
	case ">=":
		return actual >= threshold
	case "==":
		return actual == threshold
	}
	return false
}

// acceptScheduled records a desire the world has declared to outlast a moment.
// It receives the seal of its acceptance and waits upon the clockwork.
func (s *Sovereign) acceptScheduled(will *origin.Will, shape TimeShape) (*origin.Decree, error) {
	canonName := "scheduler"
	if canon, governed := s.canons[will.Verb]; governed {
		canonName = canon.Name()
	}

	seal := origin.MintSigil()
	sched := &ScheduledWill{
		Will:        will,
		Shape:       shape,
		Seal:        seal,
		LastTrigger: s.moment,
	}

	switch shape.Mode {
	case origin.WillPeriodic:
		sched.Remaining = -1 // the pulse continues until the world stills it
	case origin.WillReactive:
		sched.Remaining = 1 // a reaction answers once
	}

	decree := &origin.Decree{
		Seal:       seal,
		Moment:     s.moment,
		WillSigil:  will.Sigil,
		Petitioner: will.Petitioner,
		Verb:       will.Verb,
		Verdict:    origin.VerdictDeferred,
		Canon:      canonName,
		Subjects:   []origin.Sigil{will.Petitioner},
		Enacted:    time.Now(),
	}
	// Only a direct *chronos.Ledger tries encoding the replacement once before
	// closing the old will; wrapped and custom ledgers skip that check. The
	// actual inscription encodes again. If the two encodings differ, or if the
	// ledger fails or changes state between writes, the old will can still be
	// lost. This is not a transaction.
	if lament := s.supersedeSchedules(will, decree); lament != nil {
		return nil, lament
	}

	// The acceptance is witnessed before the burden is taken up. A desire the
	// world carries without record is a cause no history can account for.
	if s.ledger != nil {
		if err := s.ledger.InscribeWithWill(will, decree); err != nil {
			return nil, scheduledAcceptanceError(err)
		}
	}

	s.schedules = append(s.schedules, sched)

	return decree, nil
}

func scheduledAcceptanceError(err error) error {
	return origin.NewLament(origin.LamentInternal, "the acceptance of a long desire could not be inscribed").Wrap(err)
}

// supersedeSchedules sets down every older long will of the same petitioner
// and the same kind, that the new desire may take its place alone.
// A will whose setting-down the stone would not witness is left standing:
// better a desire that outlives its hour than a schedule vanished without record.
func (s *Sovereign) supersedeSchedules(will *origin.Will, replacement *origin.Decree) error {
	ledger, _ := s.ledger.(*chronos.Ledger)
	checkReplacement := ledger != nil
	kept := s.schedules[:0]
	var unwitnessed error

	for _, old := range s.schedules {
		if old.Will.Petitioner != will.Petitioner || old.Will.Verb != will.Verb {
			kept = append(kept, old)
			continue
		}
		if checkReplacement {
			// Try the complete encoding before closing the first old will.
			if err := ledger.CheckLegacyInscriptionEncoding(will, replacement); err != nil {
				return scheduledAcceptanceError(err)
			}
			checkReplacement = false
		}
		if lament := s.supersede(old); lament != nil {
			unwitnessed = lament
			kept = append(kept, old) // it stands until its passing can be told
			continue
		}
	}

	s.schedules = kept
	return unwitnessed
}

// supersede records the ending of a long will that a newer one has replaced.
// The old will was not unfulfilled; it was set down. Its work passes to the
// desire that came after, and the ledger marks the passing.
func (s *Sovereign) supersede(old *ScheduledWill) error {
	if s.ledger == nil {
		return nil
	}
	decree := &origin.Decree{
		Seal:       origin.MintSigil(),
		Moment:     s.moment,
		WillSigil:  old.Will.Sigil,
		Petitioner: old.Will.Petitioner,
		Verb:       old.Will.Verb,
		Verdict:    origin.VerdictGranted,
		Canon:      "scheduler",
		Subjects:   []origin.Sigil{old.Will.Petitioner},
		Ancestry:   []origin.Sigil{old.Seal},
		Enacted:    time.Now(),
		// The will was not unfulfilled; it was replaced, and its record is whole.
		Accomplished: true,
	}
	// A setting-down the stone did not witness leaves a silence where a reason
	// should stand: the schedule gone, and no account of its going.
	if lament := s.ledger.InscribeWithWill(old.Will, decree); lament != nil {
		return origin.NewLament(origin.LamentInternal,
			fmt.Sprintf("the setting-down of will %s could not be inscribed", old.Will.Sigil)).Wrap(lament)
	}
	return nil
}

// appendUnique adds a seal to a lineage if it does not already stand there.
func appendUnique(ancestry []origin.Sigil, seal origin.Sigil) []origin.Sigil {
	for _, prior := range ancestry {
		if prior == seal {
			return ancestry
		}
	}
	return append(ancestry, seal)
}

// toFloat measures the numeric worth of a component's substance, if it has any.
func toFloat(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}
