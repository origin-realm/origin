package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	basalt "github.com/origin-realm/origin/kosmos/aions/basalt-cove"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

//go:embed aion.json
var authoredWorld []byte

const runID spec.RunID = "ignite-offline-blackstone-cove"

// These are the resident standings sealed into the native offline-v1
// declaration. Changing their wire values would also change replay inputs.
const (
	walkerSeat = "self.chao"
	keeperSeat = "self.wei"
)

var firstHour = time.Date(1858, 11, 3, 6, 0, 0, 0, time.UTC) // fictional local civil time

type coveTide struct {
	curve tideCurve
}

// tideCurve is used only in a fresh test world. Old ledgers keep their
// original driver exactly, including the first high tide at hour zero.
type tideCurve struct {
	Period uint64 `json:"period_hours"`
	Low    int    `json:"low_mm"`
	High   int    `json:"high_mm"`
}

func (t *coveTide) depth(moment spec.WorldMoment) int {
	c := t.curve
	if c.Period == 0 {
		legacy := [...]int{380, 350, 260, 170, 85, 40, 65, 150, 235, 315, 370, 400}
		return legacy[uint64(moment)%uint64(len(legacy))]
	}
	phase := int(uint64(moment) % c.Period)
	height := min(phase, int(c.Period)-phase)
	return c.High - height*(c.High-c.Low)/int(c.Period/2)
}

func makeWorld() (*kernel.Runtime, *genesis.SummonedRealm, []byte, error) {
	return makeWorldWithTide(&coveTide{})
}

func makeWorldWithTide(tide *coveTide) (*kernel.Runtime, *genesis.SummonedRealm, []byte, error) {
	var declaration spec.Realm
	if err := json.Unmarshal(authoredWorld, &declaration); err != nil {
		return nil, nil, nil, err
	}
	bindings := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: "basalt/cross-v1", Version: "0.1.0", Reads: []string{"subject.location", "causeway.water-mm", "subject.life-state"}, Writes: []string{"subject.location"}},
		{Kind: genesis.HostLaw, Implementation: "blackstone/tide-v1", Version: "0.1.0", Reads: []string{"causeway.water-mm"}, Writes: []string{"causeway.water-mm"}},
		{Kind: genesis.HostLaw, Implementation: "blackstone/mend-v1", Version: "0.1.0", Reads: []string{"subject.nets"}, Writes: []string{"subject.nets"}},
		{Kind: genesis.HostLaw, Implementation: "blackstone/wait-v1", Version: "0.1.0", Reads: []string{"causeway.water-mm", "subject.watch-hours"}, Writes: []string{"subject.watch-hours"}},
		{Kind: genesis.HostTransform, Implementation: "blackstone/value-v1", Version: "1.0.0", Reads: []string{"causeway.water-mm", "subject.location", "subject.nets"}},
	}
	for i := range bindings {
		digest, err := genesis.SealHostBinding(bindings[i])
		if err != nil {
			return nil, nil, nil, err
		}
		bindings[i].Digest = digest
	}
	host, err := genesis.NewHostRegistry(bindings...)
	if err != nil {
		return nil, nil, nil, err
	}
	// The first seal is only used to compute the facts' genesis checkpoint.
	declaration.Genesis.Checkpoint.StateHash = genesis.EmptyStateSeal
	provisional, _, err := summon(declaration, host)
	if err != nil {
		return nil, nil, nil, err
	}
	state, err := genesis.OpenState(provisional)
	if err != nil {
		return nil, nil, nil, err
	}
	_, pin, err := state.PreviewGenesis(
		spec.EventID(declaration.Genesis.Checkpoint.Ref), declaration.Genesis.Checkpoint.At, provisional.InitialFacts(),
	)
	if err != nil {
		return nil, nil, nil, err
	}
	declaration.Genesis.Checkpoint.StateHash = pin
	realm, pack, err := summon(declaration, host)
	if err != nil {
		return nil, nil, nil, err
	}
	unchanged := func(genesis.LawInvocation) (genesis.LawImplementationResult, error) {
		return genesis.LawImplementationResult{}, nil
	}
	runtime, err := kernel.NewRuntime(realm, runID, walkerSeat, kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			"basalt/cross-v1": basalt.RuntimeBindings(realm).Laws["basalt/cross-v1"],
			"blackstone/tide-v1": func(in genesis.LawInvocation) (genesis.LawImplementationResult, error) {
				return genesis.LawImplementationResult{Values: map[string]any{"causeway.water-mm": int64(tide.depth(in.Moment))}}, nil
			},
			"blackstone/mend-v1": unchanged,
			"blackstone/wait-v1": unchanged,
		},
		Transforms: map[string]genesis.ObservationTransform{
			"blackstone/value-v1": func(in genesis.ObservationInvocation) (any, error) { return in.Value, nil },
		},
	})
	return runtime, realm, pack, err
}

