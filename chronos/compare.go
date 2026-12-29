package chronos

// The comparisons a verification replay makes, in the order it makes them.
//
// Every comparison here renders both sides canonically and compares the bytes.
// That is deliberate and it is not the obvious choice: comparing structs field
// by field would give a more precise complaint. But a field-by-field comparison
// is a second opinion about what equality means, and it would drift from the
// one the checkpoint seals — until a replay passed on a history whose seal
// differs, or failed on one whose seal agrees. Either way the replay would be
// lying. So there is one notion of equality in this runtime: the canonical
// bytes, sealed by the rite that seals scripture.
//
// The cost is that a divergence points at a field rather than at a character.
// That is paid back by naming which aspect diverged and rendering both sides, so
// the reader sees the difference without re-running anything.

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// compareEntropy compares the entropy two histories recorded.
//
// This is the first comparison because entropy is upstream of everything: a law
// that drew a different number computes a different world, and reporting that
// world's state as the divergence would name the law rather than the draw.
//
// An entropy.drawn audit is compared field by field — request identity, the run,
// the causal intent, stream, stream index, domain, range, distribution, parent
// set, rejection count, raw digest, result, derivation commitment, and the
// consumer it names — so the first mismatch is named precisely and the replay
// stops there. A deed that consumed entropy is compared by the audit it names:
// both sides must name the same one.
func compareEntropy(carved, recomputed AionDecree) *Divergence {
	at := func(detail, was, now string) *Divergence {
		return &Divergence{
			Position:   carved.Event.LedgerPosition,
			Event:      carved.Event.EventID,
			Aspect:     AspectEntropy,
			Detail:     detail,
			Carved:     was,
			Recomputed: now,
		}
	}

	if carved.Event.Type != "entropy.drawn" {
		was, now := "", ""
		if carved.Entropy != nil {
			was = string(*carved.Entropy)
		}
		if recomputed.Entropy != nil {
			now = string(*recomputed.Entropy)
		}
		if was != now {
			return at("the entropy audit named", was, now)
		}
		return nil
	}

	var carvedAudit, recomputedAudit spec.EntropyDrawnEvent
	if err := json.Unmarshal(carved.Event.Payload, &carvedAudit); err != nil {
		return at("the carved audit's payload", "unreadable: "+err.Error(), "")
	}
	if err := json.Unmarshal(recomputed.Event.Payload, &recomputedAudit); err != nil {
		return at("the recomputed audit's payload", "", "unreadable: "+err.Error())
	}

	fields := []struct {
		name string
		was  any
		now  any
	}{
		{"the request identity", carvedAudit.Lot.Request.RequestID, recomputedAudit.Lot.Request.RequestID},
		{"the run", carvedAudit.Lot.Request.RunID, recomputedAudit.Lot.Request.RunID},
		{"the causal intent", carvedAudit.Lot.Request.CausalIntentID, recomputedAudit.Lot.Request.CausalIntentID},
		{"the stream", carvedAudit.Lot.Request.StreamID, recomputedAudit.Lot.Request.StreamID},
		{"the stream index", carvedAudit.Lot.Request.StreamIndex, recomputedAudit.Lot.Request.StreamIndex},
		{"the domain", carvedAudit.Lot.Request.Domain, recomputedAudit.Lot.Request.Domain},
		{"the range", []int64{carvedAudit.Lot.Request.Minimum, carvedAudit.Lot.Request.Maximum},
			[]int64{recomputedAudit.Lot.Request.Minimum, recomputedAudit.Lot.Request.Maximum}},
		{"the distribution", carvedAudit.Lot.Request.Distribution, recomputedAudit.Lot.Request.Distribution},
		{"the parent set", carvedAudit.Lot.Request.ParentSetHash, recomputedAudit.Lot.Request.ParentSetHash},
		{"the rejection count", carvedAudit.Lot.RejectionCount, recomputedAudit.Lot.RejectionCount},
		{"the raw digest", carvedAudit.Lot.RawDigest, recomputedAudit.Lot.RawDigest},
		{"the result", carvedAudit.Lot.Result, recomputedAudit.Lot.Result},
		{"the derivation commitment", carvedAudit.Lot.DerivationCommitment, recomputedAudit.Lot.DerivationCommitment},
		{"the consumer named", carvedAudit.ConsumedBy, recomputedAudit.ConsumedBy},
	}
	for _, field := range fields {
		if fmt.Sprintf("%v", field.was) != fmt.Sprintf("%v", field.now) {
			return at(field.name, fmt.Sprintf("%v", field.was), fmt.Sprintf("%v", field.now))
		}
	}
	return nil
}

