// Package catchment runs the authored water-taking rules and resident experiment.
package catchment

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	AionID spec.RealmID = "hosted.author.soliii-remembered-catchment"
	RunID  spec.RunID   = "run-soliii-remembered-catchment"

	Keeper                spec.EntityID      = "catchment-keeper"
	KeeperSelf            spec.SelfID        = "self.catchment.keeper"
	KeeperIncarnation     spec.IncarnationID = "incarnation.catchment.keeper"
	KeeperMind            spec.MindEpochID   = "mind.catchment.keeper"
	CatchmentLocation     spec.LocationID    = "basalt-cove-catchment"
	ProfileID             spec.ProfileID     = "catchment-keeper"
	DriverImplementation                     = "catchment/forcing-v1"
	InspectImplementation                    = "catchment/inspect-v1"
	CollectImplementation                    = "catchment/collect-v1"
	ClearImplementation                      = "catchment/clear-v1"
	RestImplementation                       = "catchment/rest-v1"
	IdentityTransform                        = "catchment/integer-identity-v1"

	VerbForcing spec.VerbID = "catchment-forcing"
	VerbInspect spec.VerbID = "inspect"
	VerbCollect spec.VerbID = "collect"
	VerbClear   spec.VerbID = "clear"
	VerbRest    spec.VerbID = "rest"
	LawForcing  spec.LawID  = "law.catchment.forcing"
	LawInspect  spec.LawID  = "law.catchment.inspect"
	LawCollect  spec.LawID  = "law.catchment.collect"
	LawClear    spec.LawID  = "law.catchment.clear"
	LawRest     spec.LawID  = "law.catchment.rest"

	ReservePath        = "entities.catchment-keeper.reserve"
	EffortPath         = "entities.catchment-keeper.effort"
	StorePath          = "entities.catchment-keeper.store"
	ObstructionPath    = "entities.catchment-keeper.obstruction"
	ReadingPath        = "entities.catchment-keeper.reading"
	SubjectReserve     = "subject.reserve"
	SubjectEffort      = "subject.effort"
	SubjectStore       = "subject.store"
	SubjectObstruction = "subject.obstruction"
	SubjectReading     = "subject.reading"

	InitialReserve     int64            = 4
	InitialEffort      int64            = 1
	InitialStore       int64            = 2
	InitialObstruction int64            = 1
	NoReading          int64            = -1
	ReserveCap         int64            = 8
	EffortCap          int64            = 5
	StoreCap           int64            = 8
	InspectCost        int64            = 1
	CollectCost        int64            = 1
	ClearCost          int64            = 3
	CollectAmount      int64            = 2
	RestAmount         int64            = 2
	RainClear          int64            = 4
	RainObstructed     int64            = 1
	MomentBudget                        = 16
	ClockEnd           spec.WorldMoment = MomentBudget - 1
)

var RainMoments = map[spec.WorldMoment]bool{2: true, 7: true, 11: true}

func Realm() spec.Realm {
	return RealmVariant(InitialObstruction, InitialStore)
}

