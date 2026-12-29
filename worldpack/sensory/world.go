package sensory

import (
	"encoding/json"
	"strconv"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	AionID             spec.RealmID = "hosted.author.soliii-sensory-life"
	ResourceBodyAionID spec.RealmID = "hosted.author.soliii-sensory-life.resource-dependent-v1"
	RunID              spec.RunID   = "run-soliii-sensory-life"

	Cell            spec.EntityID      = "sensory-cell"
	CellSelf        spec.SelfID        = "self.sensory.cell"
	CellIncarnation spec.IncarnationID = "incarnation.sensory.cell"
	CellMind        spec.MindEpochID   = "mind.sensory.cell"
	LaneLocation    spec.LocationID    = "authored-lane"
	ProfileID       spec.ProfileID     = "sensory-cell"

	DriverImplementation = "sensory/habitat-forcing-v1"
	RunImplementation    = "sensory/run-v1"
	TumbleImplementation = "sensory/tumble-v1"
	FeedImplementation   = "sensory/feed-v1"
	HoldImplementation   = "sensory/hold-v1"

	IntactBandTransform   = "sensory/band-intact-v1"
	AbsentBandTransform   = "sensory/band-absent-v1"
	ShuffledBandTransform = "sensory/band-shuffled-v1"
	VigorBandTransform    = "sensory/vigor-band-v1"

	VerbForcing spec.VerbID = "habitat-forcing"
	VerbRun     spec.VerbID = "run"
	VerbTumble  spec.VerbID = "tumble"
	VerbFeed    spec.VerbID = "feed"
	VerbHold    spec.VerbID = "hold"

	LawForcing spec.LawID = "law.sensory.forcing"
	LawRun     spec.LawID = "law.sensory.run"
	LawTumble  spec.LawID = "law.sensory.tumble"
	LawFeed    spec.LawID = "law.sensory.feed"
	LawHold    spec.LawID = "law.sensory.hold"
)

// Concrete world addresses. Only the two sensed addresses appear in the gaze
// profile; everything else is world truth the controller never receives.
const (
	SitePath           = "entities.sensory-cell.site"
	HeadingPath        = "entities.sensory-cell.heading"
	EnergyPath         = "entities.sensory-cell.energy"
	CollapsedPath      = "entities.sensory-cell.collapsed"
	MotorPath          = "entities.sensory-cell.motor"
	SensorPath         = "entities.sensory-cell.sensor"
	IntakePath         = "entities.sensory-cell.intake"
	SpendPath          = "entities.sensory-cell.spend"
	ClampHighPath      = "entities.sensory-cell.clamp-high"
	ClampLowPath       = "entities.sensory-cell.clamp-low"
	DrawnPath          = "entities.sensory-cell.drawn"
	AlphaSitePath      = "entities.sensory-cell.alpha-site"
	AlphaLigandPath    = "entities.sensory-cell.alpha-ligand"
	AlphaSubstratePath = "entities.sensory-cell.alpha-substrate"
	BetaSitePath       = "entities.sensory-cell.beta-site"
	BetaLigandPath     = "entities.sensory-cell.beta-ligand"
	BetaSubstratePath  = "entities.sensory-cell.beta-substrate"
	BasePath           = "entities.sensory-cell.base-ligand"
	SwitchPath         = "entities.sensory-cell.switch-moment"
)

// Law subjects. A law reads and writes these declared roles, never concrete
// addresses.
const (
	SubjectSite           = "subject.site"
	SubjectHeading        = "subject.heading"
	SubjectEnergy         = "subject.energy"
	SubjectCollapsed      = "subject.collapsed"
	SubjectMotor          = "subject.motor"
	SubjectSensor         = "subject.sensor"
	SubjectIntake         = "subject.intake"
	SubjectSpend          = "subject.spend"
	SubjectClampHigh      = "subject.clamp-high"
	SubjectClampLow       = "subject.clamp-low"
	SubjectDrawn          = "subject.drawn"
	SubjectAlphaSite      = "subject.alpha-site"
	SubjectAlphaLigand    = "subject.alpha-ligand"
	SubjectAlphaSubstrate = "subject.alpha-substrate"
	SubjectBetaSite       = "subject.beta-site"
	SubjectBetaLigand     = "subject.beta-ligand"
	SubjectBetaSubstrate  = "subject.beta-substrate"
	SubjectBase           = "subject.base-ligand"
	SubjectSwitch         = "subject.switch-moment"
)

