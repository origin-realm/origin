package sensory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const MemoryVersion uint32 = 1

// The four offered choices, in one fixed order with one fixed description.
const (
	ChoiceRun    = "run"
	ChoiceTumble = "tumble"
	ChoiceFeed   = "feed"
	ChoiceHold   = "hold"
)

// State is complete world truth for the cell. Most of it never reaches the
// controller; it exists so the trace and the conservation checks can read the
// authoritative facts directly.
type State struct {
	// Present only for the producer identity; no duplicate P or X inventory.
	Producer       *ProducerState `json:"producer,omitempty"`
	Site           int64          `json:"site"`
	Heading        int64          `json:"heading"`
	Energy         int64          `json:"energy"`
	Collapsed      int64          `json:"collapsed"`
	Motor          int64          `json:"motor"`
	Sensor         int64          `json:"sensor"`
	Intake         int64          `json:"intake"`
	Spend          int64          `json:"spend"`
	ClampHigh      int64          `json:"clamp_high"`
	ClampLow       int64          `json:"clamp_low"`
	Drawn          int64          `json:"drawn"`
	AlphaSite      int64          `json:"alpha_site"`
	AlphaLigand    int64          `json:"alpha_ligand"`
	AlphaSubstrate int64          `json:"alpha_substrate"`
	BetaSite       int64          `json:"beta_site"`
	BetaLigand     int64          `json:"beta_ligand"`
	BetaSubstrate  int64          `json:"beta_substrate"`
	Base           int64          `json:"base_ligand"`
	Switch         int64          `json:"switch_moment"`
}

// Sensed is everything the controller is permitted to receive about the world
// at one moment. Both members are quantized bands, not raw world values.
type Sensed struct {
	Signal int64 `json:"signal"`
	Vigor  int64 `json:"vigor"`
}

// Facts reads authoritative world truth through the runtime's own reader.
func Facts(runtime *kernel.Runtime) (State, error) {
	var state State
	entries := []struct {
		path   string
		target *int64
	}{
		{SitePath, &state.Site}, {HeadingPath, &state.Heading}, {EnergyPath, &state.Energy},
		{CollapsedPath, &state.Collapsed}, {MotorPath, &state.Motor}, {SensorPath, &state.Sensor},
		{IntakePath, &state.Intake}, {SpendPath, &state.Spend}, {ClampHighPath, &state.ClampHigh},
		{ClampLowPath, &state.ClampLow}, {DrawnPath, &state.Drawn},
		{AlphaSitePath, &state.AlphaSite}, {AlphaLigandPath, &state.AlphaLigand},
		{AlphaSubstratePath, &state.AlphaSubstrate}, {BetaSitePath, &state.BetaSite},
		{BetaLigandPath, &state.BetaLigand}, {BetaSubstratePath, &state.BetaSubstrate},
		{BasePath, &state.Base}, {SwitchPath, &state.Switch},
	}
	for _, entry := range entries {
		fact, err := runtime.Behold(entry.path)
		if err != nil {
			return State{}, err
		}
		value, err := number(fact.Value)
		if err != nil {
			return State{}, fmt.Errorf("sensory: %s: %w", entry.path, err)
		}
		*entry.target = value
	}
	return state, nil
}

// Conserved checks the two authored balances against world truth alone.
//
// Energy is an open system: substrate carries energy in and the basal charge
// and action costs carry it out. The cap discards a recorded amount, so the
// balance closes only when that discard is counted. ClampLow is the separately
// recorded charge the body could not pay before collapsing; it is not part of
// the balance and must never be spent.
func (state State) Conserved(field Field) error {
	return state.ConservedForBody(field, BodyDefault)
}

// ConservedForBody closes the ledger against the selected declared reserve.
// Conserved retains the original forty-unit body's compatibility contract.
func (state State) ConservedForBody(field Field, body BodyKind) error {
	if body == BodyProducer {
		if state.Producer == nil {
			return errors.New("sensory: producer budget requires the authoritative precursor and stage")
		}
		expected, err := FieldFor(ScenarioProducer)
		if err != nil || field != expected || state.Producer.Cut < 0 || state.Producer.Cut > MomentBudget {
			return errors.New("sensory: producer budget outside declared source/schedule")
		}
		return producerBudget(state.Producer.Precursor, state.AlphaSubstrate, state.BetaSubstrate,
			state.Drawn, state.Energy, state.Intake, state.Spend, state.ClampHigh, state.ClampLow)
	}
	initialEnergy, err := body.InitialEnergy()
	if err != nil {
		return err
	}
	balance := initialEnergy + state.Intake - state.Spend - state.ClampHigh
	if state.Energy != balance {
		return fmt.Errorf("sensory: energy %d does not close the ledger %d+%d-%d-%d=%d",
			state.Energy, initialEnergy, state.Intake, state.Spend, state.ClampHigh, balance)
	}
	substrate := state.AlphaSubstrate + state.BetaSubstrate + state.Drawn
	declared := field.AlphaSubstrate + field.BetaSubstrate
	if substrate != declared {
		return fmt.Errorf("sensory: substrate %d+%d+%d does not close the declared %d",
			state.AlphaSubstrate, state.BetaSubstrate, state.Drawn, declared)
	}
	if state.Intake != state.Drawn*EnergyPerUnit {
		return fmt.Errorf("sensory: intake %d is not %d drawn units at yield %d",
			state.Intake, state.Drawn, EnergyPerUnit)
	}
	return nil
}

