package timeline

import (
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	worldVersion = "1.0.0"
	statePath    = "entities.model.state"
	stepPath     = "entities.model.step"
	cnoPath      = "entities.model.cno"
	clockPath    = "entities.model.clock"
	clockVerb    = "open-clock-tick"
	clockLaw     = "law.open-clock-tick"
	legacyClock  = "solar/open-clock-tick-v1"
	stepVerb     = "advance-model"
	forkVerb     = "disable-cno"
	stepLaw      = "law.advance-model"
	forkLaw      = "law.disable-cno"
	forkImpl     = "solar/disable-cno-v1"
	changeVerb   = "branch-model"
	changeLaw    = "law.branch-model"
	changeImpl   = "timeline/branch-model-v1"
	advanceImpl  = "timeline/advance-model-v1"
	stepView     = genesis.TransformIntegerIdentityV1
)

const SF3Kind = "solar-sf3"

func (r Rule) stellar() bool { return r.Kind == "solar" || r.Kind == SF3Kind }

type consoleIdentity struct {
	self  spec.SelfID
	life  spec.IncarnationID
	epoch spec.MindEpochID
}

func (r Rule) console() consoleIdentity {
	if r.modern() {
		return consoleIdentity{"self.timeline.console", "incarnation.timeline.console", "mind.timeline.console"}
	}
	return consoleIdentity{"self.solar.console", "incarnation.solar.console", "mind.solar.console"}
}

func (r Rule) clockBinding() string {
	if r.modern() {
		return "timeline/open-clock-tick-v1"
	}
	return legacyClock
}

func (r Rule) stepReads() []string {
	if r.modern() {
		return []string{statePath, stepPath, clockPath}
	}
	return []string{statePath, stepPath, cnoPath, clockPath}
}

func (r Rule) runID() spec.RunID {
	if r.modern() {
		return spec.RunID("run-timeline-" + r.Kind + "-v1")
	}
	if r.Kind == SF3Kind {
		return "run-solar-sf3-v2"
	}
	return spec.RunID("run-" + r.Kind + "-v1")
}

func (r Rule) stepLawVersion() (string, string) {
	if r.modern() {
		return advanceImpl, worldVersion
	}
	return legacyV1StepLaw(r.Kind)
}

func jsonState(b []byte) error {
	if !utf8.Valid(b) || !json.Valid(b) {
		return fmt.Errorf("timeline: model state is not UTF-8 JSON")
	}
	return nil
}

func summon(r Rule, initial []byte) (*kernel.HostedRealm, error) {
	scripture, err := genesis.SealAuthoredScripture(world(r, initial))
	if err != nil {
		return nil, err
	}
	impl, version := r.stepLawVersion()
	clockImpl := r.clockBinding()
	offered := []genesis.HostBinding{{
		Kind: genesis.HostLaw, Implementation: clockImpl, Version: worldVersion, Reads: []string{clockPath}, Writes: []string{clockPath},
	}, {
		Kind: genesis.HostLaw, Implementation: impl, Version: version,
		Reads: r.stepReads(), Writes: []string{statePath, stepPath},
	}, {
		Kind: genesis.HostTransform, Implementation: stepView, Version: worldVersion, Reads: []string{stepPath},
	}}
	laws := map[string]genesis.LawImplementation{clockImpl: openClock, impl: r.advance}
	if r.stellar() {
		offered = append(offered, genesis.HostBinding{
			Kind: genesis.HostLaw, Implementation: forkImpl, Version: worldVersion,
			Reads: []string{cnoPath, stepPath, clockPath}, Writes: []string{cnoPath},
		})
		laws[forkImpl] = disableCNO
	}
	if r.modern() {
		offered = append(offered, genesis.HostBinding{
			Kind: genesis.HostLaw, Implementation: changeImpl, Version: worldVersion,
			Reads: []string{statePath, stepPath, clockPath}, Writes: []string{statePath},
		})
		laws[changeImpl] = r.change
	}
	for i := range offered {
		offered[i].Digest, err = genesis.SealHostBinding(offered[i])
		if err != nil {
			return nil, err
		}
	}
	registry, err := genesis.NewHostRegistry(offered...)
	if err != nil {
		return nil, err
	}
	host, err := kernel.NewHost(registry, kernel.RuntimeBindings{
		Laws: laws, Transforms: map[string]genesis.ObservationTransform{stepView: genesis.BasaltObservationTransforms()[stepView]},
	})
	if err != nil {
		return nil, err
	}
	return host.Summon(scripture)
}

