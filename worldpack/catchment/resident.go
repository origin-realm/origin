package catchment

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

type State struct {
	Reserve     int64 `json:"reserve"`
	Effort      int64 `json:"effort"`
	Store       int64 `json:"store"`
	Obstruction int64 `json:"obstruction"`
	Reading     int64 `json:"reading"`
}
type PublicState struct {
	Reserve int64 `json:"reserve"`
	Effort  int64 `json:"effort"`
	Reading int64 `json:"reading"`
}

func Facts(runtime *kernel.Runtime) (State, error) {
	var state State
	entries := []struct {
		path   string
		target *int64
	}{
		{path: ReservePath, target: &state.Reserve},
		{path: EffortPath, target: &state.Effort},
		{path: StorePath, target: &state.Store},
		{path: ObstructionPath, target: &state.Obstruction},
		{path: ReadingPath, target: &state.Reading},
	}
	for _, entry := range entries {
		fact, err := runtime.Behold(entry.path)
		if err != nil {
			return State{}, err
		}
		value, err := whole(fact.Value)
		if err != nil {
			return State{}, err
		}
		*entry.target = value
	}
	return state, nil
}

type InspectionMemory struct {
	Moment  spec.WorldMoment `json:"moment"`
	Value   int64            `json:"value"`
	Percept spec.Percept     `json:"percept"`
}
type ActionMemory struct {
	Moment         spec.WorldMoment `json:"moment"`
	Choice         string           `json:"choice"`
	Outcome        string           `json:"outcome"`
	Percept        *spec.Percept    `json:"percept,omitempty"`
	BaselineChoice string           `json:"baseline_choice,omitempty"`
	HandoffChanged bool             `json:"handoff_changed_choice,omitempty"`
}
type ExperimentMemory struct {
	Policy     ExperimentPolicy `json:"policy"`
	ConfigSeal spec.Hash        `json:"config_seal"`
	Lesson     *collectLesson   `json:"collect_lesson,omitempty"`
}
type Memory struct {
	Version    uint32            `json:"version"`
	Inspection *InspectionMemory `json:"inspection,omitempty"`
	Cleared    bool              `json:"cleared"`
	Actions    []ActionMemory    `json:"actions"`
	Experiment *ExperimentMemory `json:"experiment,omitempty"`
}
type ExperimentMemorySummary struct {
	Policy        ExperimentPolicy    `json:"policy"`
	Actions       []ActionMemory      `json:"actions"`
	PriorCollects []collectExperience `json:"prior_collects,omitempty"`
}
type MemorySummary struct {
	InspectionMoment    *spec.WorldMoment        `json:"inspection_moment,omitempty"`
	ObservedObstruction *int64                   `json:"observed_obstruction,omitempty"`
	Cleared             bool                     `json:"cleared"`
	Experiment          *ExperimentMemorySummary `json:"experiment,omitempty"`
}

func (memory Memory) Summary() MemorySummary {
	summary := MemorySummary{Cleared: memory.Cleared}
	if memory.Inspection != nil {
		moment, value := memory.Inspection.Moment, memory.Inspection.Value
		summary.InspectionMoment = &moment
		summary.ObservedObstruction = &value
	}
	if memory.Experiment != nil {
		summary.Experiment = &ExperimentMemorySummary{
			Policy: memory.Experiment.Policy, Actions: append([]ActionMemory(nil), memory.Actions...),
		}
		if lesson := memory.Experiment.Lesson; lesson != nil {
			for _, witness := range lesson.Witnesses {
				if !lesson.omits(witness.step()) {
					summary.Experiment.PriorCollects = append(summary.Experiment.PriorCollects, witness.Experience)
				}
			}
		}
	}
	return summary
}

func RequestFor(moment spec.WorldMoment, memory Memory) resident.Request {
	return requestForSummary(moment, memory.Summary())
}

func RequestForExperiment(moment spec.WorldMoment, memory Memory) resident.Request {
	if memory.Experiment == nil {
		panic("catchment: experiment request has no experiment memory")
	}
	return requestForSummary(moment, memory.Summary())
}

func requestForSummary(moment spec.WorldMoment, memory MemorySummary) resident.Request {
	identity := fmt.Sprintf("catchment-%03d", moment)
	summary, _ := json.Marshal(memory)
	return resident.Request{
		RequestID:     identity,
		PrayerID:      spec.PrayerID("prayer-" + identity),
		SelfID:        KeeperSelf,
		IncarnationID: KeeperIncarnation,
		MindEpochID:   KeeperMind,
		Instruction:   "Keep freshwater available under finite effort. Decide from the authorized current observation and this fallible host memory only. memory=" + string(summary),
		Choices: []resident.Choice{
			{ID: "inspect", Description: "Spend one effort to inspect the obstruction; the reading is transient.", VerbID: VerbInspect, Payload: json.RawMessage(`{}`)},
			{ID: "collect", Description: "Spend one effort to request a two-unit transfer from catchment store to carried reserve.", VerbID: VerbCollect, Payload: json.RawMessage(`{}`)},
			{ID: "clear", Description: "Spend three effort to clear the obstruction; captured water changes only on later rain.", VerbID: VerbClear, Payload: json.RawMessage(`{}`)},
			{ID: "rest", Description: "Restore up to two effort, capped by the world.", VerbID: VerbRest, Payload: json.RawMessage(`{}`)},
		},
	}
}

