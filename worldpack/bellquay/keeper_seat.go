package bellquay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	keeperSeatTurn              = 2
	keeperSeatRequestID         = "keeper-low"
	keeperSeatFulfil            = "fulfil"
	keeperSeatVerb              = "fulfil-low-bell"
	keeperSeatInstruction       = "Submit only the recorded choice to fulfil the low-bell undertaking."
	keeperSeatChoiceDescription = "Fulfil the low-bell undertaking."
)

// prepareKeeperSeat owns no live custody. It freezes the installed keeper's
// actual last rest delivery, then projects only the allowed chooser fields.
func prepareKeeperSeat(world *kernel.HostedRealm, rt *kernel.Runtime, who string) (keeperSeat, error) {
	installed, err := installedKeeperSeatWorld(world)
	if err != nil {
		return keeperSeat{}, err
	}
	return keeperSeatFromRuntime(installed, rt, who)
}

func installedKeeperSeatWorld(world *kernel.HostedRealm) (*kernel.HostedRealm, error) {
	installed, err := keeperWorld()
	if err != nil {
		return nil, err
	}
	if world == nil || world.Realm() == nil || world.Realm().ContentHash() != installed.Realm().ContentHash() {
		return nil, errors.New("keeper: the compiled personal edition is required")
	}
	return installed, nil
}

func keeperSeatFromRuntime(world *kernel.HostedRealm, rt *kernel.Runtime, who string) (keeperSeat, error) {
	input, err := captureKeeperSeat(world, rt, who, keeperSeatRequestID)
	if err != nil {
		return keeperSeat{}, err
	}
	if err := keeperSeatRestDelivery(rt, input.actor, input.percept.DeliveryEventID); err != nil {
		return keeperSeat{}, err
	}
	return input.prepare(rt)
}

type keeperSeatInput struct {
	actor   spec.DeclaredResident
	request resident.Request
	percept spec.Percept
}

func captureKeeperSeat(world *kernel.HostedRealm, rt *kernel.Runtime, who, requestID string) (keeperSeatInput, error) {
	realm := world.Realm()
	if rt == nil || realm.Realm().Identity.AionID != keeperAion ||
		rt.Scripture() != realm.ContentHash() || !shiftRun.MatchString(string(rt.Run())) {
		return keeperSeatInput{}, errors.New("keeper: runtime does not belong to the personal shift")
	}
	var actor spec.DeclaredResident
	for _, declared := range realm.Realm().Genesis.Residents {
		if namedKeeper(who) && PublicName(declared.SelfID) == who {
			actor = declared
		}
	}
	if actor.SelfID == "" || !keeperSeatActive(rt, actor) {
		return keeperSeatInput{}, errors.New("keeper: the named keeper has no active standing")
	}
	request := resident.Request{
		RequestID: requestID, PrayerID: spec.PrayerID("prayer." + requestID), SelfID: actor.SelfID,
		IncarnationID: actor.IncarnationID, MindEpochID: actor.MindEpochID, Instruction: keeperSeatInstruction,
		Choices: []resident.Choice{{
			ID: keeperSeatFulfil, Description: keeperSeatChoiceDescription, VerbID: keeperSeatVerb, Payload: json.RawMessage(`{}`),
		}},
	}
	moment, delivered, err := resident.LatestDelivery(rt, request)
	if err != nil {
		return keeperSeatInput{}, err
	}
	percept := delivered.Percept
	if moment != keeperSeatTurn || delivered.MemoryReceipt != nil || !keeperSeatTurnOne(actor, percept) {
		return keeperSeatInput{}, errors.New("keeper: the addressed delivery is not fresh for turn two")
	}
	request.CausalParents = []spec.EventID{percept.DeliveryEventID}
	return keeperSeatInput{actor: actor, request: request, percept: percept}, nil
}

func keeperSeatTurnOne(actor spec.DeclaredResident, percept spec.Percept) bool {
	return percept.WorldTime == 1 && percept.SelfID == actor.SelfID &&
		percept.IncarnationID == actor.IncarnationID && percept.MindEpochID == actor.MindEpochID &&
		percept.CapabilityID == spec.CapabilityID(actor.ProfileID)
}

