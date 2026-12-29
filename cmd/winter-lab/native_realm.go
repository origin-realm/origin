package main

// The hosted world owns body state. A caller supplies plans but cannot edit facts.
import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	bookName     = "winter-lab"
	rulesOneBook = "1.1.0"
	statePath    = "entities.basin.bodies"
	looksPath    = "entities.basin.looks"
	plansPath    = "entities.basin.plans"
	entriesPath  = "entities.basin.entries"
)

type Ask struct {
	Day    int    `json:"day"`
	ID     int    `json:"id"`
	Lane   int    `json:"lane"`
	Prompt string `json:"prompt"`
	Input  string `json:"input_sha256"`
}

type Answer struct {
	Day   int    `json:"day"`
	ID    int    `json:"id"`
	Input string `json:"input_sha256"`
	Pick  Pick   `json:"pick"`
}

func (w winterRealm) makeAsk(state State, id int) Ask {
	lane := (id + (state.Day-1)/w.planDays()) % 2
	prompt := observe(state, id, w.weather.Days[state.Day-1])
	return Ask{Day: state.Day, ID: id, Lane: lane, Prompt: prompt,
		Input: fmt.Sprintf("%x", sha256.Sum256(encodeNative([]any{lane, prompt})))}
}

func (a Answer) check(ask Ask, planDays int) error {
	if a.Day != ask.Day || a.ID != ask.ID || a.Input != ask.Input {
		return errors.New("answer is not bound to this resident's dawn")
	}
	if !valid(a.Pick, planDays) {
		return errors.New("invalid plan shape")
	}
	return nil
}

type dawnLooks struct{ Count int }
type dawnPlans struct{ Answers []Answer }
type dawnRecord struct {
	Day     int
	Entries []Entry
}

func encodeNative(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}

func readFact[T any](value any) (T, error) {
	var result T
	raw, err := spec.CanonicalOwnedBytes(value)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return result, err
	}
	return result, nil
}

type winterRealm struct {
	run           spec.RunID
	weather       weatherInput
	weatherDigest spec.Hash
	people        int
	silent        bool
	seats         []spec.DeclaredResident
}

func newWinter(run string, weather weatherInput) (winterRealm, error) {
	count, rules, silent := 24, 1, false
	switch run {
	case "pilot-v1":
		count = 8
	case "speaking-v1":
	case "silent-v1":
		silent = true
	case "pilot-v2":
		count, rules = 8, 2
	case "speaking-v2":
		rules = 2
	case "silent-v2":
		rules, silent = 2, true
	default:
		return winterRealm{}, errors.New("run must be pilot-v1, speaking-v1, silent-v1, pilot-v2, speaking-v2 or silent-v2")
	}
	if rules != weather.Rules {
		return winterRealm{}, fmt.Errorf("run %s needs rule set %d weather, got %d", run, rules, weather.Rules)
	}
	weather.Days = slices.Clone(weather.Days)
	w := winterRealm{
		run: spec.RunID(run), weather: weather, people: count, silent: silent,
		weatherDigest: spec.DigestOf(encodeNative(weather)),
	}
	for id := 1; id <= count; id++ {
		self := spec.SelfID(fmt.Sprintf("resident-%02d", id))
		w.seats = append(w.seats, spec.DeclaredResident{
			SelfID: self, EntityID: spec.EntityID(self),
			ProfileID:     spec.ProfileID("gaze." + string(self)),
			IncarnationID: spec.IncarnationID("body." + string(self)),
			MindEpochID:   spec.MindEpochID("mind." + string(self)),
		})
	}
	return w, nil
}

type verbLaw struct {
	name   string
	reads  []string
	writes []string
}

var winterLaws = []verbLaw{
	{"look", []string{statePath, looksPath}, []string{looksPath}},
	{"plan", []string{statePath, looksPath, plansPath}, []string{plansPath}},
	{"settle", []string{statePath, looksPath, plansPath}, []string{statePath, looksPath, plansPath, entriesPath}},
}

func (w winterRealm) version() int { return w.weather.Rules }

func (w winterRealm) planDays() int {
	if w.version() == 2 {
		return 2
	}
	return 5
}