func summon(declaration spec.Realm, host genesis.HostRegistry) (*genesis.SummonedRealm, []byte, error) {
	pin, err := spec.ComputeContentHash(declaration)
	if err != nil {
		return nil, nil, err
	}
	declaration.Identity.ContentHash = pin
	pack, err := json.MarshalIndent(declaration, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	realm, err := genesis.SummonRealm(pack, host)
	return realm, pack, err
}

func prayerID(moment spec.WorldMoment, seat spec.SelfID) spec.PrayerID {
	return spec.PrayerID(fmt.Sprintf("h%d-%s", moment, strings.TrimPrefix(string(seat), "self.")))
}

// Offer actions, not verdicts. Walker tries the crossing each hour; NetKeeper
// tends the nets for two hours and spends the third watching the tide.
func rule(seat spec.SelfID, moment spec.WorldMoment) spec.VerbID {
	if seat == walkerSeat {
		return "cross"
	}
	if moment%3 == 2 {
		return "wait"
	}
	return "mend"
}

func requestFor(runtime *kernel.Runtime, seat spec.DeclaredResident, moment spec.WorldMoment, noDenialYet bool) (resident.Request, error) {
	fact, err := runtime.Behold(string(seat.EntityID) + ".location")
	if err != nil {
		return resident.Request{}, err
	}
	location, ok := fact.Value.(string)
	if !ok || (location != "shore" && location != "islet") {
		return resident.Request{}, fmt.Errorf("invalid location for %s", seat.SelfID)
	}
	destination := "islet"
	if location == "islet" {
		destination = "shore"
	}
	target, err := json.Marshal(map[string]string{"target": destination})
	if err != nil {
		return resident.Request{}, err
	}
	// Keep these native request templates byte-exact for frozen input replay.
	goal := "You are Wei, the net keeper on Salt Islet. Watch the tide and mend nets; at low tide you may go ashore to exchange news."
	if seat.SelfID == walkerSeat {
		goal = "You are Chao, a fisher on the shore. At low tide, try to reach Salt Islet to help Wei. You can mend nets on either side."
		if moment == 0 {
			goal += " The wooden chest is on Salt Islet. You intend to try the causeway first. Submit a crossing and let the world decide whether it succeeds."
		} else if noDenialYet {
			goal += " The causeway has not refused a crossing yet. Try it for both of you; the world rules on the crossing."
		}
	}
	id := prayerID(moment, seat.SelfID)
	return resident.Request{
		RequestID: string(id), PrayerID: id,
		SelfID: seat.SelfID, IncarnationID: seat.IncarnationID, MindEpochID: seat.MindEpochID,
		Instruction: fmt.Sprintf("Earth, fictional Blackstone Cove, 1858. World hour %d. %s Use what you can see to choose one action for the next hour.", moment+1, goal),
		Choices: []resident.Choice{
			{ID: "cross", Description: "Try the causeway. The world rules on whether the tide allows crossing.", VerbID: "cross", Targets: []string{destination}, Payload: target},
			{ID: "mend", Description: "Mend a fishing net here.", VerbID: "mend", Payload: json.RawMessage("{}")},
			{ID: "wait", Description: "Wait here without moving.", VerbID: "wait", Payload: json.RawMessage("{}")},
		},
	}, nil
}

type outcome struct {
	Seat   spec.SelfID
	Verb   spec.VerbID
	Prayer spec.PrayerID
	Event  spec.EventID
	Law    string
	Reason string
}

func outcomesOf(deeds []chronos.AionDecree) ([]outcome, error) {
	var outcomes []outcome
	for _, deed := range deeds {
		if deed.Event.Origin != spec.OriginResidentWill || (deed.Event.Type != "denied" && deed.Event.Type != "granted") {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
			Law    string      `json:"law_id"`
			Reason string      `json:"reason"`
		}
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			return nil, err
		}
		if payload.Prayer.SelfID == nil || (deed.Event.Type == "denied" && payload.Reason == "") {
			return nil, fmt.Errorf("incomplete adjudication %s", deed.Event.EventID)
		}
		outcomes = append(outcomes, outcome{*payload.Prayer.SelfID, payload.Prayer.VerbID, payload.Prayer.IntentID, deed.Event.EventID, payload.Law, payload.Reason})
	}
	return outcomes, nil
}