func (input keeperSeatInput) prepare(rt *kernel.Runtime) (keeperSeat, error) {
	// Preparation in memory produces the private PhasePrepared record. The
	// operator must persist that exact record before entering submission.
	attempt, err := resident.New(rt, input.request, func(uint64, resident.Record) error { return nil })
	if err != nil {
		return keeperSeat{}, err
	}
	prepared := attempt.Snapshot()
	petition, err := attempt.PreparedPetition()
	if err != nil {
		return keeperSeat{}, err
	}
	if prepared.ExpectedMoment != keeperSeatTurn || !reflect.DeepEqual(prepared.Percept, input.percept) {
		return keeperSeat{}, errors.New("keeper: delivery changed during preparation")
	}
	frame, err := keeperSeatFrame(petition, PublicName(input.actor.SelfID), input.percept)
	if err != nil {
		return keeperSeat{}, err
	}
	return keeperSeat{Frame: frame, Record: prepared}, nil
}

func keeperSeatActive(rt *kernel.Runtime, actor spec.DeclaredResident) bool {
	subjects := rt.Subjects()
	subject, err := subjects.Subject(actor.SelfID)
	if err != nil || subject.MindEpochID != actor.MindEpochID {
		return false
	}
	// The declared keeper is founded at Genesis, not leased through guest admission.
	body, err := subjects.Incarnation(actor.IncarnationID)
	return err == nil && body.SelfID == actor.SelfID && body.MindEpochID == actor.MindEpochID &&
		body.BodyID == spec.BodyID(actor.EntityID) && body.AionID == keeperAion &&
		body.LifeState == spec.LifeActive && body.CreatedBy == subject.CreatedBy
}

func keeperSeatRestDelivery(rt *kernel.Runtime, actor spec.DeclaredResident, event spec.EventID) error {
	head, err := rt.HistoryMark()
	if err != nil {
		return err
	}
	deed, found := rt.ReadHistoryDeed(event)
	var echo struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if !found || head.LastEventID != event || deed.Event.Type != "granted" ||
		deed.Event.Origin != spec.OriginResidentWill || deed.Event.WorldTime != 1 || deed.Cause == "" ||
		json.Unmarshal(deed.Event.Payload, &echo) != nil {
		return errors.New("keeper: latest delivery is not the settled rest at turn one")
	}
	prayer := echo.Prayer
	if prayer.Origin != spec.OriginResidentWill || prayer.VerbID != "rest" || prayer.RequestedAt != 1 ||
		prayer.RunID != rt.Run() || prayer.SelfID == nil || *prayer.SelfID != actor.SelfID ||
		prayer.IncarnationID == nil || *prayer.IncarnationID != actor.IncarnationID ||
		prayer.MindEpochID == nil || *prayer.MindEpochID != actor.MindEpochID {
		return errors.New("keeper: rest delivery does not bind this keeper's own prayer")
	}
	return nil
}

func keeperSeatFrame(petition oracle.Petition, who string, expected spec.Percept) (KeeperFrame, error) {
	var input struct {
		Percept spec.Percept `json:"percept"`
	}
	if len(petition.Dialogue) != 2 ||
		json.Unmarshal([]byte(petition.Dialogue[1].Content), &input) != nil || !reflect.DeepEqual(input.Percept, expected) {
		return KeeperFrame{}, errors.New("keeper: prepared petition did not preserve the addressed percept")
	}
	var observation struct {
		Status string `json:"low-bell-status"`
		Mine   *bool  `json:"low-bell-mine"`
	}
	if json.Unmarshal(input.Percept.Observation, &observation) != nil ||
		observation.Status != "open" || observation.Mine == nil {
		return KeeperFrame{}, errors.New("keeper: missing personal open-bell signal")
	}
	return KeeperFrame{
		Version: 1, Turn: "low-bell", Keeper: who, Moment: keeperSeatTurn,
		Bell: "low", Status: observation.Status, Mine: *observation.Mine, Choices: [2]string{"fulfil", "pass"},
	}, nil
}