// ActionMemory is one complete recorded transition. The Percept is the exact
// authorized delivery the decision consumed; nothing here is backfilled from a
// later moment or from a fact the controller was never given.
type ActionMemory struct {
	Moment  spec.WorldMoment `json:"moment"`
	Choice  string           `json:"choice"`
	Outcome string           `json:"outcome"`
	Signal  int64            `json:"signal"`
	Vigor   int64            `json:"vigor"`
	Percept spec.Percept     `json:"percept"`
}

// Memory is host-owned controller memory. It is deliberately not world truth
// and makes no claim to model receptor methylation or any other physiology.
// Its only authority is that every revision must be reconstructable from the
// recorded attempts and the committed history.
type Memory struct {
	Version    uint32         `json:"version"`
	Policy     Policy         `json:"policy"`
	Adaptation bool           `json:"adaptation"`
	ConfigSeal spec.Hash      `json:"config_seal"`
	Actions    []ActionMemory `json:"actions"`
}

// ActionDigest is one recorded transition as the controller is allowed to see
// it: the permitted bands, its own choice, and the public outcome.
type ActionDigest struct {
	Moment  spec.WorldMoment `json:"moment"`
	Choice  string           `json:"choice"`
	Outcome string           `json:"outcome"`
	Signal  int64            `json:"signal"`
	Vigor   int64            `json:"vigor"`
}

// MemorySummary is the exact controller-visible projection of Memory.
type MemorySummary struct {
	Policy     Policy         `json:"policy"`
	Adaptation bool           `json:"adaptation"`
	Actions    []ActionDigest `json:"actions"`
}

// InitialMemory is the empty revision written before the first decision.
func InitialMemory(config Config) Memory {
	return Memory{
		Version: MemoryVersion, Policy: config.Policy, Adaptation: config.Adaptation,
		ConfigSeal: config.Seal, Actions: []ActionMemory{},
	}
}

// Summary projects only permitted experience. Raw world values, position,
// heading and substrate never appear here.
func (memory Memory) Summary() MemorySummary {
	digests := make([]ActionDigest, len(memory.Actions))
	for index, action := range memory.Actions {
		digests[index] = ActionDigest{
			Moment: action.Moment, Choice: action.Choice, Outcome: action.Outcome,
			Signal: action.Signal, Vigor: action.Vigor,
		}
	}
	return MemorySummary{Policy: memory.Policy, Adaptation: memory.Adaptation, Actions: digests}
}

// RequestFor builds the complete host-owned decision input for one moment.
func RequestFor(moment spec.WorldMoment, memory Memory) resident.Request {
	identity := fmt.Sprintf("cell-%03d", moment)
	summary, _ := json.Marshal(memory.Summary())
	return resident.Request{
		RequestID:     identity,
		PrayerID:      spec.PrayerID("prayer-" + identity),
		SelfID:        CellSelf,
		IncarnationID: CellIncarnation,
		MindEpochID:   CellMind,
		Instruction: "One authored cell on a finite lane. Decide from the authorized current " +
			"observation and this fallible host memory only. signal is a quantized chemical band; " +
			"vigor is a quantized energy band. No other world fact is delivered. " +
			"memory=" + string(summary),
		Choices: []resident.Choice{
			{ID: ChoiceRun, Description: "Translate one site along the current heading.", VerbID: VerbRun, Payload: json.RawMessage(`{}`)},
			{ID: ChoiceTumble, Description: "Reverse the current heading without translating.", VerbID: VerbTumble, Payload: json.RawMessage(`{}`)},
			{ID: ChoiceFeed, Description: "Attempt uptake from substrate at the present site.", VerbID: VerbFeed, Payload: json.RawMessage(`{}`)},
			{ID: ChoiceHold, Description: "Take no action this moment.", VerbID: VerbHold, Payload: json.RawMessage(`{}`)},
		},
	}
}

// PrayerFor rebuilds the exact host-owned prayer for one offered choice.
func PrayerFor(moment spec.WorldMoment, choiceID string, memory Memory) (spec.Prayer, error) {
	request := RequestFor(moment, memory)
	for _, choice := range request.Choices {
		if choice.ID != choiceID {
			continue
		}
		self, incarnation, mind := request.SelfID, request.IncarnationID, request.MindEpochID
		prayer := spec.Prayer{
			IntentID: request.PrayerID, RunID: RunID, Origin: spec.OriginResidentWill,
			SelfID: &self, IncarnationID: &incarnation, MindEpochID: &mind,
			VerbID:  choice.VerbID,
			Targets: append([]string(nil), choice.Targets...),
			Payload: append(json.RawMessage(nil), choice.Payload...),

			RequestedAt:   moment,
			CausalParents: append([]spec.EventID(nil), request.CausalParents...),
		}
		if err := prayer.Sanctify(); err != nil {
			return spec.Prayer{}, err
		}
		return prayer, nil
	}
	return spec.Prayer{}, fmt.Errorf("sensory: choice %q is not offered", choiceID)
}