func PrayerFor(moment spec.WorldMoment, choiceID string, memory Memory) (spec.Prayer, error) {
	request := RequestFor(moment, memory)
	for _, choice := range request.Choices {
		if choice.ID == choiceID {
			self, incarnation, mind := request.SelfID, request.IncarnationID, request.MindEpochID
			prayer := spec.Prayer{
				IntentID:      request.PrayerID,
				RunID:         RunID,
				Origin:        spec.OriginResidentWill,
				SelfID:        &self,
				IncarnationID: &incarnation,
				MindEpochID:   &mind,
				VerbID:        choice.VerbID,
				Targets:       append([]string(nil), choice.Targets...),
				Payload:       append(json.RawMessage(nil), choice.Payload...),
				RequestedAt:   moment,
				CausalParents: append([]spec.EventID(nil), request.CausalParents...),
			}
			if err := prayer.Sanctify(); err != nil {
				return spec.Prayer{}, err
			}
			return prayer, nil
		}
	}
	return spec.Prayer{}, fmt.Errorf("catchment: choice %q is not offered", choiceID)
}

func ProposalPrayer(envelope *spec.SubmissionEnvelope) (spec.Prayer, error) {
	if envelope == nil {
		return spec.Prayer{}, errors.New("proposal has no envelope")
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

func LatestPercept(history []chronos.AionDecree) (spec.Percept, error) {
	return latestPerceptAt(history, ^spec.WorldMoment(0))
}

func latestPerceptAt(history []chronos.AionDecree, through spec.WorldMoment) (spec.Percept, error) {
	for index := len(history) - 1; index >= 0; index-- {
		deed := history[index]
		if deed.Event.WorldTime > through {
			continue
		}
		value, ok := deed.Percepts[string(KeeperSelf)]
		if !ok {
			continue
		}
		raw, err := spec.CanonicalBytes(value)
		if err != nil {
			return spec.Percept{}, err
		}
		var delivery genesis.ObservationDelivery
		if err := json.Unmarshal(raw, &delivery); err != nil {
			return spec.Percept{}, err
		}
		if err := delivery.Percept.Sanctify(); err != nil {
			return spec.Percept{}, err
		}
		if delivery.Percept.DeliveryEventID != deed.Event.EventID {
			return spec.Percept{}, errors.New("catchment: percept does not name its deed")
		}
		return delivery.Percept, nil
	}
	return spec.Percept{}, errors.New("catchment: no resident percept")
}

func PublicFromPercept(percept spec.Percept) (PublicState, error) {
	decoder := json.NewDecoder(bytes.NewReader(percept.Observation))
	decoder.UseNumber()
	var raw map[string]any
	if err := decoder.Decode(&raw); err != nil {
		return PublicState{}, err
	}
	reserve, err := whole(raw["reserve"])
	if err != nil {
		return PublicState{}, err
	}
	effort, err := whole(raw["effort"])
	if err != nil {
		return PublicState{}, err
	}
	reading, err := whole(raw["reading"])
	if err != nil {
		return PublicState{}, err
	}
	return PublicState{
		Reserve: reserve,
		Effort:  effort,
		Reading: reading,
	}, nil
}

func ApplyMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, history []chronos.AionDecree) (Memory, error) {
	return applyMemory(memory, ActionMemory{
		Moment:  moment,
		Choice:  choice,
		Outcome: outcome,
	}, history)
}

func ApplyExperimentMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, record resident.Record, history []chronos.AionDecree) (Memory, error) {
	if memory.Experiment == nil {
		return Memory{}, errors.New("catchment: experiment memory is missing")
	}
	if record.ExpectedMoment != moment {
		return Memory{}, errors.New("catchment: experiment attempt moment differs")
	}
	summary := memory.Summary()
	if err := EqualCanonical(record.Request, requestForSummary(moment, summary)); err != nil {
		return Memory{}, fmt.Errorf("catchment: experiment attempt request differs: %w", err)
	}
	baseline, err := baselineChoiceFor(record.Percept, summary)
	if err != nil {
		return Memory{}, err
	}
	changed := false
	if memory.Experiment.Lesson != nil {
		want, withoutLesson := baseline, baseline
		if baseline == "collect" {
			want, err = adaptiveCollectChoice(record.Percept, summary.Experiment.Actions, summary.Experiment.PriorCollects...)
			if err != nil {
				return Memory{}, err
			}
			withoutLesson, err = adaptiveCollectChoice(record.Percept, summary.Experiment.Actions)
			if err != nil {
				return Memory{}, err
			}
		}
		if choice != want {
			return Memory{}, errors.New("catchment: saved choice differs from the sealed handoff policy")
		}
		changed = want != withoutLesson
	}
	percept, err := ownPercept(record.Percept)
	if err != nil {
		return Memory{}, err
	}
	return applyMemory(memory, ActionMemory{
		Moment: moment, Choice: choice, Outcome: outcome,
		Percept: &percept, BaselineChoice: baseline, HandoffChanged: changed,
	}, history)
}

func applyMemory(memory Memory, action ActionMemory, history []chronos.AionDecree) (Memory, error) {
	memory.Actions = append(memory.Actions, action)
	moment, choice, outcome := action.Moment, action.Choice, action.Outcome
	if choice == "clear" && outcome == "granted" {
		memory.Cleared = true
	}
	if choice == "inspect" && outcome == "granted" {
		percept, err := latestPerceptAt(history, moment)
		if err != nil {
			return Memory{}, err
		}
		visible, err := PublicFromPercept(percept)
		if err != nil {
			return Memory{}, err
		}
		if visible.Reading < 0 {
			return Memory{}, errors.New("catchment: granted inspection yielded no reading")
		}
		memory.Inspection = &InspectionMemory{
			Moment:  moment,
			Value:   visible.Reading,
			Percept: percept,
		}
	}
	return memory, nil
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
