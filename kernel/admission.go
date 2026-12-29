package kernel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// subjectEffects are the prospective subject-store changes one carved deed
// authorizes. They are computed before the deed is carved, applied to a
// snapshot for the previewed checkpoint, and applied to the authoritative
// store only after the stone verified the receipt.
type subjectEffects struct {
	subject     *spec.Subject
	incarnation *spec.Incarnation
	lease       *spec.IncarnationLease
	release     *spec.LeaseID
	body        *spec.BodyID
	archetype   *spec.ArchetypeID
}

type admissionRequest struct {
	RequestID string   `json:"request_id"`
	Ark       spec.Ark `json:"ark"`
}

// admissionState remembers every adjudicated admission so a retried request
// recovers the recorded decision instead of carving a second entrance.
type admissionState struct {
	decision spec.AdmissionDecision
}

// adjudicateAdmission applies the aion's admission edict to one envelope and
// computes the decision plus the prospective effects it authorizes. It makes
// no mutation; the caller carves the events and applies the effects only
// after the stone verified the receipts.
func (k *Kernel) adjudicateAdmission(
	requestID string,
	ark spec.Ark,
	admitted map[string]admissionState,
) (spec.AdmissionDecision, *subjectEffects, map[string]any, error) {
	if requestID == "" {
		return spec.AdmissionDecision{}, nil, nil, errors.New("kernel: admission request lacks identity")
	}
	if !requestIdentitySafe(requestID) {
		reason := "the request identity bears characters no address may speak"
		if len(requestID) > spec.MaxRequestIDBytes {
			reason = "the request identity speaks beyond the door's length"
		}
		return spec.AdmissionDecision{RequestID: requestID, Accepted: false, Reason: reason}, nil, nil, nil
	}
	if recorded, present := admitted[requestID]; present {
		return recorded.decision, nil, nil, nil
	}
	if err := ark.Sanctify(); err != nil {
		return spec.AdmissionDecision{RequestID: requestID, Accepted: false,
			Reason: "the envelope is malformed"}, nil, nil, nil
	}
	if err := verifyEnvelopeSeal(ark); err != nil {
		return spec.AdmissionDecision{RequestID: requestID, Accepted: false,
			Reason: "the envelope hash does not seal the envelope"}, nil, nil, nil
	}
	// A world that declared nobody arrives is refused for that word,
	// before the edict is read. An empty edict is not this door.
	if k.realm.Realm().Boundary.DeclaresNoEntry() {
		return spec.AdmissionDecision{RequestID: requestID, Accepted: false,
			Reason: fmt.Sprintf("the world declared entry %q; nobody arrives", spec.EntryNone)}, nil, nil, nil
	}
	edict := k.realm.Realm().Boundary.Admission
	if reason := edictRefusalReason(edict, ark); reason != "" {
		return spec.AdmissionDecision{RequestID: requestID, Accepted: false, Reason: reason}, nil, nil, nil
	}
	if _, held := k.subjects.LeaseForRoot(ark.ContinuityRoot); held == nil {
		return spec.AdmissionDecision{RequestID: requestID, Accepted: false,
			Reason: "the continuity root already holds an active lease"}, nil, nil, nil
	}

	incarnationID := spec.IncarnationID("inc-" + requestID)
	bodyID := spec.BodyID("body-" + requestID)
	leaseID := spec.LeaseID("lease-" + requestID)
	epoch := ark.MemoryLineage.MindEpochID
	sealed := false
	if edict.MemoryMode == spec.MemorySeal {
		epoch = spec.MindEpochID("epoch-" + requestID)
		sealed = true
	}
	incarnation := spec.Incarnation{
		IncarnationID: incarnationID, SelfID: ark.SelfID,
		AionID: k.realm.Realm().Identity.AionID, BodyID: bodyID,
		LifeState: spec.LifeActive, Location: edict.EntranceAnchor,
		MindEpochID: epoch, CreatedBy: "",
	}
	lease := spec.IncarnationLease{
		LeaseID: leaseID, ContinuityRoot: ark.ContinuityRoot,
		IncarnationID: incarnationID, State: spec.LeaseActive,
	}
	decision := spec.AdmissionDecision{
		RequestID: requestID, Accepted: true,
		DestinationIncarnation: &incarnation,
		Lease:                  &lease,
		MindEpochID:            &epoch,
		ImportedMemorySealed:   sealed,
	}
	archetype := edict.DestinationArchetype
	effects := &subjectEffects{incarnation: &incarnation, lease: &lease, body: &bodyID, archetype: &archetype}
	return decision, effects, k.bodyFacts(archetype, edict.EntranceAnchor, bodyID), nil
}