func (w winterRealm) bookVersion() string {
	if w.version() == 2 {
		return "2.0.0"
	}
	return rulesOneBook
}

func (w winterRealm) gazeBinding() genesis.HostBinding {
	// The transform's version is inferred from its -vN suffix independently
	// of this rulebook's revision.
	impl, version := "winter-lab/gaze-water-v1", "1.0.0"
	if w.version() == 2 {
		impl, version = "winter-lab/gaze-v2", "2.0.0"
	}
	return genesis.HostBinding{
		Kind: genesis.HostTransform, Implementation: impl, Version: version, Reads: []string{statePath},
	}
}

func (w winterRealm) lawImpl(verb string) string {
	return fmt.Sprintf("winter-lab/%s-v%d", verb, w.version())
}

func (w winterRealm) realm() spec.Realm {
	bookVersion, gazeImpl := w.bookVersion(), w.gazeBinding().Implementation
	const loc = "basin"
	const max = spec.WorldMoment(10000)
	mark := spec.DeclarationMark{Semantic: true}
	location := encodeNative(loc)
	active := encodeNative("active")
	components := map[spec.ComponentID]json.RawMessage{
		"bodies": encodeNative(w.initial()), "looks": encodeNative(dawnLooks{}),
		"plans": encodeNative(dawnPlans{}), "entries": encodeNative(dawnRecord{}),
	}
	r := spec.Realm{
		Identity: spec.IdentityDeclaration{
			DeclarationMark: mark, AionID: spec.RealmID("winter-lab." + string(w.run)),
			Name: "Winter Lab", Version: bookVersion, ProtocolVersion: spec.ProtocolVersionGenesisDelivery,
			Rulebook: bookName, HashAlgorithm: "sha256-v1",
		},
		Genesis: spec.GenesisDeclaration{
			DeclarationMark: mark, Checkpoint: spec.GenesisCheckpoint{Ref: "checkpoint.genesis", Provenance: bookName},
			EntranceAnchors: []spec.LocationID{loc}, SeedCommitment: w.weatherDigest,
			Residents: w.seats, InitialEntities: []spec.InitialEntity{{
				EntityID: "basin", Archetype: "land", Location: loc, Provenance: "genesis",
				Components: components,
			}},
		},
		Ontology: spec.OntologyDeclaration{
			DeclarationMark: mark,
			Components: []spec.ComponentDeclaration{
				{ComponentID: "location", Kind: spec.ValueID, Default: location},
				{ComponentID: "life-state", Kind: spec.ValueString, Default: active, Enum: []string{"active"}},
			},
			Archetypes: []spec.ArchetypeDeclaration{
				{ArchetypeID: "person", Required: []spec.ComponentID{"location", "life-state"}},
				{ArchetypeID: "land", Required: []spec.ComponentID{"location", "bodies", "looks", "plans", "entries"}},
			},
		},
		Space: spec.SpaceDeclaration{
			DeclarationMark: mark, Unit: "millimetre", Locations: []spec.LocationDeclaration{{LocationID: loc}},
		},
		Verbs: spec.VerbsDeclaration{DeclarationMark: mark},
		Laws:  spec.LawsDeclaration{DeclarationMark: mark},
		Time: spec.TimeDeclaration{
			DeclarationMark: mark, Clock: spec.WorldClock{Unit: "prayer", Nanoseconds: 1, End: max},
			EntryWindows:      []spec.MomentRange{{End: 0}},
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: loc, End: max, CheckpointRef: "checkpoint.genesis"}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "exact", End: max, StepMoments: 1, Resolution: loc}},
			LawEpochs:         []spec.LawEpoch{{LawEpochID: spec.LawEpochID(fmt.Sprintf("winter-v%d", w.version())), LawVersions: map[spec.LawID]string{}}},
		},
		Dynamics: spec.DynamicsDeclaration{
			DeclarationMark: mark, Chance: spec.ChanceNone,
			Drivers: []spec.DriverDeclaration{{
				DriverID: "dormant", Origin: spec.OriginWorldDriver, Cadence: 1,
				Trigger: spec.Clause{Op: "false"}, Emits: "look",
			}},
		},
		Lifecycle: spec.DestinyDeclaration{
			DeclarationMark: mark, Terminal: spec.TerminalNone, InitialState: spec.LifeActive,
		},
		Boundary: spec.ThresholdDeclaration{
			DeclarationMark: mark, Entry: spec.EntryNone,
			Export: spec.ExportEdict{MemoryMode: spec.MemoryModeNone, LedgerMode: "lineage-attestation", BodyMode: "remain-in-aion"},
		},
		Materialization: spec.SubstanceDeclaration{
			DeclarationMark: mark, Substance: spec.SubstanceGenesisComplete,
			TemporaryState: spec.TemporaryStateEdict{Discardable: true},
		},
		Observation: spec.GazeDeclaration{
			DeclarationMark: mark, MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeNone},
			GenesisDelivery: spec.GenesisDeliveryAllDeclared,
		},
	}
	for _, key := range []spec.ComponentID{"bodies", "looks", "plans", "entries"} {
		r.Ontology.Components = append(r.Ontology.Components, spec.ComponentDeclaration{
			ComponentID: key, Kind: spec.ValueObject, Default: json.RawMessage("{}"),
		})
	}
	components["location"] = location
	var verbs []string
	for _, binding := range winterLaws {
		name := binding.name
		verbs = append(verbs, name)
		verb, law := spec.VerbID(name), spec.LawID("law."+name)
		origins := []spec.IntentOrigin{spec.OriginResidentWill}
		if name == "look" {
			origins = append(origins, spec.OriginWorldDriver)
		}
		r.Verbs.Verbs = append(r.Verbs.Verbs, spec.VerbDeclaration{
			VerbID: verb, TargetKind: "none", GoverningLaw: law, Origins: origins,
			Capability: spec.CapabilityID("act." + name), TemporalMode: "instant",
			Arguments: []spec.ArgumentDeclaration{{Name: "item", Kind: spec.ValueString, Required: true}},
		})
		var effects []spec.Effect
		for _, path := range binding.writes {
			effects = append(effects, spec.Effect{Op: "set", Path: path, Value: encodeNative(map[string]string{"from": w.lawImpl(name)})})
		}
		r.Laws.Laws = append(r.Laws.Laws, spec.LawDeclaration{
			LawID: law, Version: bookVersion, Implementation: w.lawImpl(name), Governs: []spec.VerbID{verb},
			Reads: binding.reads, Writes: binding.writes, Precondition: spec.Clause{Op: "true"}, Effects: effects,
		})
		r.Time.LawEpochs[0].LawVersions[law] = bookVersion
	}
	r.Identity.RulebookBinding = &spec.RulebookBinding{Version: bookVersion, Surface: verbs}
	zero := int64(0)
	show := spec.DisclosureDisclosed
	for _, seat := range w.seats {
		r.Genesis.InitialEntities = append(r.Genesis.InitialEntities, spec.InitialEntity{
			EntityID: seat.EntityID, Archetype: "person", Location: loc, Provenance: "genesis",
			Components: map[spec.ComponentID]json.RawMessage{"location": location, "life-state": active},
		})
		r.Observation.Profiles = append(r.Observation.Profiles, spec.GazeProfile{
			ProfileID: seat.ProfileID, ExposureDeltaMK: &zero, Channels: []string{"local"},
			Fields: []spec.GazeField{{Name: "dawn", SourcePath: statePath, Transform: gazeImpl,
				Visibility: spec.VisibilityEdict{
					Existence: show, Metadata: show, PayloadHash: show, Payload: show, Audience: spec.AudienceResident,
				},
			}},
		})
	}
	return r
}

