package catchment

import (
	"context"
	"errors"
	"regexp"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
)

// ResidentAnswer is an answer already received through the local resident seat.
// It is bound to one prepared input, not an intervention on a policy proposal.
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

// SeatView is just the decision-time delivery and the offered choices.
// Reading is -1 when there is no current reading; 0 is a measured value.
type SeatView struct {
	Observation PublicState  `json:"observation"`
	Choices     []SeatChoice `json:"choices"`
}

// LocalReplyGuide describes this question's native single-choice reply.
func (SeatView) LocalReplyGuide() string {
	return pack.NativeSingleChoiceReplyGuide + " Use the displayed ID, not the description or the entire option object."
}

// SeatOffer freezes the current attempt without proposing, deciding or
// advancing. The caller keeps the input binding out of the public question.
func (run *ExperimentRun) SeatOffer() (SeatView, spec.Hash, error) {
	if err := run.seatAvailable(); err != nil {
		return SeatView{}, "", err
	}
	attempt, err := newPrefixAttempt(run.world, run.plan.Request(run.moment, run.memory), run.moment)
	if err != nil {
		return SeatView{}, "", err
	}
	record := attempt.Snapshot()
	visible, err := PublicFromPercept(record.Percept)
	if err != nil {
		return SeatView{}, "", err
	}
	choices := make([]SeatChoice, 0, len(record.Request.Choices))
	for _, option := range record.Request.Choices {
		choices = append(choices, SeatChoice{ID: option.ID, Description: option.Description})
	}
	return SeatView{Observation: visible, Choices: choices}, record.InputHash, nil
}

func (run *ExperimentRun) seatAvailable() error {
	if run.moment >= MomentBudget {
		return errors.New("catchment: no remaining resident decision")
	}
	if run.plan.experiment.Lesson != nil {
		return errors.New("catchment: the sealed lesson requires its own policy")
	}
	return nil
}

// AdvanceResident applies a recorded answer without asking the policy to
// propose first, including on cold replay. The same law rules on the action.
func (run *ExperimentRun) AdvanceResident(ctx context.Context, answer ResidentAnswer) (Receipt, error) {
	if err := run.seatAvailable(); err != nil {
		return Receipt{}, err
	}
	receipt, _, err := run.advance(ctx, answer.Step, nil, &answer)
	return receipt, err
}

var replyDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (answer ResidentAnswer) propose(ctx context.Context, attempt *resident.Attempt) error {
	record := attempt.Snapshot()
	if int(record.ExpectedMoment)+1 != answer.Step || record.InputHash != answer.InputHash ||
		!replyDigest.MatchString(string(answer.ReplyDigest)) {
		return errors.New("catchment: resident answer does not match the prepared step")
	}
	_, err := attempt.Propose(ctx, fixedSelection{source: "local-resident-answer", choice: answer.Choice})
	return err
}
