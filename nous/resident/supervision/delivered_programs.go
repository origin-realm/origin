package supervision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// DeliveredPrograms replaces one declared resident's entire choice menu
// for one phase. No choice is selected by the Host. Each pinned choice
// carries a single string argument: the exact program authored for that ID.
// For example, {"consume":"code"} in this menu keeps its "consume" key;
// the value in the submitted prayer is the existing JSON invocation
// {reference, delivery, program} as a string. IDs, verbs and programs stay
// fixed. There is no new Invoke verb, program generation, grant or implied
// consent. The world still adjudicates the selected ordinary prayer.
//
// Reference lists every field of the flat string-valued offer, in the order
// required by its wire contract. The only source is this resident's own
// observation[Field][Offer] immediately preceding the phase. All alternatives
// share that one causal parent. No callback, expression or previous offer
// can supply the input, even when a later phase is being inspected.
type DeliveredPrograms struct {
	Phase     string            `json:"phase"`
	Field     string            `json:"field"`
	Offer     string            `json:"offer"`
	Reference []string          `json:"reference"`
	Choices   []resident.Choice `json:"choices"`
}

func (menu DeliveredPrograms) validate(limit int) error {
	ordinal, ok := contentPhaseOrdinal(menu.Phase)
	if !ok || ordinal < 2 || ordinal > limit || menu.Field == "" || menu.Offer == "" ||
		len(menu.Reference) == 0 || len(menu.Choices) == 0 || len(menu.Choices) > 32 {
		return fmt.Errorf("%w: incomplete delivered program menu", ErrInvalid)
	}
	keys := map[string]bool{}
	for _, name := range menu.Reference {
		if name == "" || keys[name] {
			return fmt.Errorf("%w: invalid reference field", ErrInvalid)
		}
		keys[name] = true
	}
	seen := map[string]bool{}
	for _, choice := range menu.Choices {
		if choice.ID == "" || len(choice.ID) > 64 || strings.IndexFunc(choice.ID, func(r rune) bool { return r < '!' || r > '~' }) >= 0 ||
			choice.VerbID == "" || seen[choice.ID] || len(choice.Targets) != 0 {
			return fmt.Errorf("%w: invalid delivered program choice", ErrInvalid)
		}
		seen[choice.ID] = true
		if _, _, err := programArgument(choice.Payload); err != nil {
			return err
		}
	}
	return nil
}

func programArgument(raw json.RawMessage) (string, string, error) {
	var argument map[string]string
	if json.Unmarshal(raw, &argument) == nil && len(argument) == 1 {
		encoded, err := json.Marshal(argument)
		for key, program := range argument {
			if err == nil && bytes.Equal(encoded, raw) && key != "" && program != "" {
				return key, program, nil
			}
		}
	}
	return "", "", fmt.Errorf("%w: expected one exact program argument", ErrInvalid)
}

func (menu DeliveredPrograms) bind(p spec.Percept, moment spec.WorldMoment) ([]resident.Choice, error) {
	bad := fmt.Errorf("%w: missing or ambiguous delivered program offer", ErrConflict)
	if p.Sanctify() != nil || moment == 0 || p.WorldTime != moment-1 ||
		len(p.SourceEvents) != 1 || p.SourceEvents[0] != p.DeliveryEventID {
		return nil, bad
	}
	value, err := spec.CanonicalValue(p.Observation)
	if err != nil {
		return nil, bad
	}
	canonical, err := spec.CanonicalOwnedBytes(value)
	if err != nil || !bytes.Equal(canonical, p.Observation) {
		return nil, bad
	}
	observation, _ := value.(map[string]any)
	field, _ := observation[menu.Field].(map[string]any)
	offer, _ := field[menu.Offer].(map[string]any)
	if len(offer) != len(menu.Reference) {
		return nil, bad
	}
	var ref bytes.Buffer
	ref.WriteByte('{')
	for i, key := range menu.Reference {
		text, ok := offer[key].(string)
		if !ok || text == "" {
			return nil, bad
		}
		if i != 0 {
			ref.WriteByte(',')
		}
		name, _ := json.Marshal(key)
		val, _ := json.Marshal(text)
		ref.Write(name)
		ref.WriteByte(':')
		ref.Write(val)
	}
	ref.WriteByte('}')
	choices := owned(menu.Choices)
	for i, choice := range choices {
		key, program, err := programArgument(choice.Payload)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(struct {
			Reference json.RawMessage `json:"reference"`
			Delivery  spec.EventID    `json:"delivery"`
			Program   string          `json:"program"`
		}{ref.Bytes(), p.DeliveryEventID, program})
		if err != nil {
			return nil, err
		}
		choices[i].Targets = nil
		choices[i].Payload, err = json.Marshal(map[string]string{key: string(body)})
		if err != nil {
			return nil, err
		}
	}
	return choices, nil
}

