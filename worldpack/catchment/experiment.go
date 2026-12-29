package catchment

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	experimentConfigVersion uint32 = 1

	PolicyBaseline ExperimentPolicy = "baseline"
	PolicyAdaptive ExperimentPolicy = "adaptive"

	ExperimentDriverImplementation              = "catchment/experiment-forcing-v1"
	SubjectForcingMask                          = "subject.forcing-mask"
	ForcingMaskPath                             = "entities.catchment-keeper.forcing-mask"
	ExperimentAionID               spec.RealmID = "hosted.author.soliii-remembered-catchment-experiment"
	ExperimentRunID                spec.RunID   = "run-soliii-remembered-catchment-experiment"
)

type ExperimentPolicy string

type ExperimentConfig struct {
	Version     uint32             `json:"version"`
	Profile     string             `json:"profile"`
	Policy      ExperimentPolicy   `json:"policy"`
	RainMoments []spec.WorldMoment `json:"rain_moments"`
	Seal        spec.Hash          `json:"seal"`
	Lesson      *collectLesson     `json:"collect_lesson,omitempty"`
}

type experimentConfigBody struct {
	Version     uint32             `json:"version"`
	Profile     string             `json:"profile"`
	Policy      ExperimentPolicy   `json:"policy"`
	RainMoments []spec.WorldMoment `json:"rain_moments"`
	Lesson      *collectLesson     `json:"collect_lesson,omitempty"`
}

type experimentScenarioBody struct {
	Provider    string             `json:"provider"`
	Version     uint32             `json:"version"`
	Profile     string             `json:"profile"`
	RainMoments []spec.WorldMoment `json:"rain_moments"`
}

var fixedExperimentProfiles = map[string][]spec.WorldMoment{
	"current":   {2, 7, 11},
	"shifted":   {4, 9, 13},
	"clustered": {5, 6, 7},
	"sparse":    {3, 12},
}

func NewExperimentConfig(profile string, policy ExperimentPolicy) (ExperimentConfig, error) {
	moments, ok := fixedExperimentProfiles[profile]
	if !ok {
		return ExperimentConfig{}, fmt.Errorf("catchment: unknown experiment profile %q", profile)
	}
	config := ExperimentConfig{
		Version:     experimentConfigVersion,
		Profile:     profile,
		Policy:      policy,
		RainMoments: append([]spec.WorldMoment(nil), moments...),
	}
	if policy != PolicyBaseline && policy != PolicyAdaptive {
		return ExperimentConfig{}, fmt.Errorf("catchment: unknown experiment policy %q", policy)
	}
	seal, err := experimentConfigSeal(config)
	if err != nil {
		return ExperimentConfig{}, err
	}
	config.Seal = seal
	return config, nil
}

// ValidateExperimentConfig checks the complete authored profile and its seal.
func ValidateExperimentConfig(config ExperimentConfig) error {
	if config.Version != experimentConfigVersion {
		return fmt.Errorf("catchment: experiment config version %d", config.Version)
	}
	expected, err := NewExperimentConfig(config.Profile, config.Policy)
	if err != nil {
		return err
	}
	if err := EqualCanonical(config.RainMoments, expected.RainMoments); err != nil {
		return fmt.Errorf("catchment: experiment profile %q has changed forcing: %w", config.Profile, err)
	}
	if config.Lesson != nil {
		if err := config.Lesson.validate(config.Profile, config.Policy); err != nil {
			return err
		}
	}
	seal, err := experimentConfigSeal(config)
	if err != nil {
		return err
	}
	if config.Seal != seal {
		return errors.New("catchment: experiment config seal differs")
	}
	return nil
}

func experimentConfigSeal(config ExperimentConfig) (spec.Hash, error) {
	return spec.CanonicalDigest(experimentConfigBody{
		Version: config.Version, Profile: config.Profile, Policy: config.Policy,
		RainMoments: append([]spec.WorldMoment(nil), config.RainMoments...), Lesson: config.Lesson,
	})
}

func experimentScenarioSeal(config ExperimentConfig) (spec.Hash, error) {
	return spec.CanonicalDigest(experimentScenarioBody{
		Provider: "catchment-authored-fixed-forcing", Version: config.Version,
		Profile: config.Profile, RainMoments: append([]spec.WorldMoment(nil), config.RainMoments...),
	})
}

func experimentMask(config ExperimentConfig) int64 {
	var mask int64
	for _, moment := range config.RainMoments {
		mask |= int64(1) << uint64(moment)
	}
	return mask
}

func experimentRains(config ExperimentConfig, moment spec.WorldMoment) bool {
	return experimentMask(config)&(int64(1)<<uint64(moment)) != 0
}

func ExperimentRealm(config ExperimentConfig) (spec.Realm, error) {
	if err := ValidateExperimentConfig(config); err != nil {
		return spec.Realm{}, err
	}
	realm := Realm()
	realm.Identity.AionID = ExperimentAionID
	realm.Identity.Name = "The Remembered Catchment Experiment"
	realm.Identity.Version = "0.2.0"
	realm.Identity.ContentHash = spec.ZeroDigest

	mask := experimentMask(config)
	maskJSON := json.RawMessage(strconv.FormatInt(mask, 10))
	scenarioSeal, err := experimentScenarioSeal(config)
	if err != nil {
		return spec.Realm{}, err
	}
	sealJSON, err := json.Marshal(string(scenarioSeal))
	if err != nil {
		return spec.Realm{}, err
	}
	components := realm.Genesis.InitialEntities[0].Components
	components["forcing-mask"] = maskJSON
	components["experiment-config-seal"] = sealJSON
	maximumMask := int64(1<<MomentBudget) - 1
	realm.Ontology.Components = append(realm.Ontology.Components,
		spec.ComponentDeclaration{ComponentID: "forcing-mask", Kind: spec.ValueInt, Minimum: int64Pointer(0), Maximum: &maximumMask, Default: maskJSON},
		spec.ComponentDeclaration{ComponentID: "experiment-config-seal", Kind: spec.ValueString, Default: sealJSON},
	)
	realm.Ontology.Archetypes[0].Required = append(realm.Ontology.Archetypes[0].Required, "forcing-mask", "experiment-config-seal")
	for index := range realm.Laws.Laws {
		if realm.Laws.Laws[index].LawID != LawForcing {
			continue
		}
		realm.Laws.Laws[index].Implementation = ExperimentDriverImplementation
		realm.Laws.Laws[index].Reads = append(realm.Laws.Laws[index].Reads, SubjectForcingMask)
		for effect := range realm.Laws.Laws[index].Effects {
			realm.Laws.Laws[index].Effects[effect].Value = json.RawMessage(`{"from":"` + ExperimentDriverImplementation + `"}`)
		}
	}
	return realm, nil
}