func (w winterRealm) summon() (*kernel.HostedRealm, error) {
	bookVersion, gaze := w.bookVersion(), w.gazeBinding()
	offers := []genesis.HostBinding{gaze}
	bindings := kernel.RuntimeBindings{
		Laws:       map[string]genesis.LawImplementation{},
		Transforms: map[string]genesis.ObservationTransform{gaze.Implementation: w.project},
	}
	var verbs []string
	for _, binding := range winterLaws {
		name := binding.name
		verbs = append(verbs, name)
		impl := w.lawImpl(name)
		offers = append(offers, genesis.HostBinding{Kind: genesis.HostLaw, Implementation: impl,
			Version: bookVersion, Reads: binding.reads, Writes: binding.writes})
		bindings.Laws[impl] = w.apply
	}
	for index := range offers {
		meta := &offers[index]
		digest, err := genesis.SealHostBinding(*meta)
		if err != nil {
			return nil, err
		}
		meta.Digest = digest
	}
	registry, err := genesis.NewHostRegistry(offers...)
	if err != nil {
		return nil, err
	}
	book := genesis.HostBook{Name: bookName, Version: bookVersion, Surface: verbs}
	book.Digest, err = genesis.SealHostBook(book)
	if err != nil {
		return nil, err
	}
	registry, err = registry.OfferBooks(book)
	if err != nil {
		return nil, err
	}
	host, err := kernel.NewHost(registry, bindings)
	if err != nil {
		return nil, err
	}
	doc, err := genesis.SealAuthoredScripture(w.realm())
	if err != nil {
		return nil, err
	}
	return host.Summon(doc)
}

