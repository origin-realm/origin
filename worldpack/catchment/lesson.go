package catchment

import (
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	learned "github.com/origin-realm/origin/nous/memory"
	"github.com/origin-realm/origin/proto/spec"
)

const collectLessonVersion = "catchment.collect-consequence/1"

type collectExperience struct {
	Features [5]learned.Feature `json:"features"`
	Denied   bool               `json:"denied"`
}

type collectWitness struct {
	Moment          spec.WorldMoment  `json:"moment"`
	DeliveryEvent   spec.EventID      `json:"delivery_event"`
	ObservationHash spec.Hash         `json:"observation_hash"`
	Experience      collectExperience `json:"experience"`
}

type collectLesson struct {
	Version         string           `json:"version"`
	Profile         string           `json:"profile"`
	SourceSeal      spec.Hash        `json:"source_config_seal"`
	SourceHead      spec.EventID     `json:"source_world_head"`
	Witnesses       []collectWitness `json:"witnesses"`
	OmittedCollects []int            `json:"omitted_collects,omitempty"`
}

// WithVerifiedLesson derives a single-hop lesson from the caller's already
// verified donor history. This does not open or verify any legacy files.
func WithVerifiedLesson(config ExperimentConfig, sourceSeal spec.Hash, sourceHead spec.EventID, actions []ActionMemory) (ExperimentConfig, error) {
	lesson := &collectLesson{
		Version: collectLessonVersion, Profile: config.Profile, SourceSeal: sourceSeal, SourceHead: sourceHead,
	}
	for index, action := range actions {
		if action.Choice != "collect" {
			continue
		}
		// The verified attempt's pre-action percept and the linked public
		// outcome are the same inputs used for a resident's own learning.
		if action.Percept == nil {
			return ExperimentConfig{}, errors.New("catchment: verified collect lacks its percept")
		}
		features, err := collectFeatures(*action.Percept, actions[:index])
		if err != nil {
			return ExperimentConfig{}, err
		}
		lesson.Witnesses = append(lesson.Witnesses, collectWitness{
			Moment: action.Moment, DeliveryEvent: action.Percept.DeliveryEventID,
			ObservationHash: action.Percept.ObservationHash,
			Experience:      collectExperience{Features: features, Denied: action.Outcome == "denied"},
		})
	}
	if err := lesson.validate(config.Profile, config.Policy); err != nil {
		return ExperimentConfig{}, err
	}
	config.Lesson = lesson
	seal, err := experimentConfigSeal(config)
	config.Seal = seal
	return config, err
}

// WithoutCollect omits one verified donor step from the keeper's memory.
// Each fork accumulates its selection without changing any witness.
func (config ExperimentConfig) WithoutCollect(step int) (ExperimentConfig, error) {
	if config.Lesson == nil {
		return ExperimentConfig{}, errors.New("catchment: omit_collect requires a verified collect lesson")
	}
	if err := ValidateExperimentConfig(config); err != nil {
		return ExperimentConfig{}, err
	}
	if config.Lesson.omits(step) {
		return ExperimentConfig{}, fmt.Errorf("catchment: source collect step %d is already omitted", step)
	}
	config = cloneConfig(config)
	config.Lesson.OmittedCollects = append(config.Lesson.OmittedCollects, step)
	slices.Sort(config.Lesson.OmittedCollects)
	if err := config.Lesson.validate(config.Profile, config.Policy); err != nil {
		return ExperimentConfig{}, err
	}
	seal, err := experimentConfigSeal(config)
	config.Seal = seal
	return config, err
}

// LessonCollect is a reader's summary of one original source witness.
type LessonCollect struct {
	Step    int    `json:"step"`
	Outcome string `json:"outcome"`
	Omitted bool   `json:"omitted"`
}

// LessonCollects lists source witnesses in donor order, including omissions.
func (config ExperimentConfig) LessonCollects() []LessonCollect {
	if config.Lesson == nil {
		return nil
	}
	collects := make([]LessonCollect, 0, len(config.Lesson.Witnesses))
	for _, witness := range config.Lesson.Witnesses {
		outcome := "granted"
		if witness.Experience.Denied {
			outcome = "denied"
		}
		step := witness.step()
		collects = append(collects, LessonCollect{Step: step, Outcome: outcome, Omitted: config.Lesson.omits(step)})
	}
	return collects
}

func (witness collectWitness) step() int { return int(witness.Moment) + 1 }

func (lesson collectLesson) omits(step int) bool {
	return slices.Contains(lesson.OmittedCollects, step)
}

func (lesson collectLesson) validate(profile string, policy ExperimentPolicy) error {
	if lesson.Version != collectLessonVersion || lesson.Profile != profile || policy != PolicyAdaptive {
		return errors.New("catchment: collect lesson is outside the experiment scope")
	}
	baseline, err := NewExperimentConfig(profile, PolicyBaseline)
	if err != nil {
		return err
	}
	adaptive, err := NewExperimentConfig(profile, PolicyAdaptive)
	if err != nil {
		return err
	}
	if (lesson.SourceSeal != baseline.Seal && lesson.SourceSeal != adaptive.Seal) || !validCatchmentEvent(lesson.SourceHead) {
		return errors.New("catchment: collect lesson lacks a valid source")
	}
	if len(lesson.Witnesses) == 0 || len(lesson.Witnesses) > MomentBudget {
		return errors.New("catchment: collect lesson needs ordered witnesses from one run")
	}
	denial := false
	for i, witness := range lesson.Witnesses {
		if witness.Moment >= MomentBudget || (i > 0 && witness.Moment <= lesson.Witnesses[i-1].Moment) ||
			!validCatchmentEvent(witness.DeliveryEvent) || !strings.HasPrefix(string(witness.ObservationHash), "sha256:") ||
			!validCatchmentEvent(spec.EventID(strings.TrimPrefix(string(witness.ObservationHash), "sha256:"))) {
			return errors.New("catchment: invalid collect lesson witness provenance")
		}
		f := witness.Experience.Features
		if f[0] != featureCollect || f[1] < featureReserveZero || f[1] > featureReserveHigh ||
			f[2] < featureEffortOne || f[2] > featureEffortAmple || f[3] < featureUncleared || f[3] > featureCleared ||
			f[4] < featureSinceCollectZero || f[4] > featureSinceCollectMany {
			return errors.New("catchment: invalid collect lesson features")
		}
		denial = denial || witness.Experience.Denied
	}
	if !denial {
		return errors.New("catchment: collect lesson needs at least one witnessed refusal")
	}
	last := 0
	for _, step := range lesson.OmittedCollects {
		if step <= last {
			return errors.New("catchment: omitted collect steps must be positive and strictly increasing")
		}
		if !slices.ContainsFunc(lesson.Witnesses, func(witness collectWitness) bool { return witness.step() == step }) {
			return fmt.Errorf("catchment: source step %d is not a witnessed collect", step)
		}
		last = step
	}
	return nil
}

func validCatchmentEvent(id spec.EventID) bool {
	if len(id) != 64 || string(id) != strings.ToLower(string(id)) {
		return false
	}
	_, err := hex.DecodeString(string(id))
	return err == nil
}