func prospectiveAdmission(effects *subjectEffects) *genesis.ProspectiveAdmission {
	if effects == nil || effects.body == nil || effects.archetype == nil {
		return nil
	}
	return &genesis.ProspectiveAdmission{
		Entity:    spec.EntityID(*effects.body),
		Archetype: *effects.archetype,
	}
}

// bodyFacts renders the destination archetype's required components with the
// ontology defaults, placed at the entrance anchor.
func (k *Kernel) bodyFacts(archetype spec.ArchetypeID, anchor spec.LocationID, bodyID spec.BodyID) map[string]any {
	realm := k.realm.Realm()
	facts := make(map[string]any)
	for _, declaration := range realm.Ontology.Archetypes {
		if declaration.ArchetypeID != archetype {
			continue
		}
		for _, component := range declaration.Required {
			defaultValue := ontologyDefault(realm, component)
			if component == "location" {
				defaultValue = string(anchor)
			}
			if component == "life-state" {
				defaultValue = string(spec.LifeActive)
			}
			facts["entities."+string(bodyID)+"."+string(component)] = defaultValue
		}
	}
	return facts
}

// requestIdentitySafe answers whether a request identity may name the
// incarnation, body, and lease the admission derives from it. Those derived
// names must speak the canonical address grammar, which admits letters,
// digits, hyphens, and underscores — a dot or a colon in a request would
// break every address its body stands under. The identity must also fit
// inside spec.MaxRequestIDBytes; the bound is counted in bytes, not runes.
// Emptiness is not judged here: each door refuses a nameless request on
// its own path. The refusal here is a recorded decision, never a deep
// state failure.
func requestIdentitySafe(requestID string) bool {
	if len(requestID) > spec.MaxRequestIDBytes {
		return false
	}
	for _, character := range requestID {
		switch {
		case character >= 'a' && character <= 'z':
		case character >= 'A' && character <= 'Z':
		case character >= '0' && character <= '9':
		case character == '-' || character == '_':
		default:
			return false
		}
	}
	return true
}

func ontologyDefault(realm spec.Realm, component spec.ComponentID) any {
	for _, declaration := range realm.Ontology.Components {
		if declaration.ComponentID == component {
			decoder := json.NewDecoder(bytes.NewReader(declaration.Default))
			decoder.UseNumber()
			var value any
			if err := decoder.Decode(&value); err != nil {
				return nil
			}
			if number, ok := value.(json.Number); ok {
				if integer, err := number.Int64(); err == nil {
					return integer
				}
			}
			return value
		}
	}
	return nil
}

// edictRefusalReason answers why an envelope is refused, or the empty string
// when every edict surface admits it.
func edictRefusalReason(edict spec.AdmissionEdict, ark spec.Ark) string {
	if len(edict.AllowedOriginAions) > 0 {
		allowed := false
		for _, aion := range edict.AllowedOriginAions {
			if aion == ark.OriginAion {
				allowed = true
			}
		}
		if !allowed {
			return fmt.Sprintf("origin aion %q is not admitted", ark.OriginAion)
		}
	}
	for _, capability := range ark.Capabilities {
		if !containsCapability(edict.AllowedCapabilities, capability) {
			return fmt.Sprintf("capability %q is not admitted", capability)
		}
	}
	for _, credential := range ark.Credentials {
		if !containsKind(edict.CredentialKinds, credential.Kind) {
			return fmt.Sprintf("credential kind %q is not admitted", credential.Kind)
		}
	}
	for _, artifact := range ark.PortableArtifacts {
		switch edict.ArtifactPolicy.Mode {
		case "none":
			return fmt.Sprintf("artifact %q is not admitted", artifact.ArtifactID)
		case "allow-list":
			if !containsKind(edict.ArtifactPolicy.AllowedKinds, artifact.Kind) {
				return fmt.Sprintf("artifact kind %q is not admitted", artifact.Kind)
			}
		}
	}
	switch edict.MemoryMode {
	case spec.MemoryReject:
		return "the aion refuses imported memory"
	}
	return ""
}

