//origin:resident-replay-question

package sensory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
	rules "github.com/origin-realm/origin/worldpack/sensory"
	"github.com/origin-realm/origin/worldpack/timeline"
)

func startTrial(policy rules.Policy) (*rules.CellRun, error) {
	execution, err := executionFor(policy)
	if err != nil {
		return nil, err
	}
	return rules.StartTrial(execution)
}

// ResidentReplayQuestionProgram leaves both native projections to one factory.
func ResidentReplayQuestionProgram() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat, pack.ReplayQuestionFactory) {
	world, law := writerProgramBase()
	return world, law, localDecisionSeatBase(), newReplayQuestion
}

type replayQuestion struct {
	at        int
	completed []byte
	view      rules.SeatView
	inputHash spec.Hash
}

func newReplayQuestion(at int) (timeline.AdvanceFunc, func(int, []byte) (pack.LocalChoice, error)) {
	if at <= 0 {
		return newReplay(), localChoice
	}
	question := &replayQuestion{at: at}
	return replayWithQuestion(question), question.ask
}

func (q *replayQuestion) ask(step int, previous []byte) (pack.LocalChoice, error) {
	snapshot := *q
	*q = replayQuestion{}
	if step != snapshot.at+1 || snapshot.completed == nil || !bytes.Equal(previous, snapshot.completed) {
		return localChoice(step, previous)
	}
	if _, err := stepState(step, previous); err != nil {
		return pack.LocalChoice{}, err
	}
	// The snapshot is detached before it is handed out. NativeSingleChoice
	// separately owns the offered IDs and input hash used by its recorder.
	return nativeChoice(step, func() (rules.SeatView, spec.Hash, error) {
		return snapshot.view, snapshot.inputHash, nil
	})
}

func newReplay() timeline.AdvanceFunc { return replayWithQuestion(nil) }

func replayWithQuestion(question *replayQuestion) timeline.AdvanceFunc {
	var run *rules.CellRun
	return func(step int, previous, input []byte) ([]byte, error) {
		prior, err := stepState(step, previous)
		if err != nil {
			return nil, err
		}
		answer, err := readResidentAnswer(input)
		if err != nil {
			return nil, err
		}
		if run == nil {
			// Zero-step changes have already run. This replay owns its cell
			// from birth and consumes each original input at its own moment.
			run, err = startTrial(prior.Policy)
			if err != nil {
				return nil, err
			}
		}
		completed, err := advanceTrial(run, step, prior, answer)
		if err == nil && question != nil && step == question.at && step < rules.MomentBudget {
			// SeatOffer constructs its own view and never retains the cell.
			if view, inputHash, offerErr := run.SeatOffer(); offerErr == nil {
				question.completed, question.view, question.inputHash = bytes.Clone(completed), view, inputHash
			}
		}
		return completed, err
	}
}

// restoreTrial is for a standalone call or a decision offer at an already
// verified cut. Recorded answers supply choices, not post-action world state.
func restoreTrial(prior state) (*rules.CellRun, error) {
	run, err := startTrial(prior.Policy)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	answers := prior.ResidentAnswers
	for step := 1; step <= prior.Step; step++ {
		if len(answers) != 0 && answers[0].Step == step {
			_, err = run.AdvanceResident(ctx, answers[0])
			answers = answers[1:]
		} else {
			_, err = run.Advance(ctx, step)
		}
		if err != nil {
			return nil, err
		}
	}
	if len(answers) != 0 {
		return nil, errors.New("sensory: resident answers do not follow the prior history")
	}
	return run, nil
}

func advanceTrial(run *rules.CellRun, step int, prior state, answer *rules.ResidentAnswer) ([]byte, error) {
	ctx := context.Background()
	var receipt rules.Receipt
	var err error
	if answer == nil {
		receipt, err = run.Advance(ctx, step)
	} else {
		receipt, err = run.AdvanceResident(ctx, *answer)
		prior.ResidentAnswers = append(prior.ResidentAnswers, *answer)
	}
	if err != nil {
		return nil, err
	}
	prior.Step, prior.Body, prior.Receipt = step, receipt.World, &receipt
	return json.Marshal(prior)
}
