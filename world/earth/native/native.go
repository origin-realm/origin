// Package native binds the Earth integrator to one ORIGIN world and clock.
// The ledger stores compact day receipts, not another copy of all cell arrays.
package native

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/model"
)

const (
	version                        = "1.0.0"
	dayPath                        = "entities.earth.committed-day"
	receiptPath                    = "entities.earth.receipt"
	sourcePath                     = "entities.earth.source"
	dayVerb            spec.VerbID = "earth-day"
	dayImplementation              = "earth/coupled-day-v1"
	viewImplementation             = "earth/receipt-view-v1"
)

// Runner is the trusted single-writer operator. Step is also invoked during
// native verification replay and must rebuild the same result from the sealed
// previous receipt and archived inputs. It must not depend on invocation count.
type Runner struct {
	Out            string
	ManifestSHA256 string
	PhysicsV2      *PhysicsV2
	PhysicsV3      *PhysicsV3
	Limit          int
	Initial        model.DayReceipt
	Step           func(previous model.DayReceipt, day int) (model.DayReceipt, error)
	// OnSettled runs only after durable ACK, never during verification replay.
	OnSettled func(model.DayReceipt) error
}

type History struct {
	AionID    string             `json:"aion_id"`
	WorldHash spec.Hash          `json:"world_hash"`
	RunID     spec.RunID         `json:"run_id"`
	Initial   model.DayReceipt   `json:"initial"`
	Days      []model.DayReceipt `json:"days"`
	// Cuts[day] names that day's native prefix, including genesis at day 0.
	Cuts      []chronos.PrefixAnchor `json:"day_cuts"`
	Head      chronos.PrefixAnchor   `json:"verified_head"`
	lastEvent spec.EventID
}

type compiled struct {
	config    kernel.ManagedRunConfig
	scripture []byte
	computed  *model.DayReceipt
}

func jsonBytes(value any) ([]byte, error) { return json.Marshal(value) }

func canonicalValue(value any) (any, error) {
	data, err := jsonBytes(value)
	if err != nil {
		return nil, err
	}
	return spec.CanonicalValue(json.RawMessage(data))
}

func validDigest(text string) bool {
	if len(text) != 64 {
		return false
	}
	_, err := hex.DecodeString(text)
	return err == nil
}

func validateReceipt(receipt model.DayReceipt, day int) error {
	if receipt.Day != day || !validDigest(receipt.StateSHA256) {
		return fmt.Errorf("earth native: invalid receipt for committed day %d", day)
	}
	return nil
}

