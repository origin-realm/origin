package catchment

import (
	"encoding/json"

	rules "github.com/origin-realm/origin/worldpack/catchment"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type replayRun struct {
	run          *rules.ExperimentRun
	intervention *rules.InterventionWitness
	answers      []rules.ResidentAnswer
}

func newReplay() timeline.AdvanceFunc {
	return new(replayRun).advance
}

func (replay *replayRun) advance(step int, previous, input []byte) ([]byte, error) {
	plan, err := prepareStep(step, previous, input)
	if err != nil {
		return nil, err
	}
	if replay.run == nil {
		// Zero-step changes have already run in this replay. Later
		// Catchment changes cannot change the configuration.
		replay.run, err = rules.StartExperiment(plan.config)
		if err != nil {
			return nil, err
		}
	}
	receipt, witness, err := plan.runStep(replay.run, step)
	if err != nil {
		return nil, err
	}
	if witness != nil {
		replay.intervention = witness
	}
	if plan.answer != nil {
		replay.answers = append(replay.answers, *plan.answer)
	}
	s := configuredState(plan.config)
	s.Step, s.World, s.Receipt = step, receipt.World, &receipt
	s.Intervention, s.ResidentAnswers = replay.intervention, replay.answers
	// Recount the actions just reconstructed by this replay. The writer's
	// incremental projection and the previous public totals are not evidence.
	for _, action := range receipt.Memory.Experiment.Actions {
		s.countCollect(action.Choice, action.Outcome)
	}
	return json.Marshal(s)
}
