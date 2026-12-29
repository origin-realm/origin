package metron

// The checked-in aion.json owns the complete First Measure declaration.
// Each fresh trial changes only the case-dependent defaults and initial
// facts. The case is ordinary world content; only the probe law reads it.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// The official family and display name. METRON remains a proposed display
// name; the hex serial is the working official-family identity.
const (
	AionID          = "metron.pre-test-0x00000001"
	DisplayName     = "METRON / First Measure"
	ProtocolVersion = "0.1.5"
	WorldVersion    = "0.1.0"
)

// Declared identities.
const (
	Creator     = spec.SelfID("self.metron.creator")
	ResearcherA = spec.SelfID("self.metron.researcher.alpha")
	ResearcherB = spec.SelfID("self.metron.researcher.beta")

	CreatorIncarnation     = spec.IncarnationID("incarnation.metron.creator")
	CreatorMindEpoch       = spec.MindEpochID("mind.metron.creator")
	ResearcherAIncarnation = spec.IncarnationID("incarnation.metron.researcher.alpha")
	ResearcherAMindEpoch   = spec.MindEpochID("mind.metron.researcher.alpha")
	ResearcherBIncarnation = spec.IncarnationID("incarnation.metron.researcher.beta")
	ResearcherBMindEpoch   = spec.MindEpochID("mind.metron.researcher.beta")

	CreatorBody     = spec.EntityID("metron-creator-body")
	ResearcherABody = spec.EntityID("metron-lab-alpha")
	RequestBoard    = spec.EntityID("metron-request-board")
	Oracle          = spec.EntityID("metron-oracle")
	Laboratory      = spec.LocationID("metron-laboratory")

	CreatorProfile     = spec.ProfileID("creator-gaze")
	ResearcherAProfile = spec.ProfileID("researcher-a-gaze")
	ResearcherBProfile = spec.ProfileID("researcher-b-gaze")
)

// Law, verb and transform names.
const (
	Implementation      = "metron/world-v1"
	IdentityTransform   = "metron/identity-v1"
	LabTransform        = "metron/lab-v1"
	PublishVerb         = spec.VerbID("publish-request")
	ObserveVerb         = spec.VerbID("observe")
	PrepareVerb         = spec.VerbID("prepare")
	ProbeVerb           = spec.VerbID("probe")
	WaitVerb            = spec.VerbID("wait")
	ReportVerb          = spec.VerbID("report")
	PublishLaw          = spec.LawID("law.metron.publish-request")
	ObserveLaw          = spec.LawID("law.metron.observe")
	PrepareLaw          = spec.LawID("law.metron.prepare")
	ProbeLaw            = spec.LawID("law.metron.probe")
	WaitLaw             = spec.LawID("law.metron.wait")
	ReportLaw           = spec.LawID("law.metron.report")
	AdmissionPolicy     = "metron.admission.v1"
	AdmissionID         = "researcher-b-entry"
	AdmissionCredential = "metron-admission-v1"
	AdmissionCapability = spec.CapabilityID("act.cross")
)

// Fact paths.
const (
	RequestPath      = "entities.metron-request-board.request"
	RequestIDPath    = "entities.metron-request-board.request_id"
	AuthorPath       = "entities.metron-request-board.author"
	PublishedPath    = "entities.metron-request-board.published"
	SecretPath       = "entities.metron-oracle.secret"
	LabPath          = "subject.lab"
	ObservationsPath = "subject.observations"
	SelfIDPath       = "subject.self-id"
	LifeStatePath    = "subject.life-state"
)

// LawSurfaces returns the exact union surface for the one world law.
func LawSurfaces() (reads, writes []string) {
	reads = []string{
		SecretPath,
		RequestPath,
		RequestIDPath,
		LabPath,
		LifeStatePath,
		ObservationsPath,
		SelfIDPath,
	}
	writes = []string{
		AuthorPath,
		PublishedPath,
		RequestPath,
		RequestIDPath,
		LabPath,
		ObservationsPath,
	}
	return reads, writes
}

