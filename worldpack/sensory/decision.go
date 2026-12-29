package sensory

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
)

// ResidentAnswer records the local seat's choice for one prepared input.
type ResidentAnswer struct {
	Step        int       `json:"step"`
	Choice      string    `json:"choice"`
	InputHash   spec.Hash `json:"input_hash"`
	ReplyDigest spec.Hash `json:"reply_digest"`
}

type SeatChoice struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

// SeatExperience is the body's own previous attempt and its committed result.
// A granted feed means some uptake, not that any substrate remains.
type SeatExperience struct {
	Step    int    `json:"step"`
	Choice  string `json:"choice"`
	Outcome string `json:"outcome"`
	Sensed  Sensed `json:"sensed"`
}

// SeatView is a decision-time delivery, not the spectator's receipt or a
// prediction about what any of the choices would do.
type SeatView struct {
	Step           int             `json:"step"`
	Observation    Sensed          `json:"observation"`
	PreviousAction *SeatExperience `json:"previous_action,omitempty"`
	Choices        []SeatChoice    `json:"choices"`
}

// LocalReplyGuide describes this question's native single-choice reply.
func (SeatView) LocalReplyGuide() string {
	return pack.NativeSingleChoiceReplyGuide + " Use the displayed ID, not the description or the entire option object."
}

// SeatOffer prepares the authorized perception without making a proposal.
// The input fingerprint is kept by the host, not shown to the answerer.
func (run *CellRun) SeatOffer() (SeatView, spec.Hash, error) {
	if run.moment >= MomentBudget {
		return SeatView{}, "", errors.New("sensory: no remaining resident decision")
	}
	attempt, err := run.prepare()
	if err != nil {
		return SeatView{}, "", err
	}
	record := attempt.Snapshot()
	sensed, err := SensedFromPercept(record.Percept)
	if err != nil {
		return SeatView{}, "", err
	}
	view := SeatView{Step: int(record.ExpectedMoment) + 1, Observation: sensed}
	for _, choice := range record.Request.Choices {
		view.Choices = append(view.Choices, SeatChoice{ID: choice.ID, Description: choice.Description})
	}
	if actions := run.memory.Actions; len(actions) != 0 {
		last := actions[len(actions)-1]
		view.PreviousAction = &SeatExperience{
			Step: int(last.Moment) + 1, Choice: last.Choice, Outcome: last.Outcome,
			Sensed: Sensed{Signal: last.Signal, Vigor: last.Vigor},
		}
	}
	return view, record.InputHash, nil
}

// AdvanceResident uses the recorded answer instead of asking the policy.
// The original attempt and law still deliver, submit, rule and settle.
func (run *CellRun) AdvanceResident(ctx context.Context, answer ResidentAnswer) (Receipt, error) {
	return run.advance(ctx, answer.Step, &answer)
}

func (run *CellRun) advance(ctx context.Context, step int, answer *ResidentAnswer) (Receipt, error) {
	if step != int(run.moment)+1 || step > MomentBudget {
		return Receipt{}, fmt.Errorf("sensory: cannot advance trial to step %d from step %d", step, run.moment)
	}
	receipt, _, err := run.execute(ctx, nil, answer)
	if err != nil {
		return Receipt{}, err
	}
	if err := receipt.World.ConservedForBody(run.execution.field, run.execution.config.Body); err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}

var replyDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (answer ResidentAnswer) check(record resident.Record) error {
	if answer.Step != int(record.ExpectedMoment)+1 || answer.InputHash != record.InputHash ||
		!replyDigest.MatchString(string(answer.ReplyDigest)) {
		return errors.New("sensory: resident answer does not match the prepared step")
	}
	return nil
}

type localAnswerOracle struct{ fixedAnswer }

func (localAnswerOracle) Name() string { return "local-resident-answer" }