// Realm builds the sealed world for one configuration and its authored
// habitat. The habitat is a separate argument so a controlled variant can
// change a concealed genesis fact without touching the sealed path.
func Realm(config Config, field Field) (spec.Realm, error) {
	if err := config.Sealed(); err != nil {
		return spec.Realm{}, err
	}
	if err := field.Valid(); err != nil {
		return spec.Realm{}, err
	}
	initialEnergy, err := config.Body.InitialEnergy()
	if err != nil {
		return spec.Realm{}, err
	}
	aionID := AionID
	if config.Body == BodyResourceDependent {
		aionID = ResourceBodyAionID
	}
	visible := spec.VisibilityEdict{
		Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
		PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureDisclosed,
		Audience: "resident",
	}
	motor := int64(0)
	if config.Motor {
		motor = 1
	}
	initialSensor := LigandAt(field.StartSite, field.Base, field.AlphaSite, field.AlphaLigand, field.BetaSite, field.BetaLigand)
	sealJSON, err := json.Marshal(string(config.Seal))
	if err != nil {
		return spec.Realm{}, err
	}
	components := map[spec.ComponentID]json.RawMessage{
		"location":        json.RawMessage(`"` + string(LaneLocation) + `"`),
		"life-state":      json.RawMessage(`"active"`),
		"site":            whole(field.StartSite),
		"heading":         whole(field.StartHeading),
		"energy":          whole(initialEnergy),
		"collapsed":       whole(0),
		"motor":           whole(motor),
		"sensor":          whole(initialSensor),
		"intake":          whole(0),
		"spend":           whole(0),
		"clamp-high":      whole(0),
		"clamp-low":       whole(0),
		"drawn":           whole(0),
		"alpha-site":      whole(field.AlphaSite),
		"alpha-ligand":    whole(field.AlphaLigand),
		"alpha-substrate": whole(field.AlphaSubstrate),
		"beta-site":       whole(field.BetaSite),
		"beta-ligand":     whole(field.BetaLigand),
		"beta-substrate":  whole(field.BetaSubstrate),
		"base-ligand":     whole(field.Base),
		"switch-moment":   whole(field.SwitchMoment),
		"config-seal":     sealJSON,
	}
	if config.Body != BodyDefault {
		bodyJSON, err := json.Marshal(config.Body)
		if err != nil {
			return spec.Realm{}, err
		}
		components["body-kind"] = bodyJSON
	}
	required := make([]spec.ComponentID, 0, len(components))
	for component := range components {
		required = append(required, component)
	}
	sortComponents(required)

	minusOne := int64(-1)
	declarations := []spec.ComponentDeclaration{
		{ComponentID: "location", Kind: spec.ValueID, Default: components["location"]},
		{ComponentID: "life-state", Kind: spec.ValueString, Enum: []string{"active"}, Default: json.RawMessage(`"active"`)},
		bounded("site", 0, SiteMax, components["site"]),
		bounded("heading", minusOne, HeadingForward, components["heading"]),
		bounded("energy", 0, EnergyCap, components["energy"]),
		bounded("collapsed", 0, 1, components["collapsed"]),
		bounded("motor", 0, 1, components["motor"]),
		bounded("sensor", 0, LigandCap, components["sensor"]),
		bounded("intake", 0, LedgerCap, components["intake"]),
		bounded("spend", 0, LedgerCap, components["spend"]),
		bounded("clamp-high", 0, LedgerCap, components["clamp-high"]),
		bounded("clamp-low", 0, LedgerCap, components["clamp-low"]),
		bounded("drawn", 0, SubstrateCap*2, components["drawn"]),
		bounded("alpha-site", 0, SiteMax, components["alpha-site"]),
		bounded("alpha-ligand", 0, LigandCap, components["alpha-ligand"]),
		bounded("alpha-substrate", 0, SubstrateCap, components["alpha-substrate"]),
		bounded("beta-site", 0, SiteMax, components["beta-site"]),
		bounded("beta-ligand", 0, LigandCap, components["beta-ligand"]),
		bounded("beta-substrate", 0, SubstrateCap, components["beta-substrate"]),
		bounded("base-ligand", 0, LigandCap, components["base-ligand"]),
		bounded("switch-moment", 0, MomentBudget, components["switch-moment"]),
		{ComponentID: "config-seal", Kind: spec.ValueString, Default: sealJSON},
	}
	if config.Body != BodyDefault {
		declarations = append(declarations, spec.ComponentDeclaration{
			ComponentID: "body-kind", Kind: spec.ValueString,
			Enum: []string{string(config.Body)}, Default: components["body-kind"],
		})
	}

	realm := spec.Realm{
		Identity: spec.IdentityDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			AionID:          aionID, Name: "The Authored Sensory Lane", Version: "0.1.0",
			ProtocolVersion: spec.ProtocolVersionAbsence, HashAlgorithm: "sha256-v1",
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Checkpoint: spec.GenesisCheckpoint{
				Ref: "checkpoint.sensory.genesis", At: 0,
				Provenance: "authored-soliii-sensory-life-example",
			},
			EntranceAnchors: []spec.LocationID{LaneLocation},
			SeedCommitment:  spec.ZeroDigest,
			InitialEntities: []spec.InitialEntity{{
				EntityID: Cell, Archetype: "sensory-cell", Location: LaneLocation,
				Components: components, Provenance: "genesis",
			}},
			Residents: []spec.DeclaredResident{{
				SelfID: CellSelf, IncarnationID: CellIncarnation,
				MindEpochID: CellMind, EntityID: Cell, ProfileID: ProfileID,
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Components:      declarations,
			Archetypes: []spec.ArchetypeDeclaration{{
				ArchetypeID: "sensory-cell", Required: required,
			}},
		},
		Space: spec.SpaceDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Unit: "millimetre",
			Locations: []spec.LocationDeclaration{{LocationID: LaneLocation, Anchor: spec.Coordinate{}}},
		},
		Verbs: spec.VerbsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Verbs: []spec.VerbDeclaration{
				verb(VerbForcing, LawForcing, spec.OriginWorldDriver),
				verb(VerbRun, LawRun, spec.OriginResidentWill),
				verb(VerbTumble, LawTumble, spec.OriginResidentWill),
				verb(VerbFeed, LawFeed, spec.OriginResidentWill),
				verb(VerbHold, LawHold, spec.OriginResidentWill),
			},
		},
		Laws: spec.LawsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Laws: []spec.LawDeclaration{
				law(LawForcing, VerbForcing, DriverImplementation, driverReads, driverWrites),
				law(LawRun, VerbRun, RunImplementation, runReads, runWrites),
				law(LawTumble, VerbTumble, TumbleImplementation, tumbleReads, tumbleWrites),
				law(LawFeed, VerbFeed, FeedImplementation, feedReads, feedWrites),
				law(LawHold, VerbHold, HoldImplementation, holdReads, holdWrites),
			},
		},
		Time: spec.TimeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Clock:           spec.WorldClock{Unit: "second", Nanoseconds: 1_000_000_000, Start: 0, End: ClockEnd},
			EntryWindows:    []spec.MomentRange{{Start: 0, End: 0}},
			Chronostrata: []spec.Chronostratum{{
				ChronostratumID: "sensory-lane", Start: 0, End: ClockEnd,
				CheckpointRef: "checkpoint.sensory.genesis",
			}},
			SimulationRegimes: []spec.SimulationRegime{{
				RegimeID: "exact", Start: 0, End: ClockEnd, StepMoments: 1, Resolution: "authored moment",
			}},
			LawEpochs: []spec.LawEpoch{{
				LawEpochID: "law-epoch.sensory", Start: 0,
				LawVersions: map[spec.LawID]string{
					LawForcing: "0.1.0", LawRun: "0.1.0", LawTumble: "0.1.0",
					LawFeed: "0.1.0", LawHold: "0.1.0",
				},
			}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true}, Chance: spec.ChanceNone,
			Drivers: []spec.DriverDeclaration{{
				DriverID: "driver.sensory.forcing", Origin: spec.OriginWorldDriver,
				Priority: 100, Cadence: 1, Trigger: spec.Clause{Op: "true"}, Emits: VerbForcing,
			}},
		},
		Observation: spec.GazeDeclaration{
			DeclarationMark: spec.DeclarationMark{Semantic: true},
			Profiles: []spec.GazeProfile{{
				ProfileID: ProfileID, Channels: []string{"chemoreception", "interoception"}, RangeMM: 0,
				Fields: []spec.GazeField{
					{Name: "signal", SourcePath: SensorPath, Transform: config.SensorTransform(), Visibility: visible},
					{Name: "vigor", SourcePath: EnergyPath, Transform: VigorBandTransform, Visibility: visible},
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
				PolicyID: "sensory-lane", MemoryMode: spec.MemorySeal,
				ArtifactPolicy:       spec.ArtifactAdmissionEdict{Mode: "none"},
				DestinationArchetype: "sensory-cell", DestinationProfile: ProfileID,
				EntranceAnchor: LaneLocation, CreateLocalBody: true, RequireExclusiveLease: true,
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
	if config.Body == BodyDimensioned {
		return dimensionedRealm(realm, field)
	}
	if config.Body == BodyProducer {
		return producerRealm(realm, field)
	}
	return realm, nil
}

// The five declared law surfaces. A law may read and write nothing else.
var (
	driverReads = []string{
		SubjectAlphaLigand, SubjectAlphaSite, SubjectBase, SubjectBetaLigand, SubjectBetaSite,
		SubjectClampLow, SubjectCollapsed, SubjectEnergy, SubjectSite, SubjectSpend, SubjectSwitch,
	}
	driverWrites = []string{SubjectClampLow, SubjectCollapsed, SubjectEnergy, SubjectSensor, SubjectSpend}

	runReads  = []string{SubjectCollapsed, SubjectEnergy, SubjectHeading, SubjectMotor, SubjectSite, SubjectSpend}
	runWrites = []string{SubjectEnergy, SubjectSite, SubjectSpend}

	tumbleReads  = []string{SubjectCollapsed, SubjectEnergy, SubjectHeading, SubjectMotor, SubjectSpend}
	tumbleWrites = []string{SubjectEnergy, SubjectHeading, SubjectSpend}

	feedReads = []string{
		SubjectAlphaSite, SubjectAlphaSubstrate, SubjectBetaSite, SubjectBetaSubstrate,
		SubjectClampHigh, SubjectCollapsed, SubjectDrawn, SubjectEnergy, SubjectIntake,
		SubjectSite, SubjectSpend,
	}
	feedWrites = []string{
		SubjectAlphaSubstrate, SubjectBetaSubstrate, SubjectClampHigh, SubjectDrawn,
		SubjectEnergy, SubjectIntake, SubjectSpend,
	}

	holdReads  = []string{SubjectCollapsed, SubjectSpend}
	holdWrites = []string{SubjectSpend}
)

func verb(id spec.VerbID, governing spec.LawID, origin spec.IntentOrigin) spec.VerbDeclaration {
	return spec.VerbDeclaration{
		VerbID: id, TargetKind: "none", Origins: []spec.IntentOrigin{origin},
		GoverningLaw: governing, Capability: spec.CapabilityID("act.sensory." + string(id)),
		TemporalMode: "instant",
	}
}

func law(id spec.LawID, governing spec.VerbID, implementation string, reads, writes []string) spec.LawDeclaration {
	effects := make([]spec.Effect, len(writes))
	for index, path := range writes {
		effects[index] = spec.Effect{Op: "set", Path: path, Value: json.RawMessage(`{"from":"` + implementation + `"}`)}
	}
	return spec.LawDeclaration{
		LawID: id, Version: "0.1.0", Implementation: implementation,
		Governs: []spec.VerbID{governing}, Reads: append([]string(nil), reads...),
		Writes: append([]string(nil), writes...), Precondition: spec.Clause{Op: "true"}, Effects: effects,
	}
}

func bounded(component spec.ComponentID, minimum, maximum int64, value json.RawMessage) spec.ComponentDeclaration {
	low, high := minimum, maximum
	return spec.ComponentDeclaration{
		ComponentID: component, Kind: spec.ValueInt, Minimum: &low, Maximum: &high, Default: value,
	}
}

func whole(value int64) json.RawMessage {
	return json.RawMessage(strconv.FormatInt(value, 10))
}

func sortComponents(components []spec.ComponentID) {
	for index := 1; index < len(components); index++ {
		for back := index; back > 0 && components[back] < components[back-1]; back-- {
			components[back], components[back-1] = components[back-1], components[back]
		}
	}
}

// Scripture renders one realm exactly as the sealed aion.json on disk.
func Scripture(realm spec.Realm) ([]byte, error) {
	writer := string(realm.Genesis.Checkpoint.Ref)
	rendered := map[string]any{}
	for _, entity := range realm.Genesis.InitialEntities {
		for component, raw := range entity.Components {
			value, err := spec.CanonicalValue(raw)
			if err != nil {
				return nil, err
			}
			rendered["entities."+string(entity.EntityID)+"."+string(component)] = map[string]any{
				"value": value, "writer": writer, "moment": uint64(realm.Genesis.Checkpoint.At),
			}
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
