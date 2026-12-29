package kernel

import (
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// Project renders the capability-filtered scroll for one observer grant.
// It is the only ledger surface that crosses the kernel boundary: an event
// the capability cannot discover is omitted entirely, never placeholder-
// filled, and a discovered event whose subject lies outside the grant is
// redacted with its reason. RawLedger never leaves the kernel.
func (r *Runtime) Project(capability spec.ViewCapability) (spec.Scroll, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	// A world that declared that nothing watches is refused for that word,
	// before the scroll is built. An omitted gaze is not this door.
	if err := r.refuseWatchlessWorld(); err != nil {
		return spec.Scroll{}, err
	}
	if err := capability.Sanctify(); err != nil {
		return spec.Scroll{}, fmt.Errorf("kernel: projection refused: %w", err)
	}
	if capability.AionID != r.declaration.Identity.AionID || capability.RunID != r.run {
		return spec.Scroll{}, fmt.Errorf("kernel: projection names another aion or run")
	}
	if capability.Audience == "" {
		return spec.Scroll{}, fmt.Errorf("kernel: projection names no audience")
	}
	total, window := r.kernel.stone.CarvedEventWindow(capability.From, capability.Through)
	if total == 0 {
		return spec.Scroll{}, fmt.Errorf("kernel: projection finds no carved history")
	}
	// Positions begin at one, so the stone's last event stands at exactly
	// its length. A range reaching past that end is clamped to it — one
	// short of the length would silently drop the last carved event.
	capability.Through = min(capability.Through, total)
	// Sanctify has already refused an inverted range; what remains is the
	// range whose end was clamped beneath its beginning — a caller asking
	// for history that is not carved. Underflowing the capacity here would
	// panic the runtime on an input a client controls.
	if capability.From > capability.Through {
		return spec.Scroll{}, fmt.Errorf("kernel: projection begins beyond the carved history")
	}
	discover := hasScope(capability, spec.ScopeDiscoverEvents)
	readMetadata := hasScope(capability, spec.ScopeReadMetadata)
	readPayloadHash := hasScope(capability, spec.ScopeReadPayloadHash)
	readPayload := hasScope(capability, spec.ScopeReadPayload)
	events := make([]spec.LedgerProjection, 0, len(window))
	for _, event := range window {
		if !discover || !grantedSubject(capability, event) || !grantedType(capability, event) {
			continue
		}
		// The edict is the world's own cap: the scope grants what the
		// capability may ask, the edict what the event may reveal, and the
		// projection takes the intersection. An event whose existence the
		// edict seals, or whose audience admits this viewer not, is absent —
		// never placeholder-filled.
		edict := event.VisibilityPolicy
		if edict.Existence == spec.DisclosureSealed || !admitsViewer(capability, event, edict) {
			continue
		}
		if edict.Existence == spec.DisclosureDiscoverable {
			events = append(events, spec.LedgerProjection{Redacted: &spec.RedactedEvent{
				EventID: event.EventID, LedgerPosition: event.LedgerPosition,
				Reason: "visibility-sealed",
			}})
			continue
		}
		if !readMetadata || edict.Metadata == spec.DisclosureSealed {
			reason := "metadata-not-granted"
			if readMetadata {
				reason = "visibility-sealed"
			}
			events = append(events, spec.LedgerProjection{Redacted: &spec.RedactedEvent{
				EventID: event.EventID, LedgerPosition: event.LedgerPosition,
				Reason: reason,
			}})
			continue
		}
		disclosed := spec.DisclosedEvent{
			EventID:        event.EventID,
			LedgerPosition: event.LedgerPosition,
			WorldTime:      event.WorldTime,
			Subjects:       append([]spec.SubjectRef(nil), event.Subjects...),
			Type:           event.Type,
		}
		// The payload content discloses only at the edict's widest word;
		// the doer's own payload arrives through the percept, never here.
		// A disclosed payload carries its own seal with it: the hash is
		// derivable from the payload itself, and the projection's
		// covenant refuses a payload that walks without one.
		if readPayload && edict.Payload == spec.DisclosureDisclosed {
			disclosed.Payload = append([]byte(nil), event.Payload...)
			hash := event.PayloadHash
			disclosed.PayloadHash = &hash
		} else if readPayloadHash && edict.PayloadHash != spec.DisclosureSealed {
			hash := event.PayloadHash
			disclosed.PayloadHash = &hash
		}
		events = append(events, spec.LedgerProjection{Disclosed: &disclosed})
	}
	_, stateHash, err := r.kernel.Checkpoint()
	if err != nil {
		return spec.Scroll{}, err
	}
	// Checkpoint has already refused an unconsecrated world (ErrUnconsecrated).
	// Verified history is a second door: a consecrated child on an unverified
	// parent must not disclose a forged deed. Every unmet condition refuses
	// and none is skipped silently: the stone must be verified (born live
	// in this process, or a successful verification replay).
	if err := r.kernel.stone.RequireVerifiedHistory(); err != nil {
		return spec.Scroll{}, fmt.Errorf("kernel: projection refuses unverified history: %w", err)
	}
	return spec.Scroll{
		CapabilityID: capability.CapabilityID, AionID: capability.AionID, RunID: capability.RunID,
		From: capability.From, Through: capability.Through, StateHash: stateHash, Events: events,
	}, nil
}

func hasScope(capability spec.ViewCapability, wanted spec.CapabilityScope) bool {
	for _, scope := range capability.Scopes {
		if scope == wanted {
			return true
		}
	}
	return false
}

// admitsViewer answers whether one viewer stands inside an event's declared
// audience. Three doors open, any one suffices: the viewer's holder named
// among the edict's subjects, the viewer's capability named among the
// edict's, or the viewer's standing at least as high as the edict's
// audience on the closed ladder. An audience of self admits no one the
// subjects did not already admit.
func admitsViewer(capability spec.ViewCapability, event spec.Decree, edict spec.VisibilityEdict) bool {
	for _, named := range edict.Subjects {
		if named == capability.Holder {
			return true
		}
	}
	for _, named := range edict.Capabilities {
		if named == capability.CapabilityID {
			return true
		}
	}
	if edict.Audience == spec.AudienceSelf {
		return viewerIsSubject(capability.Holder, event)
	}
	viewerRank, known := spec.AudienceRank(capability.Audience)
	if !known {
		return false
	}
	requiredRank, known := spec.AudienceRank(edict.Audience)
	if !known {
		return false
	}
	return viewerRank >= requiredRank
}

// viewerIsSubject answers whether the holder is one of the event's own
// subjects — the narrowest rung of the audience ladder.
func viewerIsSubject(holder spec.SelfID, event spec.Decree) bool {
	if holder == "" {
		return false
	}
	for _, subject := range event.Subjects {
		if subject.SelfID != nil && *subject.SelfID == holder {
			return true
		}
	}
	return false
}

func grantedSubject(capability spec.ViewCapability, event spec.Decree) bool {
	if len(capability.Subjects) == 0 {
		return true
	}
	for _, granted := range capability.Subjects {
		for _, subject := range event.Subjects {
			if subject.SelfID != nil && *subject.SelfID == granted {
				return true
			}
		}
	}
	return false
}

func grantedType(capability spec.ViewCapability, event spec.Decree) bool {
	if len(capability.EventTypes) == 0 {
		return true
	}
	for _, eventType := range capability.EventTypes {
		if eventType == event.Type {
			return true
		}
	}
	return false
}
