//origin:writer

package catchment

import (
	"fmt"

	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// WriterProgram offers the standalone law, scoped writer and independent replay.
func WriterProgram() (pack.World, timeline.ScopedLaw) {
	return writerWorld(), timeline.NewScopedLaw(advance).WithReplay(newReplay).WithGenesisImport(timeline.GenesisImport{
		EncodeVerifiedSource: EncodeLessonChange,
		ReadVerifiedFork:     readVerifiedLessonFork,
	})
}

type writerRun struct {
	run       *rules.ExperimentRun
	projected state
	last      string
}

func (w *writerRun) start(config rules.ExperimentConfig) error {
	run, err := rules.StartExperiment(config)
	if err != nil {
		return err
	}
	facts, err := run.State()
	if err != nil {
		return err
	}
	w.run = run
	w.projected = configuredState(config)
	w.projected.World = facts
	return nil
}

func (w *writerRun) bind(step int, previous []byte, config rules.ExperimentConfig) error {
	if w.run == nil && step == 1 {
		return w.start(config)
	}
	if w.run == nil || string(previous) != w.last {
		return fmt.Errorf("catchment: native writer lost its predecessor at step %d", step)
	}
	return nil
}

// replay rebuilds a verified prefix with the same input dispatch and world
// as a live writer. Missing explicit inputs are ordinary policy steps.
func (plan stepPlan) replay(through int) (*writerRun, error) {
	if err := checkPrefixBound(through); err != nil {
		return nil, err
	}
	writer := &writerRun{}
	if err := writer.start(plan.config); err != nil {
		return nil, err
	}
	if err := plan.extendPrefix(writer, 0, through); err != nil {
		return nil, err
	}
	return writer, nil
}

func checkPrefixBound(through int) error {
	if through < 0 || through > rules.MomentBudget {
		return fmt.Errorf("catchment: moment count %d outside 0..%d", through, rules.MomentBudget)
	}
	return nil
}

func (plan stepPlan) extendPrefix(writer *writerRun, from, through int) error {
	prior := stepPlan{intervention: plan.intervention}
	answerIndex := 0
	if from > 0 {
		answerIndex = len(answersThrough(plan.priorAnswers, from))
	}
	for step := from + 1; step <= through; step++ {
		prior.answer = nil
		if answerIndex < len(plan.priorAnswers) && plan.priorAnswers[answerIndex].Step == step {
			prior.answer = &plan.priorAnswers[answerIndex]
			answerIndex++
		}
		if err := writer.apply(step, prior); err != nil {
			return err
		}
	}
	return nil
}

func (w *writerRun) apply(step int, plan stepPlan) error {
	receipt, witness, err := plan.runStep(w.run, step)
	if err != nil {
		return err
	}
	w.projected.Step, w.projected.World, w.projected.Receipt = step, receipt.World, &receipt
	w.projected.countCollect(receipt.Proposed, receipt.Outcome)
	if witness != nil {
		w.projected.Intervention = witness
	}
	if plan.answer != nil {
		w.projected.ResidentAnswers = append(w.projected.ResidentAnswers, *plan.answer)
	}
	return nil
}
