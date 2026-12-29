// Package reservoir provides the authored two-resident reservoir world and
// its host bindings for offline lifecycle runs.
package reservoir

import (
	"encoding/json"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	AionID  spec.RealmID = "hosted.author.resident-lifecycle"
	AionRun spec.RunID   = "run-resident-lifecycle"

	Keeper        spec.EntityID   = "reservoir-keeper"
	KeeperSelf    spec.SelfID     = "self.reservoir.keeper"
	ReservoirRoom spec.LocationID = "reservoir-room"

	KeeperIncarnation spec.IncarnationID = "incarnation.reservoir.keeper"
	KeeperMind        spec.MindEpochID   = "mind.reservoir.keeper"

	AdjustImplementation = "reservoir/adjust-v1"
	WaitImplementation   = "reservoir/wait-v1"
	IdentityTransform    = "reservoir/integer-identity-v1"

	VerbFill     spec.VerbID = "fill"
	VerbDrain    spec.VerbID = "drain"
	VerbWait     spec.VerbID = "wait"
	VerbOverfill spec.VerbID = "overfill"

	LawFill     spec.LawID = "law.reservoir.fill"
	LawDrain    spec.LawID = "law.reservoir.drain"
	LawWait     spec.LawID = "law.reservoir.wait"
	LawOverfill spec.LawID = "law.reservoir.overfill"

	LevelPath    = "subject.level"
	CapacityPath = "subject.capacity"
	TargetPath   = "subject.target"
	FillsPath    = "subject.fills"
	DrainsPath   = "subject.drains"
	WaitsPath    = "subject.waits"

	SubjectLevelPath    = "subject.level"
	SubjectCapacityPath = "subject.capacity"
	SubjectFillsPath    = "subject.fills"
	SubjectDrainsPath   = "subject.drains"
	SubjectWaitsPath    = "subject.waits"

	InitialLevel int64            = 4
	Capacity     int64            = 10
	Target       int64            = 5
	MomentBudget                  = 5
	ClockEnd     spec.WorldMoment = MomentBudget - 1
)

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
			AionID:          AionID, Name: "The Two-Resident Reservoir", Version: "0.1.0",
			ProtocolVersion: spec.ProtocolVersionAbsence, HashAlgorithm: "sha256-v1",
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Checkpoint:      spec.GenesisCheckpoint{Ref: "checkpoint.reservoir.genesis", At: 0, Provenance: "authored-resident-lifecycle-example"},
			EntranceAnchors: []spec.LocationID{ReservoirRoom}, SeedCommitment: spec.ZeroDigest,
			InitialEntities: []spec.InitialEntity{{
				EntityID: Keeper, Archetype: "reservoir-keeper", Location: ReservoirRoom,
				Components: map[spec.ComponentID]json.RawMessage{
					"location": json.RawMessage(`"reservoir-room"`), "life-state": json.RawMessage(`"active"`),
					"level": json.RawMessage(`4`), "capacity": json.RawMessage(`10`), "target": json.RawMessage(`5`),
					"fills": json.RawMessage(`0`), "drains": json.RawMessage(`0`), "waits": json.RawMessage(`0`),
				},
				Provenance: "genesis",
			}},
			Residents: []spec.DeclaredResident{{
				SelfID: KeeperSelf, IncarnationID: KeeperIncarnation, MindEpochID: KeeperMind,
				EntityID: Keeper, ProfileID: "reservoir-keeper",
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Components: []spec.ComponentDeclaration{
				{ComponentID: "location", Kind: spec.ValueID, Default: json.RawMessage(`"reservoir-room"`)},
				{ComponentID: "life-state", Kind: spec.ValueString, Enum: []string{"active"}, Default: json.RawMessage(`"active"`)},
				{ComponentID: "level", Kind: spec.ValueInt, Minimum: &zero, Maximum: &maximum, Default: json.RawMessage(`4`)},
				{ComponentID: "capacity", Kind: spec.ValueInt, Minimum: &zero, Maximum: &maximum, Default: json.RawMessage(`10`)},
				{ComponentID: "target", Kind: spec.ValueInt, Minimum: &zero, Maximum: &maximum, Default: json.RawMessage(`5`)},
				{ComponentID: "fills", Kind: spec.ValueInt, Minimum: &zero, Default: json.RawMessage(`0`)},
				{ComponentID: "drains", Kind: spec.ValueInt, Minimum: &zero, Default: json.RawMessage(`0`)},
				{ComponentID: "waits", Kind: spec.ValueInt, Minimum: &zero, Default: json.RawMessage(`0`)},
			},
			Archetypes: []spec.ArchetypeDeclaration{{
				ArchetypeID: "reservoir-keeper",
				Required:    []spec.ComponentID{"capacity", "drains", "fills", "level", "life-state", "location", "target", "waits"},
			}},
		},
		Space: spec.SpaceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Unit: "millimetre",
			Locations: []spec.LocationDeclaration{{LocationID: ReservoirRoom, Anchor: spec.Coordinate{}}},
		},
		Verbs: spec.VerbsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Verbs: []spec.VerbDeclaration{
				residentAmountVerb(VerbFill, LawFill), residentAmountVerb(VerbDrain, LawDrain),
				{
					VerbID: VerbWait, TargetKind: "none",
					Origins:      []spec.IntentOrigin{spec.OriginResidentWill, spec.OriginWorldDriver},
					GoverningLaw: LawWait, Capability: "act.reservoir.wait", TemporalMode: "instant",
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
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: "reservoir", Start: 0, End: ClockEnd, CheckpointRef: "checkpoint.reservoir.genesis"}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "exact", Start: 0, End: ClockEnd, StepMoments: 1, Resolution: "reservoir"}},
			LawEpochs: []spec.LawEpoch{{
				LawEpochID: "law-epoch.reservoir", Start: 0,
				LawVersions: map[spec.LawID]string{LawFill: "0.1.0", LawDrain: "0.1.0", LawWait: "0.1.0", LawOverfill: "0.1.0"},
			}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Chance: spec.ChanceNone,
			Drivers: []spec.DriverDeclaration{{
				DriverID: "driver.reservoir.inert", Origin: spec.OriginWorldDriver, Priority: 0,
				Cadence: 1, Trigger: spec.Clause{Op: "false"}, Emits: VerbWait,
			}},
		},
		Observation: spec.GazeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Profiles: []spec.GazeProfile{{
				ProfileID: "reservoir-keeper", Channels: []string{"presence"}, RangeMM: 0,
				Fields: []spec.GazeField{
					gaze("level", LevelPath, visible), gaze("capacity", CapacityPath, visible), gaze("target", TargetPath, visible),
					gaze("fills", FillsPath, visible), gaze("drains", DrainsPath, visible), gaze("waits", WaitsPath, visible),
				},
			}},
			MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeEncodedExperience, RequiresReceipt: true},
		},
		Lifecycle: spec.DestinyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Terminal: spec.TerminalNone, InitialState: spec.LifeActive,
		},
		Boundary: spec.ThresholdDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Admission: spec.AdmissionEdict{
				PolicyID: "reservoir", MemoryMode: spec.MemorySeal,
				ArtifactPolicy:       spec.ArtifactAdmissionEdict{Mode: "none"},
				DestinationArchetype: "reservoir-keeper", DestinationProfile: "reservoir-keeper",
				EntranceAnchor: ReservoirRoom, CreateLocalBody: true, RequireExclusiveLease: true,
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
		GoverningLaw: law, Capability: spec.CapabilityID("act.reservoir." + string(verb)), TemporalMode: "instant",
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
