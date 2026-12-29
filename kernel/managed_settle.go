package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// Drive starts the exact frozen native transition once. A subsequent call
// never attempts the transition again after a durable started record.
func (r *ManagedRun) Drive(id spec.Hash) (ManagedMomentState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed {
		return r.stateLocked(), ErrManagedMomentHeld
	}
	if r.state.Latest != nil && r.state.Latest.ID == id {
		return r.stateLocked(), nil
	}
	open := r.state.Open
	if open == nil || open.ID != id || r.state.Started {
		return r.stateLocked(), ErrManagedMomentHeld
	}
	r.runtime.seal.Lock()
	defer r.runtime.seal.Unlock()
	plan := r.planned
	if plan == nil {
		bound := cloneFrozenMoment(*open)
		var err error
		plan, err = r.runtime.planManagedMoment(&bound)
		if err != nil {
			return r.stateLocked(), err
		}
		recomputed, err := managedOpenID(r.runtime.run, r.runtime.Scripture(), bound)
		if err != nil || recomputed != id {
			return r.stateLocked(), errors.New("kernel: the frozen plan changed on native reopening")
		}
	}
	if err := requireManagedAckCapacity(*open, plan.ordered); err != nil {
		return r.stateLocked(), err
	}
	if err := r.writeFrame(momentFrame{Kind: frameStarted, ID: id}); err != nil {
		return r.stateLocked(), err
	}
	r.state.Started = true
	r.state.Completeness = MomentUnknown
	_, executionErr := r.runtime.processOrderedMomentLocked(open.Moment, plan.ordered, plan.generated)
	head, err := r.stone.PrefixAnchor(spec.LedgerPosition(r.stone.DeedCount()))
	if err != nil {
		return r.stateLocked(), errors.Join(executionErr, err)
	}
	r.state.Head = head
	r.state.Completeness = r.observeAttempt()
	if executionErr != nil {
		return r.stateLocked(), executionErr
	}
	return r.stateLocked(), nil
}

// Settle syncs the verified physical cut and appends its ACK independently of
// native execution. In recovery it can acknowledge a complete native attempt,
// but cannot retry a started one or fill missing deeds.
func (r *ManagedRun) Settle(id spec.Hash) (ManagedMomentCut, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed {
		return ManagedMomentCut{}, ErrManagedMomentHeld
	}
	if r.state.Latest != nil && r.state.Latest.ID == id {
		return cloneManagedCut(*r.state.Latest), nil
	}
	if r.state.Open == nil || r.state.Open.ID != id || !r.state.Started {
		return ManagedMomentCut{}, ErrManagedMomentHeld
	}
	open := *r.state.Open
	outcomes, completeness, err := frozenOutcomes(r.stone, open, r.state.Head.Position)
	if err != nil || completeness != MomentComplete || r.state.Completeness != MomentComplete {
		return ManagedMomentCut{}, errors.Join(ErrManagedMomentHeld, err)
	}
	if err := r.stone.Sync(); err != nil {
		r.state.Completeness = MomentUnknown
		return ManagedMomentCut{}, err
	}
	if r.verification != nil {
		if err := adoptPersistentStone(r.runtime, r.stone, r.verification); err != nil {
			return ManagedMomentCut{}, err
		}
		r.verification = nil
	}
	cut := &ManagedMomentCut{
		ID: open.ID, Moment: open.Moment, Final: true, Completeness: MomentComplete,
		Anchor: r.state.Head, Outcomes: outcomes,
	}
	if err := r.writeFrame(momentFrame{Kind: frameAck, Ack: cut}); err != nil {
		return ManagedMomentCut{}, err
	}
	r.acceptAck(cut)
	return cloneManagedCut(*cut), nil
}

func (r *ManagedRun) observeAttempt() MomentCompleteness {
	open := *r.state.Open
	if open.Prior == r.state.Head {
		return MomentUnknown
	}
	_, completeness, err := frozenOutcomes(r.stone, open, r.state.Head.Position)
	if err != nil || r.runtime.pending != nil {
		return MomentUnknown
	}
	if completeness != MomentComplete {
		return completeness
	}
	if r.runtime.failed != nil {
		return MomentUnknown
	}
	if r.runtime.kernel.runSealed() || !r.runtime.replay {
		return MomentComplete
	}
	// Replay has checked every carved terminal, but a required terminal may
	// have been omitted by interruption. A probe carves no native bytes.
	err = r.runtime.stageTerminal(open.Moment)
	if err != nil {
		return MomentUnknown
	}
	if r.runtime.pending != nil {
		r.runtime.pending = nil
		return MomentIncomplete
	}
	return MomentComplete
}

// frozenOutcomes joins bounded cause/decision pairs to the exact frozen
// payloads. The native journal must already have been verified. Cause identity
// is only a locator; matching the full native prayer digest is required.
func frozenOutcomes(stone *chronos.Ledger, frozen FrozenMoment, through spec.LedgerPosition) ([]MomentOutcome, MomentCompleteness, error) {
	if through <= frozen.Prior.Position {
		return nil, MomentIncomplete, nil
	}
	if _, err := stone.PrefixAnchor(through); err != nil {
		return nil, MomentUnknown, err
	}
	refused := make(map[spec.PrayerID]bool, len(frozen.Refused))
	for _, f := range frozen.Refused {
		refused[f.IntentID] = true
	}
	pending := make(map[spec.PrayerID]spec.Hash, len(frozen.Inputs)+len(frozen.Drivers))
	for index, prayers := range [][]spec.Prayer{frozen.Drivers, frozen.Inputs} {
		for _, prayer := range prayers {
			if index == 1 && refused[prayer.IntentID] {
				continue
			}
			digest, err := spec.CanonicalDigest(prayer)
			if err != nil {
				return nil, MomentUnknown, err
			}
			pending[prayer.IntentID] = digest
		}
	}
	_, events := stone.CarvedEventWindow(frozen.Prior.Position+1, through)
	causes := make(map[spec.EventID]spec.PrayerID, len(pending))
	outcomes := make([]MomentOutcome, 0, len(pending))
	for _, ev := range events {
		if ev.WorldTime != frozen.Moment || ev.Type == "error" {
			return nil, MomentUnknown, errors.New("native tail contains a different moment or an error")
		}
		if strings.HasPrefix(ev.Type, "prayer.") {
			var payload struct {
				Prayer spec.Prayer `json:"prayer"`
			}
			if err := json.Unmarshal(ev.Payload, &payload); err != nil {
				return nil, MomentUnknown, err
			}
			p := payload.Prayer
			digest, err := spec.CanonicalDigest(p)
			if err != nil || pending[p.IntentID] != digest {
				return nil, MomentUnknown, errors.New("native cause does not bind a frozen prayer")
			}
			causes[ev.EventID] = p.IntentID
		}
		if ev.Type != "granted" && ev.Type != "denied" {
			continue
		}
		deed, found := stone.CarvedDeed(ev.EventID)
		intent, present := causes[deed.Cause]
		if !found || !present || pending[intent] == "" {
			return nil, MomentUnknown, fmt.Errorf("native outcome at %d lacks an unused frozen cause", ev.LedgerPosition)
		}
		anchor, err := stone.PrefixAnchor(ev.LedgerPosition)
		if err != nil {
			return nil, MomentUnknown, err
		}
		outcomes = append(outcomes, MomentOutcome{IntentID: intent, Status: ev.Type, Anchor: anchor})
		delete(pending, intent)
	}
	if len(pending) != 0 {
		return outcomes, MomentIncomplete, nil
	}
	return outcomes, MomentComplete, nil
}
