package catchment

import (
	"errors"
	"fmt"

	rules "github.com/origin-realm/origin/worldpack/catchment"
)

// NewExperimentConfigFromRun verifies a completed, unseeded donor experiment
// before deriving a single-hop lesson. Nothing is read from the donor at use time.
func NewExperimentConfigFromRun(profile string, policy ExperimentPolicy, donor string) (ExperimentConfig, error) {
	config, err := NewExperimentConfig(profile, policy)
	if err != nil {
		return ExperimentConfig{}, err
	}
	if policy != PolicyAdaptive {
		return ExperimentConfig{}, errors.New("catchment: a collect lesson requires the adaptive policy")
	}
	plan, err := loadExperimentPlan(donor)
	if err != nil {
		return ExperimentConfig{}, fmt.Errorf("catchment: lesson donor: %w", err)
	}
	donorConfig := plan.Config()
	if donorConfig.Profile != profile || donorConfig.Lesson != nil {
		return ExperimentConfig{}, errors.New("catchment: lesson donor must be unseeded and use the same profile")
	}
	result, err := verifyWithPlan(donor, plan)
	if err != nil {
		return ExperimentConfig{}, fmt.Errorf("catchment: lesson donor: %w", err)
	}
	return rules.WithVerifiedLesson(config, donorConfig.Seal, result.History[len(result.History)-1].Event.EventID, result.Memory.Actions)
}