func openClock(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	if in.Reads[clockPath].(int64)+1 != int64(in.Moment) {
		return genesis.LawImplementationResult{}, fmt.Errorf("timeline: native clock skipped to moment %d", in.Moment)
	}
	return genesis.LawImplementationResult{Values: map[string]any{clockPath: int64(in.Moment)}}, nil
}

func (r Rule) advance(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var result genesis.LawImplementationResult
	if in.Reads[clockPath] != int64(in.Moment) {
		return result, fmt.Errorf("timeline: model clock is not open at moment %d", in.Moment)
	}
	previous := in.Reads[stepPath].(int64)
	if previous < 0 || previous >= int64(r.Steps) {
		return result, fmt.Errorf("timeline: no model step follows %d", previous)
	}
	// A string carries the exact authored UTF-8 bytes; ORIGIN never interprets
	// the JSON inside it as numbers, objects, or a second set of facts.
	var state []byte
	var err error
	if r.modern() {
		var arg modelInput
		if err := json.Unmarshal(in.Prayer.Payload, &arg); err != nil || !isObject([]byte(arg.Input)) {
			return result, fmt.Errorf("timeline: step %d requires a JSON object for input", previous+1)
		}
		state, err = r.Advance(int(previous+1), []byte(in.Reads[statePath].(string)), []byte(arg.Input))
	} else {
		state, err = r.Next(int(previous+1), []byte(in.Reads[statePath].(string)), in.Reads[cnoPath].(bool))
	}
	if err != nil {
		return result, fmt.Errorf("model step %d: %w", previous+1, err)
	}
	if err := jsonState(state); err != nil {
		return result, err
	}
	result.Values = map[string]any{statePath: string(state), stepPath: previous + 1}
	return result, nil
}

type modelInput struct {
	Input string `json:"input"`
}

func (r Rule) change(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var result genesis.LawImplementationResult
	var branch forkPoint
	// The original source bound is checked by the host against native bytes.
	// The deterministic law consumes only the validated request and state.
	if err := json.Unmarshal(in.Prayer.Payload, &branch); err != nil || !branch.valid(r.Steps) ||
		in.Reads[clockPath] != int64(in.Moment) || in.Reads[stepPath] != int64(branch.At) ||
		branch.SourcePosition != 1+int(in.Moment)*deedsPerMoment {
		return result, fmt.Errorf("timeline: invalid branch request at native moment %d", in.Moment)
	}
	state, err := r.Change(branch.At, []byte(in.Reads[statePath].(string)), []byte(branch.Change))
	if err != nil {
		return result, fmt.Errorf("timeline: change at step %d: %w", branch.At, err)
	}
	if err := jsonState(state); err != nil {
		return result, err
	}
	result.Values = map[string]any{statePath: string(state)}
	return result, nil
}

func disableCNO(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var argument struct {
		Parent string `json:"parent"`
	}
	if err := json.Unmarshal(in.Prayer.Payload, &argument); err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if in.Reads[clockPath] != int64(in.Moment) || !validDigest(argument.Parent) || !in.Reads[cnoPath].(bool) {
		return genesis.LawImplementationResult{}, fmt.Errorf("solar ledger: CNO switch needs an enabled model and a source cut")
	}
	return genesis.LawImplementationResult{Values: map[string]any{cnoPath: false}}, nil
}