// ProposalPrayer recovers the prayer a saved proposal envelope carries.
func ProposalPrayer(envelope *spec.SubmissionEnvelope) (spec.Prayer, error) {
	if envelope == nil {
		return spec.Prayer{}, errors.New("sensory: proposal has no envelope")
	}
	var prayer spec.Prayer
	if err := json.Unmarshal(envelope.Prayer, &prayer); err != nil {
		return spec.Prayer{}, err
	}
	if err := prayer.Sanctify(); err != nil {
		return spec.Prayer{}, err
	}
	return prayer, nil
}

// SensedFromPercept decodes the two permitted bands from one authorized
// delivery. It refuses any observation that carries a different shape.
func SensedFromPercept(percept spec.Percept) (Sensed, error) {
	decoder := json.NewDecoder(bytes.NewReader(percept.Observation))
	decoder.UseNumber()
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return Sensed{}, errors.New("sensory: observation must be one object")
	}
	raw := make(map[string]any, 2)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return Sensed{}, err
		}
		name, ok := key.(string)
		if !ok || (name != "signal" && name != "vigor") {
			return Sensed{}, errors.New("sensory: unexpected observation field")
		}
		if _, exists := raw[name]; exists {
			return Sensed{}, errors.New("sensory: duplicate observation field")
		}
		var value any
		if err := decoder.Decode(&value); err != nil {
			return Sensed{}, err
		}
		raw[name] = value
	}
	if _, err := decoder.Token(); err != nil {
		return Sensed{}, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return Sensed{}, errors.New("sensory: trailing observation data")
	}
	if len(raw) != 2 {
		return Sensed{}, fmt.Errorf("sensory: observation carries %d fields, expected signal and vigor", len(raw))
	}
	signal, err := number(raw["signal"])
	if err != nil {
		return Sensed{}, err
	}
	vigor, err := number(raw["vigor"])
	if err != nil {
		return Sensed{}, err
	}
	if signal < 0 || signal > BandCap || vigor < 0 || vigor > VigorBandCap {
		return Sensed{}, errors.New("sensory: observation lies outside the declared bands")
	}
	return Sensed{Signal: signal, Vigor: vigor}, nil
}

// ApplyMemory records one completed transition. It refuses a record that does
// not belong to the moment or that was not built from this exact memory.
func ApplyMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, record resident.Record) (Memory, error) {
	action, err := completedAction(memory, moment, choice, outcome, record)
	if err != nil {
		return Memory{}, err
	}
	// Each revision owns its entire past, including RawMessage and event slices.
	actions := make([]ActionMemory, len(memory.Actions), len(memory.Actions)+1)
	for index, previous := range memory.Actions {
		actions[index] = previous
		if actions[index].Percept, err = ownPercept(previous.Percept); err != nil {
			return Memory{}, err
		}
	}
	memory.Actions = append(actions, action)
	return memory, nil
}

func completedAction(memory Memory, moment spec.WorldMoment, choice, outcome string, record resident.Record) (ActionMemory, error) {
	if memory.Version != MemoryVersion || moment >= MomentBudget || uint64(len(memory.Actions)) != uint64(moment) {
		return ActionMemory{}, errors.New("sensory: memory transition is not the next authored moment")
	}
	if record.Phase != resident.PhaseSubmitted || choice != record.Answer || (outcome != "granted" && outcome != "denied") {
		return ActionMemory{}, errors.New("sensory: memory requires a submitted answer and a committed outcome")
	}
	if _, err := PrayerFor(moment, choice, memory); err != nil {
		return ActionMemory{}, err
	}
	if record.ExpectedMoment != moment {
		return ActionMemory{}, fmt.Errorf("sensory: attempt moment %d differs from %d", record.ExpectedMoment, moment)
	}
	if err := EqualCanonical(record.Request, RequestFor(moment, memory)); err != nil {
		return ActionMemory{}, fmt.Errorf("sensory: attempt request differs from this memory: %w", err)
	}
	sensed, err := SensedFromPercept(record.Percept)
	if err != nil {
		return ActionMemory{}, err
	}
	percept, err := ownPercept(record.Percept)
	if err != nil {
		return ActionMemory{}, err
	}
	return ActionMemory{
		Moment: moment, Choice: choice, Outcome: outcome,
		Signal: sensed.Signal, Vigor: sensed.Vigor, Percept: percept,
	}, nil
}

func ownPercept(percept spec.Percept) (spec.Percept, error) {
	raw, err := spec.CanonicalBytes(percept)
	if err != nil {
		return spec.Percept{}, err
	}
	var owned spec.Percept
	if err := json.Unmarshal(raw, &owned); err != nil {
		return spec.Percept{}, err
	}
	return owned, nil
}

// EqualCanonical compares two values by their canonical bytes.
func EqualCanonical(left, right any) error {
	equal, err := spec.CanonicalEqual(left, right)
	if err != nil {
		return err
	}
	if !equal {
		return errors.New("canonical values differ")
	}
	return nil
}