func (r Runner) compile() (compiled, error) {
	if !filepath.IsAbs(r.Out) || r.Limit < 1 || r.Step == nil || !validDigest(r.ManifestSHA256) {
		return compiled{}, errors.New("earth native: absolute output, positive limit, step and manifest digest required")
	}
	if err := validateReceipt(r.Initial, 0); err != nil {
		return compiled{}, err
	}
	initial, err := jsonBytes(r.Initial)
	if err != nil {
		return compiled{}, err
	}
	modelVersion := version
	implementation := dayImplementation
	var parametersSHA256 string
	if r.PhysicsV2 != nil && r.PhysicsV3 != nil {
		return compiled{}, errors.New("earth native: physics profiles are mutually exclusive")
	}
	if r.PhysicsV2 != nil {
		parametersSHA256 = r.PhysicsV2.ParametersSHA256
		if !validDigest(parametersSHA256) {
			return compiled{}, errors.New("earth native: V2 parameters must have a canonical digest")
		}
		modelVersion = "2.0.0"
		implementation = "earth/coupled-day-v2"
	}
	if r.PhysicsV3 != nil {
		parametersSHA256 = r.PhysicsV3.ParametersSHA256
		if !validDigest(parametersSHA256) || parametersSHA256 != strings.ToLower(parametersSHA256) {
			return compiled{}, errors.New("earth native: V3 parameters must have a canonical digest")
		}
		modelVersion = "3.0.0"
		implementation = "earth/coupled-wet-graph-day-v3"
	}
	support := struct {
		ManifestSHA256   string `json:"manifest_sha256"`
		Limit            int    `json:"limit_days"`
		Version          string `json:"model_version"`
		ParametersSHA256 string `json:"physics_parameters_sha256,omitempty"`
	}{r.ManifestSHA256, r.Limit, modelVersion, parametersSHA256}
	source, err := jsonBytes(support)
	if err != nil {
		return compiled{}, err
	}
	sem := spec.DeclarationMark{Semantic: true}
	last := spec.WorldMoment(r.Limit - 1)
	const checkpoint = "checkpoint.earth"
	const lawID spec.LawID = "law.earth-day"
	defs := []spec.ComponentDeclaration{
		{ComponentID: "location", Kind: spec.ValueID, Default: json.RawMessage(`"globe"`)},
		{ComponentID: "life-state", Kind: spec.ValueString, Default: json.RawMessage(`"active"`), Enum: []string{"active"}},
		{ComponentID: "committed-day", Kind: spec.ValueInt, Default: json.RawMessage(`0`)},
		{ComponentID: "receipt", Kind: spec.ValueObject, Default: initial},
		{ComponentID: "source", Kind: spec.ValueObject, Default: source},
	}
	entity := spec.InitialEntity{EntityID: "earth", Archetype: "planet", Location: "globe", Components: map[spec.ComponentID]json.RawMessage{}, Provenance: "genesis"}
	archetype := spec.ArchetypeDeclaration{ArchetypeID: "planet"}
	for _, def := range defs {
		entity.Components[def.ComponentID] = def.Default
		archetype.Required = append(archetype.Required, def.ComponentID)
	}
	trigger := spec.Clause{Op: "lt", Path: dayPath, Value: json.RawMessage(fmt.Sprint(r.Limit))}
	reads := []string{dayPath, receiptPath, sourcePath}
	writes := []string{dayPath, receiptPath}
	law := spec.LawDeclaration{LawID: lawID, Version: modelVersion, Implementation: implementation, Governs: []spec.VerbID{dayVerb}, Reads: reads, Writes: writes, Precondition: trigger}
	for _, path := range writes {
		law.Effects = append(law.Effects, spec.Effect{Op: "set", Path: path, Value: json.RawMessage(`{"from":"` + implementation + `"}`)})
	}
	show := spec.DisclosureDisclosed
	realm := spec.Realm{
		Identity: spec.IdentityDeclaration{DeclarationMark: sem, AionID: "soliii.earth", Name: "Sol III coupled Earth", Version: modelVersion, ProtocolVersion: spec.ProtocolVersionVacancy, HashAlgorithm: "sha256-v1"},
		Genesis:  spec.GenesisDeclaration{DeclarationMark: sem, Checkpoint: spec.GenesisCheckpoint{Ref: checkpoint, At: 0, Provenance: "pinned-earth-inputs-and-model-assumptions"}, EntranceAnchors: []spec.LocationID{"globe"}, SeedCommitment: spec.ZeroDigest, InitialEntities: []spec.InitialEntity{entity}, Residents: []spec.DeclaredResident{}},
		Ontology: spec.OntologyDeclaration{DeclarationMark: sem, Components: defs, Archetypes: []spec.ArchetypeDeclaration{archetype}},
		Space:    spec.SpaceDeclaration{DeclarationMark: sem, Unit: "millimetre", Locations: []spec.LocationDeclaration{{LocationID: "globe"}}},
		Verbs:    spec.VerbsDeclaration{DeclarationMark: sem, Verbs: []spec.VerbDeclaration{{VerbID: dayVerb, TargetKind: "none", Origins: []spec.IntentOrigin{spec.OriginWorldDriver}, GoverningLaw: lawID, Capability: "act.earth-day", TemporalMode: "instant"}}},
		Laws:     spec.LawsDeclaration{DeclarationMark: sem, Laws: []spec.LawDeclaration{law}},
		Time: spec.TimeDeclaration{DeclarationMark: sem,
			Clock:             spec.WorldClock{Unit: "day", Nanoseconds: 86_400_000_000_000, Start: 0, End: last},
			EntryWindows:      []spec.MomentRange{{Start: 0, End: 0}},
			Chronostrata:      []spec.Chronostratum{{ChronostratumID: "earth-days", Start: 0, End: last, CheckpointRef: checkpoint}},
			SimulationRegimes: []spec.SimulationRegime{{RegimeID: "coupled-daily", Start: 0, End: last, StepMoments: 1, Resolution: "daily-86400s-nonleap"}},
			LawEpochs:         []spec.LawEpoch{{LawEpochID: "law-epoch.earth", Start: 0, LawVersions: map[spec.LawID]string{lawID: modelVersion}}}},
		Dynamics: spec.DynamicsDeclaration{DeclarationMark: sem, Chance: spec.ChanceNone, Drivers: []spec.DriverDeclaration{{DriverID: "driver.earth-day", Origin: spec.OriginWorldDriver, Cadence: 1, Trigger: trigger, Emits: dayVerb}}},
		// A profile specifies a possible view, not a resident. There is no
		// standing subject and hence no percept delivery or resident action.
		Observation:     spec.GazeDeclaration{DeclarationMark: sem, MemoryPolicy: spec.MemoryEdict{Mode: spec.MemoryModeNone}, Profiles: []spec.GazeProfile{{ProfileID: "world-receipt", Channels: []string{"daily-receipt"}, Fields: []spec.GazeField{{Name: "receipt", SourcePath: receiptPath, Transform: viewImplementation, Visibility: spec.VisibilityEdict{Existence: show, Metadata: show, PayloadHash: show, Payload: show, Audience: "resident"}}}}}},
		Lifecycle:       spec.DestinyDeclaration{DeclarationMark: sem, Terminal: spec.TerminalNone, InitialState: spec.LifeActive},
		Boundary:        spec.ThresholdDeclaration{DeclarationMark: sem, Entry: spec.EntryNone, Export: spec.ExportEdict{MemoryMode: spec.MemoryModeNone, LedgerMode: "lineage-attestation", BodyMode: "remain-in-aion"}},
		Materialization: spec.SubstanceDeclaration{DeclarationMark: sem, Substance: spec.SubstanceGenesisComplete, TemporaryState: spec.TemporaryStateEdict{Discardable: true}},
	}
	offered := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: implementation, Version: modelVersion, Reads: reads, Writes: writes},
		{Kind: genesis.HostTransform, Implementation: viewImplementation, Version: version, Reads: []string{receiptPath}},
	}
	host, err := genesis.SealAuthoredHost(offered)
	if err != nil {
		return compiled{}, err
	}
	scripture, err := genesis.SealAuthoredScripture(realm)
	if err != nil {
		return compiled{}, err
	}
	summoned, err := genesis.SummonRealm(scripture, host)
	if err != nil {
		return compiled{}, err
	}
	bindings := kernel.RuntimeBindings{Laws: map[string]genesis.LawImplementation{}, Transforms: map[string]genesis.ObservationTransform{
		viewImplementation: func(i genesis.ObservationInvocation) (any, error) { return i.Value, nil },
	}}
	computed := new(model.DayReceipt)
	bindings.Laws[implementation] = func(i genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		var previous model.DayReceipt
		prior, err := jsonBytes(i.Reads[receiptPath])
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		if err := json.Unmarshal(prior, &previous); err != nil {
			return genesis.LawImplementationResult{}, err
		}
		if err := validateReceipt(previous, int(i.Moment)); err != nil {
			return genesis.LawImplementationResult{}, err
		}
		dayBytes, err := jsonBytes(i.Reads[dayPath])
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		if string(dayBytes) != fmt.Sprint(previous.Day) {
			return genesis.LawImplementationResult{}, errors.New("earth native: prior receipt and world day disagree")
		}
		actualSource, err := spec.CanonicalBytes(i.Reads[sourcePath])
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		expectedSource, err := spec.CanonicalBytes(json.RawMessage(source))
		if err != nil || !bytes.Equal(actualSource, expectedSource) {
			return genesis.LawImplementationResult{}, errors.New("earth native: source support changed")
		}
		next, err := r.Step(previous, previous.Day+1)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		if err := validateReceipt(next, previous.Day+1); err != nil {
			return genesis.LawImplementationResult{}, err
		}
		*computed = next
		value, err := canonicalValue(next)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		return genesis.LawImplementationResult{Values: map[string]any{dayPath: int64(next.Day), receiptPath: value}}, nil
	}
	return compiled{config: kernel.ManagedRunConfig{Realm: summoned, Run: spec.RunID("run.earth." + string(summoned.ContentHash())), Resident: "", Bindings: bindings, JournalPath: filepath.Join(r.Out, "world.jsonl"), MomentPath: filepath.Join(r.Out, "moments.jsonl")}, scripture: scripture, computed: computed}, nil
}