// compareDeed compares the event two histories produced.
//
// The ledger position is excluded, and only the position. It is the stone's to
// assign rather than the world's to compute, so a fresh runtime re-executing a
// history has no way to know it and no business claiming it; comparing it would
// fail every replay for a reason that has nothing to do with the world. Every
// other field is compared, including the ones a careless implementation would
// find inconvenient — the payload hash, the visibility, the causal parents, and
// what the deed wrote and read.
func compareDeed(carved, recomputed AionDecree) *Divergence {
	strip := func(deed AionDecree) AionDecree {
		bare := deed
		bare.Event.LedgerPosition = 0

		// These aspects have comparison gates of their own. Letting them leak into
		// event equality would either reject an honest reexecutor that returns only
		// the deed it computed, or blame a checkpoint/percept divergence on the
		// event before the more precise comparison can name it.
		bare.Entropy = nil
		bare.Percepts = nil
		bare.Checkpoint = nil
		return bare
	}

	was, err := spec.CanonicalBytes(strip(carved))
	if err != nil {
		return &Divergence{
			Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
			Aspect: AspectEvent, Detail: "the carved deed cannot be rendered",
			Carved: "unrenderable: " + err.Error(),
		}
	}
	now, err := spec.CanonicalBytes(strip(recomputed))
	if err != nil {
		return &Divergence{
			Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
			Aspect: AspectEvent, Detail: "the recomputed deed cannot be rendered",
			Recomputed: "unrenderable: " + err.Error(),
		}
	}
	if bytes.Equal(was, now) {
		return nil
	}

	// The bytes differ, so the reader is owed the narrowest true statement about
	// where. The named fields are checked in the order a reader would suspect
	// them; the whole rendering is the answer only when no single field explains
	// it, which happens when several differ at once.
	detail := firstDifferingField(carved, recomputed)
	return &Divergence{
		Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
		Aspect: AspectEvent, Detail: detail,
		Carved: string(was), Recomputed: string(now),
	}
}

// firstDifferingField names the first field of two deeds that disagrees.
func firstDifferingField(carved, recomputed AionDecree) string {
	named := []struct {
		name string
		was  any
		now  any
	}{
		{"the event id", carved.Event.EventID, recomputed.Event.EventID},
		{"the run", carved.Event.RunID, recomputed.Event.RunID},
		{"the governing scripture", carved.Event.AionContentHash, recomputed.Event.AionContentHash},
		{"the world time", carved.Event.WorldTime, recomputed.Event.WorldTime},
		{"the event type", carved.Event.Type, recomputed.Event.Type},
		{"the origin", carved.Event.Origin, recomputed.Event.Origin},
		{"the payload hash", carved.Event.PayloadHash, recomputed.Event.PayloadHash},
		{"the cause", carved.Cause, recomputed.Cause},
	}
	for _, field := range named {
		if fmt.Sprintf("%v", field.was) != fmt.Sprintf("%v", field.now) {
			return field.name
		}
	}

	// The compound fields, compared canonically for the same reason the deeds
	// are.
	compound := []struct {
		name string
		was  any
		now  any
	}{
		{"the causal parents", carved.Event.CausalParents, recomputed.Event.CausalParents},
		{"the subjects", carved.Event.Subjects, recomputed.Event.Subjects},
		{"the payload", carved.Event.Payload, recomputed.Event.Payload},
		{"the visibility", carved.Event.VisibilityPolicy, recomputed.Event.VisibilityPolicy},
		{"the facts written", carved.Wrote, recomputed.Wrote},
		{"the facts read", carved.Read, recomputed.Read},
	}
	for _, field := range compound {
		was, wasErr := spec.CanonicalBytes(field.was)
		now, nowErr := spec.CanonicalBytes(field.now)
		if wasErr != nil || nowErr != nil {
			continue
		}
		if !bytes.Equal(was, now) {
			return field.name
		}
	}
	return "several fields at once"
}

