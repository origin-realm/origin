package main

import (
	"math"

	"github.com/origin-realm/origin/nous/memory"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	walkerUncertain = "I do not know if I can cross at this depth."
	walkerMaxDepth  = 1000 // Public test-tide range in millimeters.
	walkerDepthBins = 40
	walkerDepthBand = walkerMaxDepth / walkerDepthBins
)

type walkerAdaptiveStudy struct {
	memory    *memory.Adaptive
	refused   map[int]int           // Exact depth -> success revision at its last refusal.
	crossed   map[int]walkerSuccess // One current positive outcome per exact depth.
	revision  int                   // Orders actual successes; independent of the world clock.
	witnesses int                   // Only completed crossings, including actual refusals.
}

type walkerSuccess struct {
	revision int
	spent    bool // One retry per unchanged positive outcome, even if witnessed again.
}

func (s walkerSuccess) supports(crossed, target, refusedAt int) bool {
	return !s.spent && s.revision > refusedAt && crossed >= target-walkerDepthBand
}

func newWalkerAdaptiveStudy() *walkerAdaptiveStudy {
	return &walkerAdaptiveStudy{memory: memory.NewAdaptive(), refused: make(map[int]int), crossed: make(map[int]walkerSuccess)}
}

// Use evenly spaced thresholds across the observable range, not the world's
// crossing rule, tide phase, or hour number. Nearby depths share cues; this
// can guide exploration but cannot substitute for an exact refusal.
func walkerDepthCues(depth int) [walkerDepthBins]bool {
	var cues [walkerDepthBins]bool
	for i := range cues {
		cues[i] = depth >= (i+1)*walkerDepthBand
	}
	return cues
}

type walkerAdaptivePolicy struct {
	RiskPercent int         `json:"risk_percent"`
	Preferred   spec.VerbID `json:"preferred"`
	Decisive    bool        `json:"decisive"`
	RefusedHere bool        `json:"refused_here"`
	CouldRevise bool        `json:"success_would_revise"`
	Probe       bool        `json:"probe"`
	Revised     bool        `json:"revised_preference,omitempty"`
	EpochProbe  bool        `json:"epoch_probe,omitempty"`
}

func (s *walkerAdaptiveStudy) consult(depth int) walkerAdaptivePolicy {
	cues := walkerDepthCues(depth)
	advice := s.memory.Predict(cues[:])
	refusedAt, refused := s.refused[depth]
	policy := walkerAdaptivePolicy{
		RiskPercent: int(math.Round(100 * advice.Risk)), Preferred: "cross", Decisive: advice.Decisive,
		RefusedHere: refused, CouldRevise: advice.Probe,
	}
	if advice.Harmful {
		policy.Preferred = "wait"
	}
	if refused && (advice.Probe || !advice.Harmful) {
		for crossedDepth, success := range s.crossed {
			if success.supports(crossedDepth, depth, refusedAt) {
				// One new foothold can justify testing an uncertain refusal
				// or following a preference that evidence already changed.
				policy.Probe = advice.Probe
				policy.Revised = !advice.Harmful
				break
			}
		}
	}
	return policy
}

func (p walkerAdaptivePolicy) fallback() spec.VerbID {
	if p.RefusedHere && !p.Probe && !p.Revised && !p.EpochProbe {
		return "wait"
	}
	return "cross"
}

func (p walkerAdaptivePolicy) lesson() string {
	switch {
	case p.EpochProbe:
		return "An actual crossing contradicted my earlier experience. I will check this older refusal once."
	case p.Probe:
		return "I failed at this depth before. A new crossing elsewhere makes it worth testing once more."
	case p.Revised:
		return "I failed at this depth before. With new crossing evidence, I will choose the causeway now."
	case p.RefusedHere:
		return "I tried this depth before and could not cross."
	case p.Decisive && p.Preferred == "cross":
		return "I have crossed at similar depths."
	case p.Decisive && p.Preferred == "wait":
		return "Similar depths have stopped me; I am not sure about this one."
	default:
		return walkerUncertain
	}
}

// Called only once a committed cross has a world result. Waiting or mending
// never supplies either a success or a refusal.
func (s *walkerAdaptiveStudy) witness(depth int, refused, retry bool) {
	if retry {
		// Spend the evidence that justified this action, but not a fresh
		// success actually obtained by the retry itself.
		refusedAt := s.refused[depth]
		for crossedDepth, success := range s.crossed {
			if success.supports(crossedDepth, depth, refusedAt) {
				success.spent = true
				s.crossed[crossedDepth] = success
			}
		}
	}
	cues := walkerDepthCues(depth)
	s.memory.Witness(cues[:], refused)
	s.witnesses++
	if refused {
		s.refused[depth] = s.revision
		delete(s.crossed, depth)
		return
	}
	delete(s.refused, depth)
	// A new witness at a familiar depth can come after another depth's
	// refusal. It is eligible if that positive outcome was not already spent.
	s.revision++
	success := s.crossed[depth]
	success.revision = s.revision
	s.crossed[depth] = success
}