func (w winterRealm) project(inv genesis.ObservationInvocation) (any, error) {
	state, err := readFact[State](inv.Value)
	if err != nil {
		return nil, err
	}
	for index, seat := range w.seats {
		if inv.ProfileID != seat.ProfileID {
			continue
		}
		id := index + 1
		if !slices.Contains(active(state), id) {
			return encodeNative(map[string]bool{"closed": true}), nil
		}
		return encodeNative(w.makeAsk(state, id)), nil
	}
	return nil, errors.New("gaze: no such resident")
}

func rejectPlan(why string) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, why)
}

func (w winterRealm) apply(inv genesis.LawInvocation) (result genesis.LawImplementationResult, err error) {
	if inv.Prayer.RunID != w.run || inv.Prayer.Origin != spec.OriginResidentWill {
		return rejectPlan("foreign world or origin")
	}
	state, err := readFact[State](inv.Reads[statePath])
	if err != nil {
		return result, err
	}
	looks, err := readFact[dawnLooks](inv.Reads[looksPath])
	if err != nil {
		return result, err
	}
	ids := active(state)
	var args map[string]string
	if err := json.Unmarshal(inv.Prayer.Payload, &args); err != nil || len(args) != 1 {
		return rejectPlan("one item required")
	}
	if inv.Prayer.VerbID == "look" {
		if looks.Count >= len(ids) || w.seats[ids[looks.Count]-1].SelfID != inv.Subject.SelfID || args["item"] != "dawn" {
			return rejectPlan("look is restricted to this dawn's next living resident")
		}
		looks.Count++
		result.Values = map[string]any{looksPath: encodeNative(looks)}
		return result, nil
	}
	plans, err := readFact[dawnPlans](inv.Reads[plansPath])
	if err != nil {
		return result, err
	}
	next := len(plans.Answers)
	if looks.Count != len(ids) || next >= len(ids) || w.seats[ids[next]-1].SelfID != inv.Subject.SelfID {
		return rejectPlan("the complete dawn, a living author and one plan per resident are required")
	}
	var answer Answer
	if err := strictNative([]byte(args["item"]), &answer); err != nil {
		return rejectPlan("bad answer shape")
	}
	if err := answer.check(w.makeAsk(state, ids[next]), w.planDays()); err != nil {
		return rejectPlan(err.Error())
	}
	final := next == len(ids)-1
	if final != (inv.Prayer.VerbID == "settle") {
		return rejectPlan("only this dawn's last resident commits settlement")
	}
	plans.Answers = append(plans.Answers, answer)
	if !final {
		result.Values = map[string]any{plansPath: encodeNative(plans)}
		return result, nil
	}
	day := state.Day
	entries := settle(&state, plans.Answers, w.weather.Days)
	if state.Day <= day {
		return result, fmt.Errorf("winter law: dawn %d did not advance", day)
	}
	result.Values = map[string]any{
		statePath: encodeNative(state), looksPath: encodeNative(dawnLooks{}),
		plansPath: encodeNative(dawnPlans{}), entriesPath: encodeNative(dawnRecord{Day: day, Entries: entries}),
	}
	return result, nil
}
