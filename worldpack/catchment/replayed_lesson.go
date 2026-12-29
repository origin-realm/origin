package catchment

import "errors"

// DeriveCollectLesson uses the same completed run for the source event and
// action witnesses. The host must select and verify the donor's native cut.
func (run *ExperimentRun) DeriveCollectLesson(config ExperimentConfig) (ExperimentConfig, error) {
	source := run.plan.experiment
	if source.Lesson != nil || run.moment != MomentBudget || source.Profile != config.Profile {
		return ExperimentConfig{}, errors.New("catchment: lesson donor must be complete, unseeded and use the same profile")
	}
	head, ok := run.world.HeadDeed()
	if !ok {
		return ExperimentConfig{}, errors.New("catchment: lesson donor has no readable verified head")
	}
	return WithVerifiedLesson(config, source.Seal, head.Event.EventID, run.memory.Actions)
}
