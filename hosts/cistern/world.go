// Package cistern is a small author-owned world driven by model-resident
// attempts through ORIGIN's exported APIs.
package cistern

import (
	"encoding/json"

	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/cistern"
)

const (
	AionID  spec.RealmID = "hosted.author.model-resident-cistern"
	AionRun              = rules.AionRun

	Keeper      spec.EntityID   = "cistern-keeper"
	KeeperSelf                  = rules.KeeperSelf
	CisternRoom spec.LocationID = "cistern-room"

	KeeperIncarnation = rules.KeeperIncarnation
	KeeperMind        = rules.KeeperMind

	AdjustImplementation = rules.AdjustImplementation
	WaitImplementation   = "cistern/wait-v1"
	IdentityTransform    = "cistern/integer-identity-v1"

	VerbFill     = rules.VerbFill
	VerbDrain    = rules.VerbDrain
	VerbWait     = rules.VerbWait
	VerbOverfill = rules.VerbOverfill

	LawFill     spec.LawID = "law.cistern.fill"
	LawDrain    spec.LawID = "law.cistern.drain"
	LawWait     spec.LawID = "law.cistern.wait"
	LawOverfill spec.LawID = "law.cistern.overfill"

	LevelPath    = "entities.cistern-keeper.level"
	CapacityPath = "entities.cistern-keeper.capacity"
	TargetPath   = "entities.cistern-keeper.target"
	FillsPath    = "entities.cistern-keeper.fills"
	DrainsPath   = "entities.cistern-keeper.drains"
	WaitsPath    = "entities.cistern-keeper.waits"

	SubjectLevelPath    = rules.SubjectLevelPath
	SubjectCapacityPath = "subject.capacity"
	SubjectFillsPath    = "subject.fills"
	SubjectDrainsPath   = "subject.drains"
	SubjectWaitsPath    = "subject.waits"

	InitialLevel = rules.InitialLevel
	Capacity     = rules.Capacity
	Target       = rules.Target
	MomentBudget = rules.MomentBudget
	ClockEnd     = rules.ClockEnd
)

// ChoiceOrder returns the uninterrupted deterministic fixture.
func ChoiceOrder() []string {
	return rules.ChoiceOrder()
}

