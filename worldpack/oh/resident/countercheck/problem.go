package countercheck

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	// ProblemVersion identifies the contract that separates the problem from its proof.
	ProblemVersion = "counter-problem/v1"
	// ProblemRule checks an independent rule proof against the problem.
	ProblemRule = ProblemVersion + "/rule"
	// ProblemRelay checks a proof using the accepted rule for the same problem.
	ProblemRelay = ProblemVersion + "/relay"
)

const maxProblemBytes = 1 << 10

// ProblemRegistry binds the machine-only problem contract to the provided
// bounded lab functions. The lab owns the problem and certificate syntax;
// the ledger owns which accepted rule is eligible as the upstream receipt.
func ProblemRegistry(
	version string,
	machine func([]byte) (string, error),
	rule func(problem, body []byte) ([]byte, error),
	relay func(problem, rule, body []byte) ([]byte, error),
) map[string]oh.MaterialCheck {
	return problemRegistry(version, machine, rule, relay, verifyProblemDecision)
}

func problemRegistry(
	version string,
	machine func([]byte) (string, error),
	rule func(problem, body []byte) ([]byte, error),
	relay func(problem, rule, body []byte) ([]byte, error),
	verify func(string, []byte, error) ([]byte, error),
) map[string]oh.MaterialCheck {
	if version != ProblemVersion || machine == nil || rule == nil || relay == nil {
		return nil
	}
	return map[string]oh.MaterialCheck{
		ProblemRule: {
			SeparateAnswer: true,
			Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
				if err := validateProblem(manifest.Original, machine); err != nil {
					return nil, fmt.Errorf("%s: %w", ProblemRule, err)
				}
				if prior != nil {
					return nil, fmt.Errorf("%s: unexpected upstream rule", ProblemRule)
				}
				if err := validateProofBody(manifest); err != nil {
					return nil, fmt.Errorf("%s: %w", ProblemRule, err)
				}
				result, err := rule(manifest.Original, manifest.Body)
				return verify(ProblemRule, result, err)
			},
		},
		ProblemRelay: {
			Needs:         ProblemRule,
			MatchOriginal: true,
			Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
				if err := validateProblem(manifest.Original, machine); err != nil {
					return nil, fmt.Errorf("%s: %w", ProblemRelay, err)
				}
				if prior == nil || !bytes.Equal(manifest.Original, prior.Original) {
					return nil, fmt.Errorf("%s: upstream rule must have the same problem bytes", ProblemRelay)
				}
				if err := validateProofBody(*prior); err != nil {
					return nil, fmt.Errorf("%s: upstream rule: %w", ProblemRelay, err)
				}
				if err := validateProofBody(manifest); err != nil {
					return nil, fmt.Errorf("%s: %w", ProblemRelay, err)
				}
				result, err := relay(manifest.Original, prior.Body, manifest.Body)
				return verify(ProblemRelay, result, err)
			},
		},
	}
}

func validateProblem(problem []byte, machine func([]byte) (string, error)) error {
	if len(problem) > maxProblemBytes {
		return fmt.Errorf("problem exceeds %d bytes", maxProblemBytes)
	}
	if len(bytes.TrimSpace(problem)) == 0 {
		return errors.New("missing problem")
	}
	name, err := machine(problem)
	if err != nil {
		return problemCheckError{message: "The original problem failed validation", cause: err}
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("missing problem machine")
	}
	return nil
}

func validateProofBody(manifest oh.MaterialManifest) error {
	if len(bytes.TrimSpace(manifest.Body)) == 0 || bytes.Equal(manifest.Body, manifest.Original) {
		return errors.New("body must carry a separate, nonempty proof")
	}
	return nil
}