// RealmVariant changes only the two concealed genesis facts used by the
// hidden-state control. Both values remain inside the authored bounds.
func RealmVariant(obstruction, store int64) spec.Realm {
	if obstruction < 0 || obstruction > 1 || store < 0 || store > StoreCap {
		panic("catchment: hidden variant lies outside authored bounds")
	}
	visible := spec.VisibilityEdict{
		Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
		PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureDisclosed,
		Audience: "resident",
	}
	zero, minusOne := int64(0), int64(-1)
	obstructionJSON := json.RawMessage(fmt.Sprintf("%d", obstruction))
	storeJSON := json.RawMessage(fmt.Sprintf("%d", store))
	return spec.Realm{
		Identity: spec.IdentityDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			AionID:          AionID, Name: "The Remembered Catchment", Version: "0.1.0",
			ProtocolVersion: spec.ProtocolVersionAbsence, HashAlgorithm: "sha256-v1",
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Checkpoint: spec.GenesisCheckpoint{
				Ref: "checkpoint.catchment.genesis", At: 0,
				Provenance: "authored-soliii-pre-example",
			},
			EntranceAnchors: []spec.LocationID{CatchmentLocation},
			SeedCommitment:  spec.ZeroDigest,
			InitialEntities: []spec.InitialEntity{{
				EntityID: Keeper, Archetype: "catchment-keeper", Location: CatchmentLocation,
				Components: map[spec.ComponentID]json.RawMessage{
					"location":    json.RawMessage(`"basalt-cove-catchment"`),
					"life-state":  json.RawMessage(`"active"`),
					"reserve":     json.RawMessage(`4`),
					"effort":      json.RawMessage(`1`),
					"store":       storeJSON,
					"obstruction": obstructionJSON,
					"reading":     json.RawMessage(`-1`),
				},
				Provenance: "genesis",
			}},
			Residents: []spec.DeclaredResident{{
				SelfID: KeeperSelf, IncarnationID: KeeperIncarnation,
				MindEpochID: KeeperMind, EntityID: Keeper, ProfileID: ProfileID,
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Components: []spec.ComponentDeclaration{
				{ComponentID: "location", Kind: spec.ValueID, Default: json.RawMessage(`"basalt-cove-catchment"`)},
				{ComponentID: "life-state", Kind: spec.ValueString, Enum: []string{"active"}, Default: json.RawMessage(`"active"`)},
				{ComponentID: "reserve", Kind: spec.ValueInt, Minimum: &zero, Maximum: int64Pointer(ReserveCap), Default: json.RawMessage(`4`)},
				{ComponentID: "effort", Kind: spec.ValueInt, Minimum: &zero, Maximum: int64Pointer(EffortCap), Default: json.RawMessage(`1`)},
				{ComponentID: "store", Kind: spec.ValueInt, Minimum: &zero, Maximum: int64Pointer(StoreCap), Default: json.RawMessage(`2`)},
				{ComponentID: "obstruction", Kind: spec.ValueInt, Minimum: &zero, Maximum: int64Pointer(1), Default: json.RawMessage(`1`)},
				{ComponentID: "reading", Kind: spec.ValueInt, Minimum: &minusOne, Maximum: int64Pointer(1), Default: json.RawMessage(`-1`)},
			},
			Archetypes: []spec.ArchetypeDeclaration{{
				ArchetypeID: "catchment-keeper",
				Required:    []spec.ComponentID{"effort", "life-state", "location", "obstruction", "reading", "reserve", "store"},
			}},
		},
		Space: spec.SpaceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Unit: "millimetre",
			Locations: []spec.LocationDeclaration{{LocationID: CatchmentLocation, Anchor: spec.Coordinate{}}},
		},
		Verbs: spec.VerbsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Verbs: []spec.VerbDeclaration{
				verb(VerbForcing, LawForcing, []spec.IntentOrigin{spec.OriginWorldDriver}),
				verb(VerbInspect, LawInspect, []spec.IntentOrigin{spec.OriginResidentWill}),
				verb(VerbCollect, LawCollect, []spec.IntentOrigin{spec.OriginResidentWill}),
				verb(VerbClear, LawClear, []spec.IntentOrigin{spec.OriginResidentWill}),
				verb(VerbRest, LawRest, []spec.IntentOrigin{spec.OriginResidentWill}),
			},
		},
		Laws: spec.LawsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Laws: []spec.LawDeclaration{
				law(LawForcing, VerbForcing, DriverImplementation, []string{SubjectReserve, SubjectStore, SubjectObstruction, SubjectReading}, []string{SubjectReserve, SubjectStore, SubjectReading}),
				law(LawInspect, VerbInspect, InspectImplementation, []string{SubjectEffort, SubjectObstruction}, []string{SubjectEffort, SubjectReading}),
				law(LawCollect, VerbCollect, CollectImplementation, []string{SubjectEffort, SubjectStore, SubjectReserve}, []string{SubjectEffort, SubjectStore, SubjectReserve}),
				law(LawClear, VerbClear, ClearImplementation, []string{SubjectEffort, SubjectObstruction}, []string{SubjectEffort, SubjectObstruction}),
				law(LawRest, VerbRest, RestImplementation, []string{SubjectEffort}, []string{SubjectEffort}),
			},
		},
		Time: spec.TimeDeclaration{
			DeclarationMark:   spec.DeclarationMark{Semantic: true},
			Clock:             spec.WorldClock{Unit: "second", Nanoseconds: 1_000_000_000, Start: 0, End: ClockEnd},
			EntryWindows:      []spec.MomentRange{{Start: 0, End: 0}},
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: "catchment", Start: 0, End: ClockEnd, CheckpointRef: "checkpoint.catchment.genesis"}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "exact", Start: 0, End: ClockEnd, StepMoments: 1, Resolution: "authored moment"}},
			LawEpochs: []spec.LawEpoch{{
				LawEpochID: "law-epoch.catchment", Start: 0,
				LawVersions: map[spec.LawID]string{LawForcing: "0.1.0", LawInspect: "0.1.0", LawCollect: "0.1.0", LawClear: "0.1.0", LawRest: "0.1.0"},
			}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Chance: spec.ChanceNone,
			Drivers: []spec.DriverDeclaration{{
				DriverID: "driver.catchment.forcing", Origin: spec.OriginWorldDriver,
				Priority: 100, Cadence: 1, Trigger: spec.Clause{Op: "true"}, Emits: VerbForcing,
			}},
		},
		Observation: spec.GazeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Profiles: []spec.GazeProfile{{
				ProfileID: ProfileID, Channels: []string{"presence"}, RangeMM: 0,
				Fields: []spec.GazeField{
					gaze("reserve", ReservePath, visible),
					gaze("effort", EffortPath, visible),
					gaze("reading", ReadingPath, visible),
				},
			}},
			MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeNone, RequiresReceipt: false},
		},
		Lifecycle: spec.DestinyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Terminal:        spec.TerminalNone, InitialState: spec.LifeActive,
		},
		Boundary: spec.ThresholdDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Admission: spec.AdmissionEdict{
				PolicyID: "catchment", MemoryMode: spec.MemorySeal,
				ArtifactPolicy:       spec.ArtifactAdmissionEdict{Mode: "none"},
				DestinationArchetype: "catchment-keeper", DestinationProfile: ProfileID,
				EntranceAnchor: CatchmentLocation, CreateLocalBody: true, RequireExclusiveLease: true,
			},
			Export: spec.ExportEdict{
				MemoryMode: spec.MemoryModeNone, LedgerMode: "lineage-attestation",
				BodyMode: "remain-in-aion",
			},
		},
		Materialization: spec.SubstanceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Substance:       spec.SubstanceGenesisComplete,
			TemporaryState:  spec.TemporaryStateEdict{Discardable: true},
		},
	}
}

