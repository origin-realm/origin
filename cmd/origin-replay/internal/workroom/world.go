package workroom

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	aionID       spec.RealmID = "origin.app.workroom"
	runID        spec.RunID   = "workroom-history"
	book                      = "workroom-history"
	majorVersion              = "2"
	version                   = majorVersion + ".0.0"
	// Observation declarations derive their binding version from this suffix.
	versionSuffix = "-v" + majorVersion
	progressPath  = "entities.desk.progress"
	rosterPath    = "entities.desk.roster"
	progressView  = book + "/progress" + versionSuffix
)

const (
	commission   spec.VerbID = "commission"
	inspect      spec.VerbID = "inspect"
	plan         spec.VerbID = "plan"
	approve      spec.VerbID = "approve"
	claim        spec.VerbID = "claim"
	activity     spec.VerbID = "activity"
	submit       spec.VerbID = "submit"
	deliver      spec.VerbID = "deliver"
	requestWrite spec.VerbID = "request-write"
	adopt        spec.VerbID = "adopt"
	abandon      spec.VerbID = "abandon"
)

// Summon a sealed, executable world, not just a schema. Participant standings
// are local references to names in the source ledger, not model identities.
func summon(names []string) (*kernel.HostedRealm, map[string]spec.DeclaredResident, error) {
	const roomID = "workroom"
	mark := spec.DeclarationMark{Semantic: true}
	room := json.RawMessage(`"workroom"`)
	active := json.RawMessage(`"active"`)
	initialProgress := json.RawMessage(`{"Seq":0,"Phase":"","Worker":"","Pieces":0}`)
	end := spec.WorldMoment(maxRecords - 1)
	r := spec.Realm{
		Identity: spec.IdentityDeclaration{
			DeclarationMark: mark, AionID: aionID, Name: "Workroom history", Version: version,
			ProtocolVersion: spec.ProtocolVersionVacancy, Rulebook: book, HashAlgorithm: "sha256-v1",
			RulebookBinding: &spec.RulebookBinding{Version: version, Surface: []string{"recorded-work"}},
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: mark, Checkpoint: spec.GenesisCheckpoint{Ref: "checkpoint.genesis", Provenance: "app-workroom-history"},
			EntranceAnchors: []spec.LocationID{roomID}, SeedCommitment: spec.ZeroDigest,
			InitialEntities: []spec.InitialEntity{{
				EntityID: "desk", Archetype: "desk", Location: roomID, Provenance: "genesis",
				Components: map[spec.ComponentID]json.RawMessage{"location": room, "progress": initialProgress},
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: mark,
			Components: []spec.ComponentDeclaration{
				{ComponentID: "location", Kind: spec.ValueID, Default: room},
				{ComponentID: "life-state", Kind: spec.ValueString, Default: active, Enum: []string{"active"}},
				{ComponentID: "progress", Kind: spec.ValueObject, Default: initialProgress},
				{ComponentID: "roster", Kind: spec.ValueObject, Default: json.RawMessage(`{}`)},
			},
			Archetypes: []spec.ArchetypeDeclaration{
				{ArchetypeID: "desk", Required: []spec.ComponentID{"location", "progress", "roster"}},
				{ArchetypeID: "participant", Required: []spec.ComponentID{"location", "life-state"}},
			},
		},
		Space: spec.SpaceDeclaration{DeclarationMark: mark, Unit: "millimetre", Locations: []spec.LocationDeclaration{{LocationID: roomID}}},
		Verbs: spec.VerbsDeclaration{DeclarationMark: mark},
		Laws:  spec.LawsDeclaration{DeclarationMark: mark},
		Time: spec.TimeDeclaration{
			DeclarationMark: mark, Clock: spec.WorldClock{Unit: "turn", Nanoseconds: 1, End: end},
			EntryWindows:      []spec.MomentRange{{End: 0}},
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: roomID, End: end, CheckpointRef: "checkpoint.genesis"}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "exact", End: end, StepMoments: 1, Resolution: roomID}},
			LawEpochs:         []spec.LawEpoch{{LawEpochID: "workroom" + versionSuffix, LawVersions: map[spec.LawID]string{}}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: mark, Chance: spec.ChanceNone,
			// The declaration format requires a driver. Its false trigger
			// means only supplied historical actions may enter this run.
			Drivers: []spec.DriverDeclaration{{DriverID: "dormant", Origin: spec.OriginWorldDriver, Cadence: 1, Trigger: spec.Clause{Op: "false"}, Emits: activity}},
		},
		Lifecycle: spec.DestinyDeclaration{DeclarationMark: mark, Terminal: spec.TerminalNone, InitialState: spec.LifeActive},
		Boundary: spec.ThresholdDeclaration{DeclarationMark: mark, Entry: spec.EntryNone,
			Export: spec.ExportEdict{MemoryMode: spec.MemoryModeNone, LedgerMode: "lineage-attestation", BodyMode: "remain-in-aion"}},
		Materialization: spec.SubstanceDeclaration{DeclarationMark: mark, Substance: spec.SubstanceGenesisComplete, TemporaryState: spec.TemporaryStateEdict{Discardable: true}},
	}
	zero := int64(0)
	r.Observation = spec.GazeDeclaration{DeclarationMark: mark, MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeNone}}
	seats := make(map[string]spec.DeclaredResident, len(names))
	roster := make(map[spec.SelfID]string, len(names))
	for i, name := range names {
		id := fmt.Sprintf("participant-%d", i+1)
		seat := spec.DeclaredResident{EntityID: spec.EntityID(id), SelfID: spec.SelfID("self." + id),
			IncarnationID: spec.IncarnationID("body." + id), MindEpochID: spec.MindEpochID("mind." + id), ProfileID: spec.ProfileID("profile." + id)}
		r.Observation.Profiles = append(r.Observation.Profiles, spec.GazeProfile{
			ProfileID: seat.ProfileID, Channels: []string{"presence"}, ExposureDeltaMK: &zero,
			Fields: []spec.GazeField{{Name: "progress", SourcePath: progressPath, Transform: progressView,
				Visibility: spec.VisibilityEdict{Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
					PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureDisclosed, Audience: spec.AudienceResident}}},
		})
		seats[name] = seat
		roster[seat.SelfID] = name
		r.Genesis.Residents = append(r.Genesis.Residents, seat)
		r.Genesis.InitialEntities = append(r.Genesis.InitialEntities, spec.InitialEntity{
			EntityID: seat.EntityID, Archetype: "participant", Location: roomID, Provenance: "genesis",
			Components: map[spec.ComponentID]json.RawMessage{"location": room, "life-state": active},
		})
	}
	labels, err := json.Marshal(roster)
	if err != nil {
		return nil, nil, err
	}
	r.Genesis.InitialEntities[0].Components["roster"] = labels

	offers := []genesis.HostBinding{{Kind: genesis.HostTransform, Implementation: progressView, Version: version, Reads: []string{progressPath}}}
	bindings := kernel.RuntimeBindings{
		Laws:       make(map[string]genesis.LawImplementation),
		Transforms: map[string]genesis.ObservationTransform{progressView: func(i genesis.ObservationInvocation) (any, error) { return i.Value, nil }},
	}
	for _, action := range []spec.VerbID{commission, inspect, plan, approve, claim, activity, submit, deliver, requestWrite, adopt, abandon} {
		law := spec.LawID("law." + action)
		implementation := book + "/" + string(action) + versionSuffix
		reads, writes := []string{progressPath, rosterPath}, []string{progressPath}
		origins := []spec.IntentOrigin{spec.OriginResidentWill}
		if action == activity {
			origins = append(origins, spec.OriginWorldDriver)
		}
		r.Verbs.Verbs = append(r.Verbs.Verbs, spec.VerbDeclaration{
			VerbID: action, TargetKind: "none", Origins: origins, GoverningLaw: law, TemporalMode: "instant",
			Capability: spec.CapabilityID("act." + action),
			Arguments:  []spec.ArgumentDeclaration{{Name: "record", Kind: spec.ValueObject, Required: true}},
		})
		computed, err := json.Marshal(map[string]string{"from": implementation})
		if err != nil {
			return nil, nil, err
		}
		r.Laws.Laws = append(r.Laws.Laws, spec.LawDeclaration{
			LawID: law, Version: version, Implementation: implementation, Governs: []spec.VerbID{action},
			Reads: reads, Writes: writes, Precondition: spec.Clause{Op: "true"},
			Effects: []spec.Effect{{Op: "set", Path: progressPath, Value: computed}},
		})
		r.Time.LawEpochs[0].LawVersions[law] = version
		offers = append(offers, genesis.HostBinding{Kind: genesis.HostLaw, Implementation: implementation, Version: version, Reads: reads, Writes: writes})
		bindings.Laws[implementation] = adjudicate
	}
	for i := range offers {
		digest, err := genesis.SealHostBinding(offers[i])
		if err != nil {
			return nil, nil, err
		}
		offers[i].Digest = digest
	}
	registry, err := genesis.NewHostRegistry(offers...)
	if err != nil {
		return nil, nil, err
	}
	hostBook := genesis.HostBook{Name: book, Version: version, Surface: []string{"recorded-work"}}
	hostBook.Digest, err = genesis.SealHostBook(hostBook)
	if err != nil {
		return nil, nil, err
	}
	registry, err = registry.OfferBooks(hostBook)
	if err != nil {
		return nil, nil, err
	}
	host, err := kernel.NewHost(registry, bindings)
	if err != nil {
		return nil, nil, err
	}
	document, err := genesis.SealAuthoredScripture(r)
	if err != nil {
		return nil, nil, err
	}
	world, err := host.Summon(document)
	return world, seats, err
}
