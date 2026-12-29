package catchment

import (
	"context"
	"errors"
	"fmt"
	"sync"

	learned "github.com/origin-realm/origin/nous/memory"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// PolicyOracle is deterministic and reads only the sealed provider petition.
type PolicyOracle struct {
	seal   sync.Mutex
	calls  int
	policy ExperimentPolicy
}

func NewPolicyOracle() *PolicyOracle { return &PolicyOracle{} }

func NewExperimentPolicyOracle(policy ExperimentPolicy) *PolicyOracle {
	return &PolicyOracle{policy: policy}
}

func (*PolicyOracle) Name() string { return "catchment-reactive-policy" }

func (*PolicyOracle) Awaken(context.Context) error { return nil }

func (*PolicyOracle) Silence(context.Context) error { return nil }

func (provider *PolicyOracle) Calls() int {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	return provider.calls
}

// Keep the package-specific decoder error type without duplicating the wire shape.
type policyDocument resident.PolicyDocument

func (provider *PolicyOracle) Commune(_ context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	provider.seal.Lock()
	defer provider.seal.Unlock()
	provider.calls++
	return resident.AnswerPolicy[policyDocument](petition, "catchment", "catchment: policy requires sealed two-part petition", provider.choose)
}

func (provider *PolicyOracle) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	return resident.StreamPolicyReply(provider.Commune(ctx, petition))
}

func (provider *PolicyOracle) choose(percept spec.Percept, memory MemorySummary) (string, error) {
	expected := provider.policy
	if expected != "" {
		if memory.Experiment == nil || memory.Experiment.Policy != expected {
			return "", errors.New("catchment: policy and sealed experiment memory differ")
		}
	}
	choice, err := baselineChoiceFor(percept, memory)
	if err != nil {
		return "", err
	}
	if expected == PolicyAdaptive && choice == "collect" {
		choice, err = adaptiveCollectChoice(percept, memory.Experiment.Actions, memory.Experiment.PriorCollects...)
		if err != nil {
			return "", err
		}
	}
	return choice, nil
}

func baselineChoiceFor(percept spec.Percept, memory MemorySummary) (string, error) {
	visible, err := PublicFromPercept(percept)
	if err != nil {
		return "", err
	}
	observed := memory.ObservedObstruction
	if visible.Reading >= 0 {
		current := visible.Reading
		observed = &current
	}
	choice := "rest"
	switch {
	case observed == nil && visible.Effort >= InspectCost:
		choice = "inspect"
	case observed == nil:
		choice = "rest"
	case *observed == 1 && !memory.Cleared && visible.Effort >= ClearCost:
		choice = "clear"
	case *observed == 1 && !memory.Cleared:
		choice = "rest"
	case visible.Reserve == 0 && visible.Effort >= CollectCost:
		choice = "collect"
	case visible.Effort < 2:
		choice = "rest"
	case visible.Reserve <= 2:
		choice = "collect"
	default:
		choice = "rest"
	}
	return choice, nil
}

const (
	featureCollect learned.Feature = iota + 1
	featureReserveZero
	featureReserveLow
	featureReserveCarried
	featureReserveHigh
	featureEffortOne
	featureEffortAmple
	featureUncleared
	featureCleared
	featureSinceCollectZero
	featureSinceCollectOne
	featureSinceCollectMany
)

func adaptiveCollectChoice(current spec.Percept, actions []ActionMemory, prior ...collectExperience) (string, error) {
	avoid, err := adaptiveCollectDanger(current, actions, prior...)
	if avoid {
		return "rest", err
	}
	return "collect", err
}

func adaptiveCollectDanger(current spec.Percept, actions []ActionMemory, prior ...collectExperience) (bool, error) {
	predicate := learned.NewPredicate()
	for _, experience := range prior {
		predicate.Witness(experience.Features[:], experience.Denied)
	}
	prefix := make([]ActionMemory, 0, len(actions))
	for index, action := range actions {
		if action.Percept == nil || action.BaselineChoice == "" {
			return false, fmt.Errorf("catchment: experiment action %d lacks sealed decision evidence", index)
		}
		if action.Choice == "collect" {
			features, err := collectFeatures(*action.Percept, prefix)
			if err != nil {
				return false, err
			}
			predicate.Witness(features[:], action.Outcome == "denied")
		}
		prefix = append(prefix, action)
	}
	features, err := collectFeatures(current, prefix)
	if err != nil {
		return false, err
	}
	if predicate.Observations(features[:]) == 0 || predicate.Danger(features[:]) <= 0 {
		return false, nil
	}
	return eligibleAvoidancesSinceCollect(actions) == 0, nil
}

func collectFeatures(percept spec.Percept, prefix []ActionMemory) ([5]learned.Feature, error) {
	visible, err := PublicFromPercept(percept)
	if err != nil {
		return [5]learned.Feature{}, err
	}
	features := [5]learned.Feature{featureCollect}
	switch {
	case visible.Reserve == 0:
		features[1] = featureReserveZero
	case visible.Reserve <= 2:
		features[1] = featureReserveLow
	case visible.Reserve <= 4:
		features[1] = featureReserveCarried
	default:
		features[1] = featureReserveHigh
	}
	if visible.Effort <= 1 {
		features[2] = featureEffortOne
	} else {
		features[2] = featureEffortAmple
	}
	cleared := false
	for _, action := range prefix {
		if action.Choice == "clear" && action.Outcome == "granted" {
			cleared = true
		}
	}
	if cleared {
		features[3] = featureCleared
	} else {
		features[3] = featureUncleared
	}
	since := actionsSinceCollect(prefix)
	switch {
	case since == 0:
		features[4] = featureSinceCollectZero
	case since == 1:
		features[4] = featureSinceCollectOne
	default:
		features[4] = featureSinceCollectMany
	}
	return features, nil
}

func actionsSinceCollect(actions []ActionMemory) int {
	for index := len(actions) - 1; index >= 0; index-- {
		if actions[index].Choice == "collect" {
			return len(actions) - index - 1
		}
	}
	return len(actions)
}

func eligibleAvoidancesSinceCollect(actions []ActionMemory) int {
	count := 0
	for index := len(actions) - 1; index >= 0; index-- {
		action := actions[index]
		if action.Choice == "collect" {
			break
		}
		if action.BaselineChoice == "collect" && action.Choice == "rest" {
			count++
		}
	}
	return count
}