// Realm is the unsealed authored declaration.
func Realm() spec.Realm {
	visible := spec.VisibilityEdict{
		Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
		PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureDisclosed,
		Audience: "resident",
	}
	zero := int64(0)
	maximum := Capacity
	return spec.Realm{
		Identity: spec.IdentityDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			AionID:          AionID, Name: "The Six-Moment Cistern", Version: "0.1.0",
			ProtocolVersion: spec.ProtocolVersionAbsence, HashAlgorithm: "sha256-v1",
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Checkpoint:      spec.GenesisCheckpoint{Ref: "checkpoint.cistern.genesis", At: 0, Provenance: "authored-model-resident-example"},
			EntranceAnchors: []spec.LocationID{CisternRoom}, SeedCommitment: spec.ZeroDigest,
			InitialEntities: []spec.InitialEntity{{
				EntityID: Keeper, Archetype: "cistern-keeper", Location: CisternRoom,
				Components: map[spec.ComponentID]json.RawMessage{
					"location": json.RawMessage(`"cistern-room"`), "life-state": json.RawMessage(`"active"`),
					"level": json.RawMessage(`4`), "capacity": json.RawMessage(`10`), "target": json.RawMessage(`6`),
					"fills": json.RawMessage(`0`), "drains": json.RawMessage(`0`), "waits": json.RawMessage(`0`),
				},
				Provenance: "genesis",
			}},
			Residents: []spec.DeclaredResident{{
				SelfID: KeeperSelf, IncarnationID: KeeperIncarnation, MindEpochID: KeeperMind,
				EntityID: Keeper, ProfileID: "cistern-keeper",
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Components: []spec.ComponentDeclaration{
				{ComponentID: "location", Kind: spec.ValueID, Default: json.RawMessage(`"cistern-room"`)},
				{ComponentID: "life-state", Kind: spec.ValueString, Enum: []string{"active"}, Default: json.RawMessage(`"active"`)},
				{ComponentID: "level", Kind: spec.ValueInt, Minimum: &zero, Maximum: &maximum, Default: json.RawMessage(`4`)},
				{ComponentID: "capacity", Kind: spec.ValueInt, Minimum: &zero, Maximum: &maximum, Default: json.RawMessage(`10`)},
				{ComponentID: "target", Kind: spec.ValueInt, Minimum: &zero, Maximum: &maximum, Default: json.RawMessage(`6`)},
				{ComponentID: "fills", Kind: spec.ValueInt, Minimum: &zero, Default: json.RawMessage(`0`)},
				{ComponentID: "drains", Kind: spec.ValueInt, Minimum: &zero, Default: json.RawMessage(`0`)},
				{ComponentID: "waits", Kind: spec.ValueInt, Minimum: &zero, Default: json.RawMessage(`0`)},
			},
			Archetypes: []spec.ArchetypeDeclaration{{
				ArchetypeID: "cistern-keeper",
				Required:    []spec.ComponentID{"capacity", "drains", "fills", "level", "life-state", "location", "target", "waits"},
			}},
		},
		Space: spec.SpaceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Unit: "millimetre",
			Locations: []spec.LocationDeclaration{{LocationID: CisternRoom, Anchor: spec.Coordinate{}}},
		},
		Verbs: spec.VerbsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Verbs: []spec.VerbDeclaration{
				residentAmountVerb(VerbFill, LawFill), residentAmountVerb(VerbDrain, LawDrain),
				{
					VerbID: VerbWait, TargetKind: "none",
					Origins:      []spec.IntentOrigin{spec.OriginResidentWill, spec.OriginWorldDriver},
					GoverningLaw: LawWait, Capability: "act.cistern.wait", TemporalMode: "instant",
				},
				residentAmountVerb(VerbOverfill, LawOverfill),
			},
		},
		Laws: spec.LawsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Laws: []spec.LawDeclaration{
				adjustLaw(LawFill, VerbFill, SubjectFillsPath, spec.Clause{Op: "lte", Path: SubjectLevelPath, Value: json.RawMessage(`{"from":"subject.capacity"}`)}),
				adjustLaw(LawDrain, VerbDrain, SubjectDrainsPath, spec.Clause{Op: "gte", Path: SubjectLevelPath, Value: json.RawMessage(`0`)}),
				{
					LawID: LawWait, Version: "0.1.0", Implementation: WaitImplementation, Governs: []spec.VerbID{VerbWait},
					Reads: []string{SubjectWaitsPath}, Writes: []string{SubjectWaitsPath}, Precondition: spec.Clause{Op: "true"},
					Effects:    []spec.Effect{{Op: "add", Path: SubjectWaitsPath, Value: json.RawMessage(`1`)}},
					Invariants: []spec.Clause{{Op: "gte", Path: SubjectWaitsPath, Value: json.RawMessage(`0`)}},
				},
				adjustLaw(LawOverfill, VerbOverfill, SubjectFillsPath, spec.Clause{Op: "lte", Path: SubjectLevelPath, Value: json.RawMessage(`{"from":"subject.capacity"}`)}),
			},
		},
		Time: spec.TimeDeclaration{
			DeclarationMark:   spec.DeclarationMark{Semantic: true},
			Clock:             spec.WorldClock{Unit: "second", Nanoseconds: 1_000_000_000, Start: 0, End: ClockEnd},
			EntryWindows:      []spec.MomentRange{{Start: 0, End: 0}},
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: "cistern", Start: 0, End: ClockEnd, CheckpointRef: "checkpoint.cistern.genesis"}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "exact", Start: 0, End: ClockEnd, StepMoments: 1, Resolution: "cistern"}},
			LawEpochs: []spec.LawEpoch{{
				LawEpochID: "law-epoch.cistern", Start: 0,
				LawVersions: map[spec.LawID]string{LawFill: "0.1.0", LawDrain: "0.1.0", LawWait: "0.1.0", LawOverfill: "0.1.0"},
			}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Chance: spec.ChanceNone,
			Drivers: []spec.DriverDeclaration{{
				DriverID: "driver.cistern.inert", Origin: spec.OriginWorldDriver, Priority: 0,
				Cadence: 1, Trigger: spec.Clause{Op: "false"}, Emits: VerbWait,
			}},
		},
		Observation: spec.GazeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Profiles: []spec.GazeProfile{{
				ProfileID: "cistern-keeper", Channels: []string{"presence"}, RangeMM: 0,
				Fields: []spec.GazeField{
					gaze("level", LevelPath, visible), gaze("capacity", CapacityPath, visible), gaze("target", TargetPath, visible),
					gaze("fills", FillsPath, visible), gaze("drains", DrainsPath, visible), gaze("waits", WaitsPath, visible),
				},
			}},
			MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeNone, RequiresReceipt: false},
		},
		Lifecycle: spec.DestinyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Terminal: spec.TerminalNone, InitialState: spec.LifeActive,
		},
		Boundary: spec.ThresholdDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Admission: spec.AdmissionEdict{
				PolicyID: "cistern", MemoryMode: spec.MemorySeal,
				ArtifactPolicy:       spec.ArtifactAdmissionEdict{Mode: "none"},
				DestinationArchetype: "cistern-keeper", DestinationProfile: "cistern-keeper",
				EntranceAnchor: CisternRoom, CreateLocalBody: true, RequireExclusiveLease: true,
			},
			Export: spec.ExportEdict{MemoryMode: spec.MemoryModeNone, LedgerMode: "lineage-attestation", BodyMode: "remain-in-aion"},
		},
		Materialization: spec.SubstanceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Substance: spec.SubstanceGenesisComplete,
			TemporaryState: spec.TemporaryStateEdict{Discardable: true},
		},
	}
}

