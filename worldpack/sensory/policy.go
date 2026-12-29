package sensory

import (
	"context"
	"errors"
	"sync"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// TumblePeriod is the baseline's authored reorientation interval. It is a
// fixed engineering choice, not a measured run length.
const TumblePeriod = 4

// PolicyOracle is a deterministic controller behind the existing oracle seam.
// It reads only the sealed petition: the host instruction, the authorized
// percept, and the offered choice identities. It holds no world handle.
type PolicyOracle struct {
	seal       sync.Mutex
	calls      int
	policy     Policy
	adaptation bool
	seed       uint64
}

// NewPolicyOracle binds one controller identity. Policy, adaptation and the
// declared entropy seed are controller facts; no habitat fact is captured.
func NewPolicyOracle(config Config) *PolicyOracle {
	return &PolicyOracle{policy: config.Policy, adaptation: config.Adaptation, seed: config.EntropySeed}
}

func (provider *PolicyOracle) Name() string { return "soliii-sensory-" + string(provider.policy) }

func (*PolicyOracle) Awaken(context.Context) error { return nil }

func (*PolicyOracle) Silence(context.Context) error { return nil }

// Calls reports how many times a provider boundary was actually crossed.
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
	return resident.AnswerPolicy[policyDocument](petition, "sensory", "sensory: policy requires the sealed two-part petition", provider.choose)
}

func (provider *PolicyOracle) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	return resident.StreamPolicyReply(provider.Commune(ctx, petition))
}

func (provider *PolicyOracle) choose(percept spec.Percept, summary MemorySummary) (string, error) {
	if summary.Policy != provider.policy || summary.Adaptation != provider.adaptation {
		return "", errors.New("sensory: controller identity and sealed memory differ")
	}
	sensed, err := SensedFromPercept(percept)
	if err != nil {
		return "", err
	}
	return Decide(provider.policy, provider.adaptation, provider.seed, sensed, summary)
}

// Decide is the complete controller. Its only inputs are the two permitted
// bands, the recorded permitted experience, and the controller's own declared
// identity. Nothing here can read position, heading, substrate or the field.
func Decide(policy Policy, adaptation bool, seed uint64, sensed Sensed, summary MemorySummary) (string, error) {
	switch policy {
	case PolicyBlind:
		return blindChoice(seed, len(summary.Actions)), nil
	case PolicyBaseline:
		return baselineChoice(sensed, summary), nil
	case PolicyAdaptive:
		if !adaptation {
			// The ablation is exact: with its memory disabled the adaptive
			// controller is the baseline rule, so any difference in a run is
			// attributable to temporal comparison alone.
			return baselineChoice(sensed, summary), nil
		}
		return adaptiveChoice(sensed, summary), nil
	default:
		return "", errors.New("sensory: policy is not implemented")
	}
}

// baselineChoice is matched to the adaptive controller in observations,
// choices and costs. It feeds on a high band and reorients on a fixed period;
// it never compares the present band with a remembered one.
func baselineChoice(sensed Sensed, summary MemorySummary) string {
	if sensed.Signal >= FeedBand {
		return ChoiceFeed
	}
	if len(summary.Actions)%TumblePeriod == TumblePeriod-1 {
		return ChoiceTumble
	}
	return ChoiceRun
}

// adaptiveChoice adds exactly two bounded mechanisms to the baseline rule:
// a temporal comparison of the present band with the last recorded band, and
// suppression of a feed that was already refused at this same band. Both read
// only recorded permitted experience.
func adaptiveChoice(sensed Sensed, summary MemorySummary) string {
	if sensed.Signal >= FeedBand && !feedRefusedAtBand(sensed.Signal, summary.Actions) {
		return ChoiceFeed
	}
	if len(summary.Actions) == 0 {
		return ChoiceRun
	}
	last := summary.Actions[len(summary.Actions)-1]
	if last.Choice == ChoiceTumble {
		// The reading is one action stale, so the first decision after
		// reorienting still carries the abandoned direction's gradient.
		// Comparing it would immediately undo the reorientation.
		return ChoiceRun
	}
	switch {
	case sensed.Signal > last.Signal:
		return ChoiceRun
	case sensed.Signal < last.Signal:
		return ChoiceTumble
	case stalled(sensed.Signal, summary.Actions):
		return ChoiceTumble
	default:
		return ChoiceRun
	}
}

// feedRefusedAtBand reports whether the most recent uptake attempt at this
// exact band was refused and nothing has changed the band since. One grant or
// one band change clears the suppression.
func feedRefusedAtBand(band int64, actions []ActionDigest) bool {
	for index := len(actions) - 1; index >= 0; index-- {
		action := actions[index]
		if action.Signal != band {
			return false
		}
		if action.Choice != ChoiceFeed {
			continue
		}
		return action.Outcome == "denied"
	}
	return false
}

// stalled counts the recorded decisions taken since the last reorientation
// that all carried the present band. It bounds how long the controller will
// persist on an uninformative gradient, and it restarts the count at every
// tumble so a fresh heading is always given StallTolerance decisions to
// produce evidence.
func stalled(band int64, actions []ActionDigest) bool {
	count := 0
	for index := len(actions) - 1; index >= 0; index-- {
		if actions[index].Choice == ChoiceTumble {
			break
		}
		if actions[index].Signal != band {
			break
		}
		count++
	}
	return count >= StallTolerance
}

// blindChoice is the declared-entropy control. The draw is a pinned
// counter-based pseudo-random function of the sealed seed and the decision
// index; the world itself declares no chance, so replay is exact.
func blindChoice(seed uint64, index int) string {
	offered := [4]string{ChoiceRun, ChoiceTumble, ChoiceFeed, ChoiceHold}
	return offered[Draw(seed, uint64(index))%4]
}

// Draw is the pinned SplitMix64 finalizer used by the blind control. It is
// named and fixed so a recorded run can be reproduced exactly.
func Draw(seed, index uint64) uint64 {
	value := seed + 0x9E3779B97F4A7C15*(index+1)
	value ^= value >> 30
	value *= 0xBF58476D1CE4E5B9
	value ^= value >> 27
	value *= 0x94D049BB133111EB
	value ^= value >> 31
	return value
}