// comparePercepts compares what the world revealed of a deed.
//
// A history is not verified by its state alone. Two runtimes may hold identical
// state and reveal different things about it — a view that leaked a sealed
// payload, an observation rendered at the wrong fidelity — and a resident's
// experience is made of what was revealed, not of what was true. So the
// delivery is compared as strictly as the state.
func comparePercepts(runtime Reexecutor, carved AionDecree) (*Divergence, error) {
	recomputed, err := runtime.Percepts(carved)
	if err != nil {
		return nil, fmt.Errorf("chronos: rendering the percepts of %s failed: %w",
			carved.Event.EventID, err)
	}

	// What the stone bears is the percept the deed recorded. A deed that
	// recorded none is compared against none: silence must match silence, or a
	// runtime could pass by revealing nothing.
	was, err := spec.CanonicalBytes(perceptsOf(carved))
	if err != nil {
		return nil, fmt.Errorf("chronos: rendering the carved percepts of %s failed: %w",
			carved.Event.EventID, err)
	}
	now, err := spec.CanonicalBytes(recomputed)
	if err != nil {
		return nil, fmt.Errorf("chronos: rendering the recomputed percepts of %s failed: %w",
			carved.Event.EventID, err)
	}
	if bytes.Equal(was, now) {
		return nil, nil
	}
	return &Divergence{
		Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
		Aspect: AspectPercept, Detail: "what the world revealed",
		Carved: string(was), Recomputed: string(now),
	}, nil
}

// compareCheckpoint compares the authoritative state at a checkpoint.
//
// The runtime's seal is first verified against the bytes it rendered, then
// compared with the carved seal. The ledger deliberately does not retain whole
// state bytes, so it cannot render a field-level diff; it can and must still
// refuse a runtime whose claimed seal is not the digest of its own rendering.
func compareCheckpoint(runtime Reexecutor, carved AionDecree) (*Divergence, error) {
	now, seal, err := runtime.Checkpoint()
	if err != nil {
		return nil, fmt.Errorf("chronos: rendering the checkpoint at %s failed: %w",
			carved.Event.EventID, err)
	}
	computed := spec.DigestOf(now)
	if seal != computed {
		return &Divergence{
			Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
			Aspect: AspectState, Detail: "the recomputed state's seal does not match its rendering",
			Carved:     string(carved.Checkpoint.StateHash),
			Recomputed: string(seal) + ", but the rendering seals as " + string(computed),
		}, nil
	}

	if carved.Checkpoint.StateHash != seal {
		return &Divergence{
			Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
			Aspect: AspectState, Detail: "the state seal",
			Carved:     string(carved.Checkpoint.StateHash),
			Recomputed: string(seal) + ", rendering " + string(now),
		}, nil
	}

	// The seals agree. The covenant's checkpoint deliberately bears the seal and
	// not the rendering — a ledger that stored whole states would grow without
	// bound and would keep, in the clear, facts the visibility policy seals — so
	// the seal is the state comparison, and `now` served only to produce it.
	//
	// What remains to compare is the entropy position: the seal proves the
	// worlds hold the same facts, and this proves they consumed the same amount
	// of chance to arrive there. Two runtimes agreeing on state while standing at
	// different positions in a stream will diverge at the very next draw, and
	// catching that here names the cause a full deed before its effect.
	if carved.Checkpoint.EntropyPosition != runtime.EntropyPosition() {
		return &Divergence{
			Position: carved.Event.LedgerPosition, Event: carved.Event.EventID,
			Aspect: AspectState, Detail: "the entropy position, though the state seals agree",
			Carved:     fmt.Sprintf("%d", carved.Checkpoint.EntropyPosition),
			Recomputed: fmt.Sprintf("%d", runtime.EntropyPosition()),
		}, nil
	}
	return nil, nil
}

// perceptsOf answers what a carved deed recorded as revealed.
func perceptsOf(carved AionDecree) map[string]any {
	if carved.Percepts == nil {
		return map[string]any{}
	}
	return carved.Percepts
}