func (r Runner) load() (compiled, error) {
	w, err := r.compile()
	if err != nil {
		return compiled{}, err
	}
	actual, err := os.ReadFile(filepath.Join(r.Out, "aion.json"))
	if err != nil {
		return compiled{}, err
	}
	if !bytes.Equal(actual, w.scripture) {
		return compiled{}, errors.New("earth native: archived realm differs from inputs, initial state or model")
	}
	return w, nil
}

func (r Runner) New() (err error) {
	w, err := r.compile()
	if err != nil {
		return err
	}
	info, err := os.Stat(r.Out)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("earth native: output is not a directory")
	}
	for _, name := range []string{"aion.json", "world.jsonl", "moments.jsonl"} {
		if _, err := os.Lstat(filepath.Join(r.Out, name)); !errors.Is(err, os.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("earth native: refuse existing %s", name)
		}
	}
	file, err := os.OpenFile(filepath.Join(r.Out, "aion.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(w.scripture); err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	run, err := kernel.CreateManagedRun(w.config)
	if err != nil {
		return err
	}
	return run.Close()
}

func (r Runner) Advance(from, until int) (receipt model.DayReceipt, err error) {
	w, err := r.load()
	if err != nil {
		return receipt, err
	}
	if from < 0 || until <= from || until > r.Limit {
		return receipt, errors.New("earth native: invalid requested day interval")
	}
	run, err := kernel.OpenManagedRun(w.config)
	if err != nil {
		return receipt, err
	}
	defer func() { err = errors.Join(err, run.Close()) }()
	next, err := run.NextMoment()
	if err != nil {
		return receipt, err
	}
	if int(next) != from {
		return receipt, fmt.Errorf("earth native: expected next moment %d, confirmed %d", from, next)
	}
	var lastEvent spec.EventID
	if r.OnSettled != nil {
		h, err := r.project(run.State(), run.ReadAcknowledgedHistoryPage, run.AcknowledgedPrefixAnchor)
		if err != nil {
			return receipt, err
		}
		lastEvent = h.lastEvent
	}
	for day := from + 1; day <= until; day++ {
		frozen, err := run.Freeze(spec.WorldMoment(day-1), nil)
		if err != nil {
			return receipt, err
		}
		if _, err = run.Drive(frozen.ID); err != nil {
			return receipt, err
		}
		if _, err = run.Settle(frozen.ID); err != nil {
			return receipt, err
		}
		if r.OnSettled != nil {
			receipt, lastEvent, err = settledAfter(run.ReadAcknowledgedHistoryPage, lastEvent, day)
			if err != nil {
				return receipt, err
			}
			if err = r.notify(receipt, *w.computed); err != nil {
				return receipt, err
			}
		}
	}
	h, err := r.project(run.State(), run.ReadAcknowledgedHistoryPage, run.AcknowledgedPrefixAnchor)
	if err != nil {
		return receipt, err
	}
	return h.last(), nil
}

// Recover acknowledges only a complete native attempt or drives an OPEN that
// never STARTED. An incomplete STARTED attempt remains held; it is not retried.
func (r Runner) Recover(day int) (receipt model.DayReceipt, err error) {
	w, err := r.load()
	if err != nil {
		return receipt, err
	}
	run, err := kernel.OpenManagedRun(w.config)
	if err != nil {
		return receipt, err
	}
	defer func() { err = errors.Join(err, run.Close()) }()
	state := run.State()
	if state.Open == nil || int(state.Open.Moment)+1 != day {
		return receipt, errors.New("earth native: named open day not found")
	}
	if !state.Started {
		if _, err = run.Drive(state.Open.ID); err != nil {
			return receipt, err
		}
	}
	if _, err = run.Settle(state.Open.ID); err != nil {
		return receipt, err
	}
	h, err := r.project(run.State(), run.ReadAcknowledgedHistoryPage, run.AcknowledgedPrefixAnchor)
	if err != nil {
		return receipt, err
	}
	receipt = h.last()
	if r.OnSettled != nil {
		if err = r.notify(receipt, *w.computed); err != nil {
			return receipt, err
		}
	}
	return receipt, nil
}

func (r Runner) Verify() (History, error) {
	w, err := r.load()
	if err != nil {
		return History{}, err
	}
	read, err := kernel.InspectManagedReceipts(w.config)
	if err != nil {
		return History{}, err
	}
	history, err := read.VerifiedHistory()
	if err != nil {
		return History{}, err
	}
	result, err := r.project(read.State(), history.ReadHistoryPage, history.PrefixAnchor)
	if err != nil {
		return History{}, err
	}
	result.AionID = string(w.config.Realm.Realm().Identity.AionID)
	result.WorldHash = w.config.Realm.ContentHash()
	result.RunID = w.config.Run
	return result, nil
}

func (h History) last() model.DayReceipt {
	if len(h.Days) == 0 {
		return h.Initial
	}
	return h.Days[len(h.Days)-1]
}

func (r Runner) notify(receipt, computed model.DayReceipt) error {
	actual, err := jsonBytes(receipt)
	if err != nil {
		return err
	}
	expected, err := jsonBytes(computed)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return fmt.Errorf("earth native: committed day %d differs from computed receipt", receipt.Day)
	}
	var owned model.DayReceipt
	if err := json.Unmarshal(actual, &owned); err != nil {
		return err
	}
	if err := r.OnSettled(owned); err != nil {
		return fmt.Errorf("earth native: day %d already committed; after-settlement callback: %w", receipt.Day, err)
	}
	return nil
}

