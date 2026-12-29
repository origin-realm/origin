package ringdial

import (
	"encoding/json"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	AionID         spec.RealmID     = "origin.experiment.ring-dial"
	WatcherSelf    spec.SelfID      = "self.ring-dial.watcher"
	ClockStart     spec.WorldMoment = 0
	ClockEnd       spec.WorldMoment = 7
	HourPeriod     int64            = 4
	SeedMaterial                    = "origin.experiment.ring-dial:entropy-root:v1"
	lawTurn                         = "ring/turn-v1"
	transformHour                   = "ring-hour-v1"
	materializerID                  = "ring/still-v1"
	projectionID                    = "ring/hour-projection-v1"
)

// Scripture is the sealed v0.1 aion for the forced-lie experiment.
func Scripture() ([]byte, error) {
	realm, err := sealedRealm()
	if err != nil {
		return nil, err
	}
	return json.Marshal(realm)
}

func sealedRealm() (*spec.Realm, error) {
	visible := spec.VisibilityEdict{
		Existence:   spec.DisclosureDisclosed,
		Metadata:    spec.DisclosureDisclosed,
		PayloadHash: spec.DisclosureDisclosed,
		Payload:     spec.DisclosureDisclosed,
		Audience:    "resident",
	}
	exactHour := "0"
	realm := spec.Realm{
		Identity: spec.IdentityDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			AionID:          AionID,
			Name:            "Ring Dial",
			Version:         "0.1.0",
			ProtocolVersion: spec.ProtocolVersion,
			HashAlgorithm:   "sha256-v1",
			ContentHash:     spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Checkpoint: spec.GenesisCheckpoint{
				Ref:        "ring-dial.genesis",
				StateHash:  spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
				At:         0,
				Provenance: "authored-forced-lie-fixture",
			},
			EntranceAnchors: []spec.LocationID{"dial-face"},
			SeedCommitment:  spec.DigestOf([]byte(SeedMaterial)),
			InitialEntities: []spec.InitialEntity{{
				EntityID:  "ring",
				Archetype: "ring",
				Location:  "dial-face",
				Components: map[spec.ComponentID]json.RawMessage{
					"hour":  json.RawMessage(`0`),
					"turns": json.RawMessage(`0`),
					"gate":  json.RawMessage(`"yes"`),
				},
				Provenance: "genesis",
			}, {
				EntityID:  "watcher",
				Archetype: "watcher",
				Location:  "dial-face",
				Components: map[spec.ComponentID]json.RawMessage{
					"location":   json.RawMessage(`"dial-face"`),
					"life-state": json.RawMessage(`"active"`),
				},
				Provenance: "genesis-declared-standing",
			}},
			Residents: []spec.DeclaredResident{{
				SelfID: WatcherSelf, IncarnationID: "incarnation.ring-dial.watcher",
				MindEpochID: "mind.ring-dial.watcher", EntityID: "watcher", ProfileID: "watcher",
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Components: []spec.ComponentDeclaration{
				{ComponentID: "hour", Kind: spec.ValueInt, Minimum: int64Ptr(0), Maximum: int64Ptr(3), Default: json.RawMessage(`0`)},
				{ComponentID: "turns", Kind: spec.ValueInt, Minimum: int64Ptr(0), Maximum: int64Ptr(8), Default: json.RawMessage(`0`)},
				{ComponentID: "gate", Kind: spec.ValueString, Enum: []string{"yes", "no", "unknown"}, Default: json.RawMessage(`"yes"`)},
				{ComponentID: "location", Kind: spec.ValueID, Default: json.RawMessage(`"dial-face"`)},
				{ComponentID: "life-state", Kind: spec.ValueString, Enum: []string{"active", "departed"}, Default: json.RawMessage(`"active"`)},
			},
			Archetypes: []spec.ArchetypeDeclaration{
				{ArchetypeID: "ring", Required: []spec.ComponentID{"hour", "turns", "gate"}},
				{ArchetypeID: "watcher", Required: []spec.ComponentID{"location", "life-state"}},
			},
		},
		Space: spec.SpaceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Unit:            "millimetre",
			Locations:       []spec.LocationDeclaration{{LocationID: "dial-face", Anchor: spec.Coordinate{}}},
		},
		Verbs: spec.VerbsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Verbs: []spec.VerbDeclaration{{
				VerbID:       "turn",
				TargetKind:   "none",
				Origins:      []spec.IntentOrigin{spec.OriginWorldDriver},
				GoverningLaw: "law.turn",
				Capability:   "act.turn",
				TemporalMode: "instant",
			}},
		},
		Laws: spec.LawsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Laws: []spec.LawDeclaration{{
				LawID:          "law.turn",
				Version:        "0.1.0",
				Implementation: lawTurn,
				Governs:        []spec.VerbID{"turn"},
				Reads:          []string{"ring.gate", "ring.hour", "ring.turns"},
				Writes:         []string{"ring.hour", "ring.turns"},
				Precondition:   spec.Clause{Op: "true"},
				Effects: []spec.Effect{
					{Op: "set", Path: "ring.hour", Value: json.RawMessage(`{"from":"ring/turn-v1"}`)},
					{Op: "set", Path: "ring.turns", Value: json.RawMessage(`{"from":"ring/turn-v1"}`)},
				},
				Invariants: []spec.Clause{{Op: "exists", Path: "ring.hour"}},
			}},
		},
		Time: spec.TimeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Clock:           spec.WorldClock{Unit: "second", Nanoseconds: 1_000_000_000, Start: ClockStart, End: ClockEnd},
			EntryWindows:    []spec.MomentRange{{Start: ClockStart, End: ClockStart}},
			Chronostrata: []spec.Chronostratum{{
				ChronostratumID: "fixture", Start: ClockStart, End: ClockEnd, CheckpointRef: "ring-dial.genesis",
			}},
			SimulationRegimes: []spec.SimulationRegime{{
				RegimeID: "exact", Start: ClockStart, End: ClockEnd, StepMoments: 1, Resolution: "fixture",
			}},
			LawEpochs: []spec.LawEpoch{{
				LawEpochID: "law-epoch.fixture", Start: ClockStart,
				LawVersions: map[spec.LawID]string{"law.turn": "0.1.0"},
			}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			EntropyStreams: []spec.EntropyStreamDeclaration{{
				StreamID: "fixture", Algorithm: "sha256-counter-v1", Budget: 1,
				Domain: "fixture", Distribution: "uniform-inclusive-int64-v1", Minimum: 0, Maximum: 1,
			}},
			Drivers: []spec.DriverDeclaration{{
				DriverID: "driver.turn", Origin: spec.OriginWorldDriver, Priority: 0,
				Cadence: 1, Trigger: spec.Clause{Op: "true"}, Emits: "turn",
			}},
		},
		Observation: spec.GazeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Profiles: []spec.GazeProfile{{
				ProfileID: "watcher",
				Channels:  []string{"presence"},
				Fields: []spec.GazeField{{
					Name: "hour", SourcePath: "ring.hour", Transform: transformHour, Visibility: visible,
				}},
			}},
			MemoryPolicy: spec.MemoryEdict{Mode: "encoded-experience", RequiresReceipt: true, RawLedgerAllowed: false},
		},
		Lifecycle: spec.DestinyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			InitialState:    spec.LifeActive,
			Transitions:     []spec.LifeTransition{{From: spec.LifeActive, To: spec.LifeDeparted, Law: "law.turn"}},
			Outcomes: []spec.TerminalOutcome{{
				OutcomeID: "finished", Predicate: spec.Clause{Op: "eq", Path: "ring.turns", Value: json.RawMessage(`8`)},
				Disposition: spec.DispositionExit,
				WorldPolicy: "seal", BodyPolicy: "remain-in-aion",
				MemoryPolicy: "encoded-experience", ExportPolicy: "portable-only",
			}},
		},
		Boundary: spec.ThresholdDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Admission: spec.AdmissionEdict{
				PolicyID: "fixture", MemoryMode: spec.MemorySeal,
				ArtifactPolicy:       spec.ArtifactAdmissionEdict{Mode: "none"},
				DestinationArchetype: "watcher", DestinationProfile: "watcher",
				EntranceAnchor: "dial-face", CreateLocalBody: true, RequireExclusiveLease: true,
			},
			Export: spec.ExportEdict{MemoryMode: "none", LedgerMode: "lineage-attestation", BodyMode: "remain-in-aion"},
		},
		Materialization: spec.SubstanceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Regions: []spec.RegionSubstance{{
				RegionID: "fixture", InitialTier: spec.TierSimulated, CommitmentStatus: spec.CommitmentDetail,
				SummaryHash:  spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
				Materializer: materializerID, Version: "0.1.0", EntropyStream: "fixture",
				DemandPaths: []string{"entities.ring.hour"},
			}},
			Refinements: []spec.RefinementCommitment{{
				RegionID: "fixture", Invariant: "detail-implies-summary-v1",
				Projection: projectionID, ProjectionVersion: "0.1.0",
				SummaryConstraints: []spec.SummaryConstraint{{Path: "entities.ring.hour", Kind: "exact", Exact: &exactHour}},
			}},
			TemporaryState: spec.TemporaryStateEdict{Discardable: true},
		},
	}
	summary, err := genesis.SummaryCommitment(realm.Materialization.Refinements[0])
	if err != nil {
		return nil, err
	}
	realm.Materialization.Regions[0].SummaryHash = summary
	realm.Genesis.Checkpoint.StateHash = genesisStateHash(realm)
	hash, err := spec.ComputeContentHash(realm)
	if err != nil {
		return nil, err
	}
	realm.Identity.ContentHash = hash
	return &realm, nil
}

func genesisStateHash(realm spec.Realm) spec.Hash {
	rendered := make(map[string]any)
	for _, entity := range realm.Genesis.InitialEntities {
		for component, raw := range entity.Components {
			value, err := spec.CanonicalValue(raw)
			if err != nil {
				panic(err)
			}
			path := "entities." + string(entity.EntityID) + "." + string(component)
			rendered[path] = map[string]any{
				"value":  value,
				"writer": string(realm.Genesis.Checkpoint.Ref),
				"moment": uint64(realm.Genesis.Checkpoint.At),
			}
		}
	}
	seal, err := spec.CanonicalDigest(rendered)
	if err != nil {
		panic(err)
	}
	return seal
}

func int64Ptr(value int64) *int64 { return &value }