func residentAmountVerb(verb spec.VerbID, law spec.LawID) spec.VerbDeclaration {
	return spec.VerbDeclaration{
		VerbID: verb, Arguments: []spec.ArgumentDeclaration{{Name: "amount", Kind: spec.ValueInt, Required: true}},
		TargetKind: "none", Origins: []spec.IntentOrigin{spec.OriginResidentWill},
		GoverningLaw: law, Capability: spec.CapabilityID("act.cistern." + string(verb)), TemporalMode: "instant",
	}
}

func adjustLaw(law spec.LawID, verb spec.VerbID, counter string, invariant spec.Clause) spec.LawDeclaration {
	return spec.LawDeclaration{
		LawID: law, Version: "0.1.0", Implementation: AdjustImplementation, Governs: []spec.VerbID{verb},
		Reads: []string{SubjectLevelPath, SubjectCapacityPath, counter}, Writes: []string{SubjectLevelPath, counter},
		Precondition: spec.Clause{Op: "true"},
		Effects: []spec.Effect{
			{Op: "set", Path: SubjectLevelPath, Value: json.RawMessage(`{"from":"` + AdjustImplementation + `"}`)},
			{Op: "add", Path: counter, Value: json.RawMessage(`1`)},
		},
		Invariants: []spec.Clause{invariant},
	}
}

func gaze(name, path string, visible spec.VisibilityEdict) spec.GazeField {
	return spec.GazeField{Name: name, SourcePath: path, Transform: IdentityTransform, Visibility: visible}
}

// Scripture seals the genesis state and then the realm bytes.
func Scripture(realm spec.Realm) ([]byte, error) {
	stateHash, err := genesisStateHash(realm)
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

func genesisStateHash(realm spec.Realm) (spec.Hash, error) {
	writer := string(realm.Genesis.Checkpoint.Ref)
	rendered := make(map[string]any)
	for _, entity := range realm.Genesis.InitialEntities {
		for component, raw := range entity.Components {
			value, err := spec.CanonicalValue(raw)
			if err != nil {
				return "", err
			}
			rendered["entities."+string(entity.EntityID)+"."+string(component)] = map[string]any{
				"value": value, "writer": writer, "moment": uint64(realm.Genesis.Checkpoint.At),
			}
		}
	}
	return spec.CanonicalDigest(rendered)
}