func containsCapability(capabilities []spec.CapabilityID, wanted spec.CapabilityID) bool {
	for _, capability := range capabilities {
		if capability == wanted {
			return true
		}
	}
	return false
}

func containsKind(kinds []string, wanted string) bool {
	for _, kind := range kinds {
		if kind == wanted {
			return true
		}
	}
	return false
}

// verifyEnvelopeSeal recomputes the envelope hash over the canonical envelope
// with its own hash field zeroed; a tampered envelope never reaches an edict.
func verifyEnvelopeSeal(ark spec.Ark) error {
	sealed := ark
	sealed.EnvelopeHash = ""
	rendered, err := spec.CanonicalBytes(sealed)
	if err != nil {
		return fmt.Errorf("kernel: envelope cannot be rendered: %w", err)
	}
	digest, err := spec.CanonicalDigest(rendered)
	if err != nil {
		return fmt.Errorf("kernel: envelope cannot be sealed: %w", err)
	}
	if digest != ark.EnvelopeHash {
		return fmt.Errorf("kernel: envelope hash does not seal the envelope")
	}
	return nil
}

// applySubjectEffects applies the prospective store changes to the
// authoritative subject store. The caller must hold the kernel seal and have
// verified the receipts that authorize them.
func (k *Kernel) applySubjectEffects(effects *subjectEffects, eventID spec.EventID, position spec.LedgerPosition) error {
	if effects == nil {
		return nil
	}
	if effects.subject != nil {
		subject := *effects.subject
		if subject.CreatedBy == "" {
			subject.CreatedBy = eventID
		}
		if err := k.subjects.ApplySubject(eventID, subject); err != nil {
			return err
		}
	}
	if effects.incarnation != nil {
		incarnation := *effects.incarnation
		if incarnation.CreatedBy == "" {
			incarnation.CreatedBy = eventID
		}
		if err := k.subjects.ApplyIncarnation(eventID, incarnation); err != nil {
			return err
		}
	}
	if effects.lease != nil {
		lease := *effects.lease
		lease.AcquiredAt = position
		lease.AcquiredBy = eventID
		if err := k.subjects.AcquireLease(lease); err != nil {
			return err
		}
	}
	if effects.release != nil {
		if err := k.subjects.ReleaseLease(*effects.release, eventID, position); err != nil {
			return err
		}
	}
	return nil
}

// subjectEffectsForPreview applies the effects to a snapshot so the
// prospective checkpoint seals the state that will stand after the deed.
func (k *Kernel) subjectsCheckpointWith(effects *subjectEffects, eventID spec.EventID, position spec.LedgerPosition) ([]byte, error) {
	if effects == nil {
		return k.subjects.Checkpoint()
	}
	shadow := k.subjects.Snapshot()
	if effects.subject != nil {
		subject := *effects.subject
		if subject.CreatedBy == "" {
			subject.CreatedBy = eventID
		}
		if err := shadow.ApplySubject(eventID, subject); err != nil {
			return nil, err
		}
	}
	if effects.incarnation != nil {
		incarnation := *effects.incarnation
		if incarnation.CreatedBy == "" {
			incarnation.CreatedBy = eventID
		}
		if err := shadow.ApplyIncarnation(eventID, incarnation); err != nil {
			return nil, err
		}
	}
	if effects.lease != nil {
		lease := *effects.lease
		lease.AcquiredAt = position
		lease.AcquiredBy = eventID
		if err := shadow.AcquireLease(lease); err != nil {
			return nil, err
		}
	}
	if effects.release != nil {
		if err := shadow.ReleaseLease(*effects.release, eventID, position); err != nil {
			return nil, err
		}
	}
	return shadow.Checkpoint()
}

var _ = genesis.ErrLeaseHeld