// Check the sealed plan against its own prehistory, including a planned
// phase without any prepared attempt. The final ledger tail is not evidence
// of what was available when this resident's menu was frozen.
func checkDeliveredPrograms(cfg Config, index int, phase PhaseRecord, before []chronos.AionDecree) error {
	plan := phase.Plan
	if len(plan.Requests) != len(cfg.Residents) || plan.PhaseID != fmt.Sprintf("phase-%04d", index+1) {
		return fmt.Errorf("%w: declared phase ordinal", ErrConflict)
	}
	for i, member := range cfg.Residents {
		req := plan.Requests[i]
		menu := member.Programs
		if menu == nil || menu.Phase != plan.PhaseID {
			if len(req.CausalParents) != 0 {
				return fmt.Errorf("%w: unexpected program parent", ErrConflict)
			}
			continue
		}
		identity := fmt.Sprintf("%s-member-%d", plan.PhaseID, i+1)
		if req.Content != nil || len(req.CausalParents) != 1 || req.SelfID != member.SelfID ||
			req.RequestID != identity || req.PrayerID != spec.PrayerID("prayer."+identity) {
			return fmt.Errorf("%w: expected one parent on the resident's own program request", ErrConflict)
		}
		var seen bool
		for j := len(before) - 1; j >= 0; j-- {
			deed := before[j]
			v, present := deed.Percepts[string(member.SelfID)]
			if !present {
				continue
			}
			raw, err := spec.CanonicalBytes(v)
			var delivered genesis.ObservationDelivery
			if err != nil || json.Unmarshal(raw, &delivered) != nil {
				return fmt.Errorf("%w: unreadable program delivery", ErrConflict)
			}
			p := delivered.Percept
			if deed.Event.EventID != req.CausalParents[0] || deed.Event.RunID != plan.RunID || deed.Event.AionContentHash != plan.Scripture ||
				p.DeliveryEventID != deed.Event.EventID || p.WorldTime != deed.Event.WorldTime ||
				p.SelfID != member.SelfID || p.IncarnationID != req.IncarnationID || p.MindEpochID != req.MindEpochID ||
				(i < len(phase.Attempts) && !equalValue(phase.Attempts[i].Percept, p)) {
				return fmt.Errorf("%w: program delivery differs from the phase prefix", ErrConflict)
			}
			expected, err := menu.bind(p, plan.ExpectedMoment)
			if err != nil || !sameWorkValue(req.Choices, expected) {
				return fmt.Errorf("%w: materialized program choices differ", ErrConflict)
			}
			seen = true
			break
		}
		if !seen {
			return fmt.Errorf("%w: no preceding program delivery", ErrConflict)
		}
	}
	return nil
}

// A world can replay even if a stored answer or proposal was changed.
// Verification needs the same frozen-attempt check as Open and Inspect.
func verifyProgramAttempts(runtime *kernel.Runtime, state State) error {
	if state.Config.PopulationVersion != DeclaredPopulationVersion {
		return nil
	}
	for _, phase := range state.Phases {
		for i, record := range phase.Attempts {
			menu := state.Config.Residents[i].Programs
			if menu != nil && menu.Phase == phase.Plan.PhaseID {
				if _, err := resident.Restore(runtime, record, func(uint64, resident.Record) error { return ErrConflict }); err != nil {
					return fmt.Errorf("%w: saved program attempt: %v", ErrConflict, err)
				}
			}
		}
	}
	return nil
}