func world(r Rule, initial []byte) spec.Realm {
	impl, version := r.stepLawVersion()
	clockImpl := r.clockBinding()
	console := r.console()
	mark := spec.DeclarationMark{Semantic: true}
	const location = "model-space"
	loc := json.RawMessage(`"model-space"`)
	life := json.RawMessage(`"active"`)
	exposure := int64(0)
	state, _ := json.Marshal(string(initial))
	model := map[spec.ComponentID]json.RawMessage{"location": loc, "state": state, "step": json.RawMessage(`0`), "clock": json.RawMessage(`-1`)}
	required := []spec.ComponentID{"location", "state", "step"}
	components := []spec.ComponentDeclaration{
		{ComponentID: "location", Kind: spec.ValueID, Default: loc},
		{ComponentID: "state", Kind: spec.ValueString, Default: state},
		{ComponentID: "step", Kind: spec.ValueInt, Default: json.RawMessage(`0`)},
	}
	if !r.modern() {
		cno := json.RawMessage(strconv.FormatBool(r.stellar()))
		model["cno"] = cno
		required = append(required, "cno")
		components = append(components, spec.ComponentDeclaration{ComponentID: "cno", Kind: spec.ValueBool, Default: cno})
	}
	required = append(required, "clock")
	components = append(components,
		spec.ComponentDeclaration{ComponentID: "clock", Kind: spec.ValueInt, Default: json.RawMessage(`-1`)},
		spec.ComponentDeclaration{ComponentID: "life-state", Kind: spec.ValueString, Enum: []string{"active"}, Default: life},
	)
	end := spec.WorldMoment(r.momentLimit() - 1)
	verbs := []spec.VerbDeclaration{
		{VerbID: clockVerb, TargetKind: "none", Origins: []spec.IntentOrigin{spec.OriginWorldDriver},
			GoverningLaw: clockLaw, Capability: "act.open-clock-tick", TemporalMode: "instant"},
		{VerbID: stepVerb, TargetKind: "none", Origins: []spec.IntentOrigin{spec.OriginResidentWill},
			GoverningLaw: stepLaw, Capability: "act.advance-model", TemporalMode: "instant"},
	}
	laws := []spec.LawDeclaration{{LawID: clockLaw, Version: worldVersion, Implementation: clockImpl,
		Governs: []spec.VerbID{clockVerb}, Reads: []string{clockPath}, Writes: []string{clockPath}, Precondition: spec.Clause{Op: "true"}, Effects: []spec.Effect{
			{Op: "set", Path: clockPath, Value: json.RawMessage(`{"from":"` + clockImpl + `"}`)},
		}}, {LawID: stepLaw, Version: version, Implementation: impl,
		Governs: []spec.VerbID{stepVerb}, Reads: r.stepReads(), Writes: []string{statePath, stepPath},
		Precondition: spec.Clause{Op: "true"}, Effects: []spec.Effect{
			{Op: "set", Path: statePath, Value: json.RawMessage(`{"from":"` + impl + `"}`)},
			{Op: "set", Path: stepPath, Value: json.RawMessage(`{"from":"` + impl + `"}`)},
		}}}
	versions := map[spec.LawID]string{clockLaw: worldVersion, stepLaw: version}
	namespace, provenance := "example.solar.", "authored-solar-model"
	if r.modern() {
		namespace, provenance = "world.timeline.", "authored-timeline-model"
		verbs[1].Arguments = []spec.ArgumentDeclaration{{Name: "input", Kind: spec.ValueString, Required: true}}
		verbs = append(verbs, spec.VerbDeclaration{VerbID: changeVerb, TargetKind: "none", Origins: []spec.IntentOrigin{spec.OriginResidentWill},
			Arguments: []spec.ArgumentDeclaration{
				{Name: "step", Kind: spec.ValueInt, Required: true},
				{Name: "source_prefix_root", Kind: spec.ValueString, Required: true},
				{Name: "source", Kind: spec.ValueString, Required: true},
				{Name: "source_position", Kind: spec.ValueInt, Required: true},
				{Name: "change", Kind: spec.ValueString, Required: true},
			}, GoverningLaw: changeLaw, Capability: "act.branch-model", TemporalMode: "instant"})
		laws = append(laws, spec.LawDeclaration{LawID: changeLaw, Version: worldVersion, Implementation: changeImpl,
			Governs: []spec.VerbID{changeVerb}, Reads: []string{statePath, stepPath, clockPath}, Writes: []string{statePath},
			Precondition: spec.Clause{Op: "true"}, Effects: []spec.Effect{
				{Op: "set", Path: statePath, Value: json.RawMessage(`{"from":"` + changeImpl + `"}`)},
			}})
		versions[changeLaw] = worldVersion
	}
	if r.stellar() {
		verbs = append(verbs, spec.VerbDeclaration{VerbID: forkVerb, TargetKind: "none", Origins: []spec.IntentOrigin{spec.OriginResidentWill},
			Arguments:    []spec.ArgumentDeclaration{{Name: "parent", Kind: spec.ValueString, Required: true}},
			GoverningLaw: forkLaw, Capability: "act.disable-cno", TemporalMode: "instant"})
		laws = append(laws, spec.LawDeclaration{LawID: forkLaw, Version: worldVersion, Implementation: forkImpl,
			Governs: []spec.VerbID{forkVerb}, Reads: []string{cnoPath, stepPath, clockPath}, Writes: []string{cnoPath},
			Precondition: spec.Clause{Op: "true"}, Effects: []spec.Effect{
				{Op: "set", Path: cnoPath, Value: json.RawMessage(`{"from":"` + forkImpl + `"}`)},
			}})
		versions[forkLaw] = worldVersion
	}
	return spec.Realm{
		Identity: spec.IdentityDeclaration{DeclarationMark: mark, AionID: spec.RealmID(namespace + r.Kind),
			Name: r.Kind + " model", Version: version, ProtocolVersion: spec.ProtocolVersionVacancy,
			Rulebook: spec.RulebookRealm, HashAlgorithm: "sha256-v1"},
		Genesis: spec.GenesisDeclaration{DeclarationMark: mark,
			Checkpoint:      spec.GenesisCheckpoint{Ref: "checkpoint.genesis", Provenance: provenance},
			EntranceAnchors: []spec.LocationID{location}, SeedCommitment: spec.ZeroDigest,
			InitialEntities: []spec.InitialEntity{
				{EntityID: "model", Archetype: "model", Location: location, Provenance: "genesis",
					Components: model},
				{EntityID: "console", Archetype: "console", Location: location, Provenance: "genesis",
					Components: map[spec.ComponentID]json.RawMessage{"location": loc, "life-state": life}},
			}, Residents: []spec.DeclaredResident{{SelfID: console.self, IncarnationID: console.life, MindEpochID: console.epoch,
				EntityID: "console", ProfileID: "console"}}},
		Ontology: spec.OntologyDeclaration{DeclarationMark: mark, Components: components, Archetypes: []spec.ArchetypeDeclaration{
			{ArchetypeID: "model", Required: required},
			{ArchetypeID: "console", Required: []spec.ComponentID{"location", "life-state"}},
		}},
		Space: spec.SpaceDeclaration{DeclarationMark: mark, Unit: "millimetre",
			Locations: []spec.LocationDeclaration{{LocationID: location, Anchor: spec.Coordinate{}}}},
		Verbs: spec.VerbsDeclaration{DeclarationMark: mark, Verbs: verbs},
		Laws:  spec.LawsDeclaration{DeclarationMark: mark, Laws: laws},
		Time: spec.TimeDeclaration{DeclarationMark: mark,
			Clock:             spec.WorldClock{Unit: "tick", Nanoseconds: 1_000_000_000, End: end},
			EntryWindows:      []spec.MomentRange{{Start: 0, End: 0}},
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: "model", End: end, CheckpointRef: "checkpoint.genesis"}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "model", End: end, StepMoments: 1, Resolution: "model"}},
			LawEpochs:         []spec.LawEpoch{{LawEpochID: "law-epoch.model", LawVersions: versions}}},
		Dynamics: spec.DynamicsDeclaration{DeclarationMark: mark, Chance: spec.ChanceNone, Drivers: []spec.DriverDeclaration{{
			DriverID: "driver.model-clock", Origin: spec.OriginWorldDriver, Cadence: 1,
			Trigger: spec.Clause{Op: "true"}, Emits: clockVerb,
		}}},
		Observation: spec.GazeDeclaration{DeclarationMark: mark, Profiles: []spec.GazeProfile{{
			ProfileID: "console", Channels: []string{"touch"}, ExposureDeltaMK: &exposure,
			Fields: []spec.GazeField{{Name: "model-step", SourcePath: stepPath, Transform: stepView,
				Visibility: spec.VisibilityEdict{Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
					PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureDisclosed, Audience: "resident"}}},
		}},
			MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeNone}},
		Lifecycle: spec.DestinyDeclaration{DeclarationMark: mark, Terminal: spec.TerminalNone, InitialState: spec.LifeActive},
		Boundary: spec.ThresholdDeclaration{DeclarationMark: mark, Entry: spec.EntryNone,
			Export: spec.ExportEdict{MemoryMode: spec.MemoryModeNone, LedgerMode: "lineage-attestation", BodyMode: "remain-in-aion"}},
		Materialization: spec.SubstanceDeclaration{DeclarationMark: mark, Substance: spec.SubstanceGenesisComplete,
			TemporaryState: spec.TemporaryStateEdict{Discardable: true}},
	}
}