func raw(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

// Bind to this edition, not to the current contents of an editable file.
// Summoning checks the self-seal; the independent pin also rejects a
// correctly resealed but different set of laws, order or initial facts.
var firstMeasure = sync.OnceValues(func() (*genesis.SummonedRealm, error) {
	registry, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	original, err := genesis.SummonRealm(canonicalWorld, registry)
	if err != nil {
		return nil, err
	}
	if original.ContentHash() != "sha256:f6e7416f00dfcb82ab9aec2ee9a339c3b86cb20cbaf0a9d44a9678a13bb4b8c5" {
		return nil, fmt.Errorf("metron: unexpected First Measure edition")
	}
	return original, nil
})

// Template builds an independently editable declaration for one fresh case.
func Template(c Case) (spec.Realm, error) {
	if !c.Valid() {
		return spec.Realm{}, fmt.Errorf("metron: hidden case is outside the declared family")
	}
	original, err := firstMeasure()
	if err != nil {
		return spec.Realm{}, err
	}
	realm := original.Realm()
	lab, secret := LabJSON(c), CaseJSON(c)
	for index := range realm.Ontology.Components {
		switch realm.Ontology.Components[index].ComponentID {
		case "lab":
			realm.Ontology.Components[index].Default = raw(lab)
		case "secret":
			realm.Ontology.Components[index].Default = raw(secret)
		}
	}
	for index := range realm.Genesis.InitialEntities {
		entity := &realm.Genesis.InitialEntities[index]
		switch entity.EntityID {
		case CreatorBody, ResearcherABody:
			entity.Components["lab"] = raw(lab)
		case Oracle:
			entity.Components["secret"] = raw(secret)
		}
	}
	if err := SealRealm(&realm); err != nil {
		return spec.Realm{}, err
	}
	return realm, nil
}

// SealRealm recomputes the genesis fact seal and the Realm content seal.
func SealRealm(realm *spec.Realm) error {
	facts := map[string]any{}
	for _, entity := range realm.Genesis.InitialEntities {
		for component, value := range entity.Components {
			canonical, err := spec.CanonicalValue(value)
			if err != nil {
				return fmt.Errorf("metron: genesis component %s.%s: %w", entity.EntityID, component, err)
			}
			facts["entities."+string(entity.EntityID)+"."+string(component)] = map[string]any{
				"value": canonical, "writer": realm.Genesis.Checkpoint.Ref, "moment": uint64(realm.Genesis.Checkpoint.At),
			}
		}
	}
	state, err := spec.CanonicalDigest(facts)
	if err != nil {
		return err
	}
	realm.Genesis.Checkpoint.StateHash = state
	content, err := spec.ComputeContentHash(*realm)
	if err != nil {
		return err
	}
	realm.Identity.ContentHash = content
	return nil
}

// DeriveScripture accepts the original declaration or another sealed
// First Measure initial trial, not a saved state or a modified rule set.
// A verified source identifies the edition; no state is carried forward.
func DeriveScripture(base []byte, c Case) ([]byte, error) {
	trial, err := Template(c)
	if err != nil {
		return nil, err
	}
	// Only exact embedded bytes can reuse firstMeasure's verification. For a
	// different transport, check both its claim and membership in the family.
	if !bytes.Equal(base, canonicalWorld) {
		previous, err := spec.DecodeRealm(base)
		if err != nil {
			return nil, err
		}
		if err := spec.VerifyContentHash(*previous); err != nil {
			return nil, err
		}
		priorCase, err := HiddenCase(*previous)
		if err != nil {
			return nil, err
		}
		expected, err := Template(priorCase)
		if err != nil {
			return nil, err
		}
		if expected.Identity.ContentHash != previous.Identity.ContentHash {
			return nil, fmt.Errorf("metron: base is not a First Measure initial trial")
		}
	}
	return spec.CanonicalBytes(trial)
}

// CanonicalScripture returns the checked-in canonical world bytes.
func CanonicalScripture() []byte { return append([]byte(nil), canonicalWorld...) }

// HiddenCase reads the hidden case from one admitted Realm declaration.
func HiddenCase(realm spec.Realm) (Case, error) {
	for _, entity := range realm.Genesis.InitialEntities {
		if entity.EntityID != Oracle {
			continue
		}
		value, present := entity.Components["secret"]
		if !present {
			return Case{}, fmt.Errorf("metron: oracle entity carries no secret")
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return Case{}, fmt.Errorf("metron: oracle secret is not text: %w", err)
		}
		return ParseCase(text)
	}
	return Case{}, fmt.Errorf("metron: world declares no oracle entity")
}