func verb(id spec.VerbID, governing spec.LawID, origins []spec.IntentOrigin) spec.VerbDeclaration {
	return spec.VerbDeclaration{
		VerbID: id, TargetKind: "none", Origins: origins, GoverningLaw: governing,
		Capability: spec.CapabilityID("act.catchment." + string(id)), TemporalMode: "instant",
	}
}
func law(id spec.LawID, governing spec.VerbID, implementation string, reads, writes []string) spec.LawDeclaration {
	effects := make([]spec.Effect, len(writes))
	for i, path := range writes {
		effects[i] = spec.Effect{Op: "set", Path: path, Value: json.RawMessage(`{"from":"` + implementation + `"}`)}
	}
	return spec.LawDeclaration{
		LawID: id, Version: "0.1.0", Implementation: implementation,
		Governs: []spec.VerbID{governing}, Reads: reads, Writes: writes,
		Precondition: spec.Clause{Op: "true"}, Effects: effects,
	}
}
func gaze(name, path string, visible spec.VisibilityEdict) spec.GazeField {
	return spec.GazeField{Name: name, SourcePath: path, Transform: IdentityTransform, Visibility: visible}
}
func int64Pointer(v int64) *int64 { return &v }

func Scripture(realm spec.Realm) ([]byte, error) {
	writer := string(realm.Genesis.Checkpoint.Ref)
	rendered := map[string]any{}
	for _, entity := range realm.Genesis.InitialEntities {
		for component, raw := range entity.Components {
			value, err := spec.CanonicalValue(raw)
			if err != nil {
				return nil, err
			}
			rendered["entities."+string(entity.EntityID)+"."+string(component)] = map[string]any{"value": value, "writer": writer, "moment": uint64(realm.Genesis.Checkpoint.At)}
		}
	}
	stateHash, err := spec.CanonicalDigest(rendered)
	if err != nil {
		return nil, err
	}
	realm.Genesis.Checkpoint.StateHash = stateHash
	contentHash, err := spec.ComputeContentHash(realm)
	if err != nil {
		return nil, err
	}
	realm.Identity.ContentHash = contentHash
	return json.MarshalIndent(realm, "", "  ")
}