func settledAfter(read func(kernel.HistoryPageRequest) (kernel.HistoryPage, error), after spec.EventID, day int) (model.DayReceipt, spec.EventID, error) {
	page, err := read(kernel.HistoryPageRequest{After: after, Limit: 4})
	if err != nil {
		return model.DayReceipt{}, "", err
	}
	if len(page.Deeds) != 2 || !page.Done || page.Deeds[0].Event.Type != "prayer.world-driver" || page.Deeds[1].Event.Type != "granted" || int(page.Deeds[1].Event.WorldTime)+1 != day {
		return model.DayReceipt{}, "", errors.New("earth native: callback lacks exactly one acknowledged day")
	}
	var payload struct {
		Writes map[string]json.RawMessage `json:"writes"`
	}
	if err := json.Unmarshal(page.Deeds[1].Event.Payload, &payload); err != nil {
		return model.DayReceipt{}, "", err
	}
	var receipt model.DayReceipt
	if err := json.Unmarshal(payload.Writes[receiptPath], &receipt); err != nil {
		return model.DayReceipt{}, "", err
	}
	if err := validateReceipt(receipt, day); err != nil {
		return model.DayReceipt{}, "", err
	}
	return receipt, page.Deeds[1].Event.EventID, nil
}

func (r Runner) project(state kernel.ManagedMomentState, read func(kernel.HistoryPageRequest) (kernel.HistoryPage, error), anchor func(spec.LedgerPosition) (chronos.PrefixAnchor, error)) (History, error) {
	if state.Open != nil {
		return History{}, kernel.ErrManagedMomentOpen
	}
	h := History{Initial: r.Initial, Days: []model.DayReceipt{}, Head: state.Head}
	req := kernel.HistoryPageRequest{Limit: 64}
	count := 0
	waiting := false
	for {
		page, err := read(req)
		if err != nil {
			return History{}, err
		}
		for _, d := range page.Deeds {
			count++
			h.lastEvent = d.Event.EventID
			if len(d.Event.Subjects) != 0 || len(d.Percepts) != 0 {
				return History{}, errors.New("earth native: uninhabited world contains a subject or percept")
			}
			if count == 1 {
				if d.Event.Type != "administration.genesis" || d.Checkpoint == nil {
					return History{}, errors.New("earth native: missing world birth")
				}
				if anchor != nil {
					cut, err := anchor(d.Event.LedgerPosition)
					if err != nil {
						return History{}, err
					}
					h.Cuts = append(h.Cuts, cut)
				}
				continue
			}
			day := len(h.Days) + 1
			if int(d.Event.WorldTime)+1 != day || d.Event.Origin != spec.OriginWorldDriver {
				return History{}, errors.New("earth native: non-daily native transition")
			}
			if !waiting {
				if d.Event.Type != "prayer.world-driver" {
					return History{}, errors.New("earth native: daily driver missing")
				}
				waiting = true
				continue
			}
			if d.Event.Type != "granted" || d.Checkpoint == nil {
				return History{}, errors.New("earth native: day did not settle as granted")
			}
			var payload struct {
				Prayer spec.Prayer                `json:"prayer"`
				Writes map[string]json.RawMessage `json:"writes"`
			}
			if err := json.Unmarshal(d.Event.Payload, &payload); err != nil {
				return History{}, err
			}
			if payload.Prayer.VerbID != dayVerb || payload.Prayer.Origin != spec.OriginWorldDriver {
				return History{}, errors.New("earth native: wrong daily law")
			}
			var receipt model.DayReceipt
			if err := json.Unmarshal(payload.Writes[receiptPath], &receipt); err != nil {
				return History{}, err
			}
			if err := validateReceipt(receipt, day); err != nil {
				return History{}, err
			}
			var committed int
			if err := json.Unmarshal(payload.Writes[dayPath], &committed); err != nil || committed != day {
				return History{}, errors.New("earth native: receipt disagrees with committed clock")
			}
			h.Days = append(h.Days, receipt)
			if anchor != nil {
				cut, err := anchor(d.Event.LedgerPosition)
				if err != nil {
					return History{}, err
				}
				h.Cuts = append(h.Cuts, cut)
			}
			waiting = false
		}
		if page.Done {
			break
		}
		req = kernel.HistoryPageRequest{Limit: 64, Cursor: page.Next}
	}
	if waiting || count != int(state.Head.Position) || count != 1+2*len(h.Days) {
		return History{}, errors.New("earth native: incomplete acknowledged history")
	}
	if len(h.Days) > 0 && (state.Latest == nil || !state.Latest.Final || int(state.Latest.Moment)+1 != h.last().Day || state.Latest.Anchor != state.Head) {
		return History{}, errors.New("earth native: last receipt is not the acknowledged day")
	}
	return h, nil
}