// submitKeeper is only for the operator's durably recorded fulfil choice and
// rechecked pending world. It advances the Attempt through the supplied
// checkpoint, queues one prayer, and does not adjudicate or advance time.
func submitKeeper(ctx context.Context, rt *kernel.Runtime, seat keeperSeat, save resident.Checkpoint) (spec.Prayer, resident.Record, error) {
	return submitKeeperSeat(ctx, rt, seat, save, keeperSeatFromRuntime)
}

func submitKeeperSeat(ctx context.Context, rt *kernel.Runtime, seat keeperSeat, save resident.Checkpoint,
	prepare func(*kernel.HostedRealm, *kernel.Runtime, string) (keeperSeat, error),
) (spec.Prayer, resident.Record, error) {
	if ctx == nil || save == nil {
		return spec.Prayer{}, resident.Record{}, errors.New("keeper: submission requires context and checkpoint")
	}
	if err := ctx.Err(); err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	world, err := keeperWorld()
	if err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	current, err := prepare(world, rt, seat.Frame.Keeper)
	if err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	if current.Frame != seat.Frame || !reflect.DeepEqual(current.Record, seat.Record) {
		return spec.Prayer{}, resident.Record{}, errors.New("keeper: original prepared seat differs from the current native delivery")
	}
	attempt, err := resident.Restore(rt, seat.Record, save)
	if err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	petition, err := attempt.PreparedPetition()
	if err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	proposed, err := attempt.Propose(ctx, keeperSeatAnswer{petition: petition})
	if err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	if proposed.Status != resident.StatusProposed || proposed.Record.Answer != keeperSeatFulfil || proposed.Record.Proposal == nil {
		return spec.Prayer{}, resident.Record{}, errors.New("keeper: recorded fulfil choice did not produce one proposal")
	}
	var offered spec.Prayer
	if err := json.Unmarshal(proposed.Record.Proposal.Prayer, &offered); err != nil {
		return spec.Prayer{}, resident.Record{}, fmt.Errorf("keeper: read the saved fulfilment proposal: %w", err)
	}
	// The save directory accepts only its named evidence. The proposal is
	// already in the seat record, so the door must not keep a second copy.
	channel := kernel.NewSubmissionChannelWithSavedProposals(rt, func(requestID string) (*spec.SubmissionEnvelope, bool) {
		if requestID != proposed.Record.Proposal.RequestID {
			return nil, false
		}
		return proposed.Record.Proposal, false
	})
	result, err := attempt.Submit(ctx, channel)
	if err != nil {
		return spec.Prayer{}, resident.Record{}, err
	}
	prayers := channel.Drain(keeperSeatTurn)
	if result.Status != resident.StatusSubmitted || result.Record.Phase != resident.PhaseSubmitted ||
		len(prayers) != 1 || !reflect.DeepEqual(prayers[0], offered) {
		return spec.Prayer{}, resident.Record{}, errors.New("keeper: queue did not yield exactly the submitted prayer")
	}
	return prayers[0], result.Record, nil
}

// keeperSeatAnswer is a local replay of the already recorded answer. It
// refuses substitutions and cannot contact or stand in for another provider.
type keeperSeatAnswer struct{ petition oracle.Petition }

func (keeperSeatAnswer) Name() string                  { return "recorded keeper choice" }
func (keeperSeatAnswer) Awaken(context.Context) error  { return nil }
func (keeperSeatAnswer) Silence(context.Context) error { return nil }

func (answer keeperSeatAnswer) Commune(ctx context.Context, input *oracle.Petition) (*oracle.Revelation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if input == nil || !reflect.DeepEqual(answer.petition, *input) {
		return nil, errors.New("keeper: the local answer is bound to a different petition")
	}
	return &oracle.Revelation{Content: keeperSeatFulfil}, nil
}

func (keeperSeatAnswer) CommuneStream(context.Context, *oracle.Petition) (<-chan oracle.Fragment, error) {
	return nil, errors.New("keeper: local replay does not stream")
}
