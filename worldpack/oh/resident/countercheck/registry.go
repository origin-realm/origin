// Package countercheck binds the resident counter checkers to native material tasks.
package countercheck

import (
	"bytes"
	"fmt"
	"maps"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	// Version identifies the supported bounded resident checker contract.
	Version = "counter-resident/v1"
	// Rule checks a submitted rule without dependencies.
	Rule = Version + "/rule"
	// Relay checks a proof against a previously accepted Rule.
	Relay            = Version + "/relay"
	maxDecisionBytes = 16 << 10
)

// NativeRegistry binds all supported native checker contracts, or returns no
// checks if any version or required callback is unsupported.
func NativeRegistry(
	residentVersion string,
	residentCheck func([]byte) ([]byte, error),
	residentRelay func([]byte, []byte) ([]byte, error),
	problemVersion string,
	machine func([]byte) (string, error),
	problemRule func([]byte, []byte) ([]byte, error),
	problemRelay func([]byte, []byte, []byte) ([]byte, error),
	segmentVersion string,
	segmentCheck func([]byte, []byte, [][]byte, []byte) ([]byte, error),
	prefixVersion string,
	prefixCheck func(problem, body []byte) ([]byte, error),
	packedVersion string,
	unpack func([]byte) ([]byte, error),
	packedCheck func(problem, original []byte) ([]byte, error),
) (map[string]oh.MaterialCheck, error) {
	checks := Registry(residentVersion, residentCheck, residentRelay)
	if checks == nil {
		return nil, fmt.Errorf("native resident checks require version %q and both callbacks", Version)
	}
	problem := ProblemRegistry(problemVersion, machine, problemRule, problemRelay)
	if problem == nil {
		return nil, fmt.Errorf("native problem checks require version %q and all callbacks", ProblemVersion)
	}
	segment := SegmentRegistry(segmentVersion, machine, segmentCheck)
	if segment == nil {
		return nil, fmt.Errorf("native segment checks require version %q and both callbacks", SegmentVersion)
	}
	if prefixVersion != supportedPrefixVersion || prefixCheck == nil {
		return nil, fmt.Errorf("native prefix checks require version %q and a callback", supportedPrefixVersion)
	}
	if packedVersion != PackedVersion || unpack == nil || packedCheck == nil {
		return nil, fmt.Errorf("native packed checks require version %q and both callbacks", PackedVersion)
	}
	maps.Copy(checks, problem)
	maps.Copy(checks, segment)
	checks[PrefixHalts] = prefixMaterialCheck(machine, prefixCheck)
	checks[PackedHalts] = packedMaterialCheck(machine, unpack, packedCheck)
	return checks, nil
}

// Registry returns the two material checks only for the exact supported
// version and a complete pair of bounded, deterministic lab functions.
// The lab functions enforce the certificate format and input/work budgets.
func Registry(version string, check func([]byte) ([]byte, error), relay func([]byte, []byte) ([]byte, error)) map[string]oh.MaterialCheck {
	if version != Version || check == nil || relay == nil {
		return nil
	}
	return map[string]oh.MaterialCheck{
		Rule: {
			Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
				if prior != nil {
					return nil, fmt.Errorf("%s: unexpected upstream rule", Rule)
				}
				if err := checkOriginal(manifest); err != nil {
					return nil, fmt.Errorf("%s: %w", Rule, err)
				}
				result, err := check(manifest.Original)
				return verifyDecision(Rule, result, err)
			},
		},
		Relay: {
			Needs: Rule,
			Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
				if prior == nil {
					return nil, fmt.Errorf("%s: missing upstream rule", Relay)
				}
				if err := checkOriginal(*prior); err != nil {
					return nil, fmt.Errorf("%s: upstream rule: %w", Relay, err)
				}
				if err := checkOriginal(manifest); err != nil {
					return nil, fmt.Errorf("%s: %w", Relay, err)
				}
				result, err := relay(prior.Body, manifest.Original)
				return verifyDecision(Relay, result, err)
			},
		},
	}
}

func checkOriginal(manifest oh.MaterialManifest) error {
	if len(bytes.TrimSpace(manifest.Original)) == 0 || !bytes.Equal(manifest.Body, manifest.Original) {
		return fmt.Errorf("body must reproduce the nonempty original")
	}
	return nil
}

func verifyDecision(name string, result []byte, runErr error) ([]byte, error) {
	if runErr != nil {
		return result, fmt.Errorf("%s: %w", name, runErr)
	}
	if len(result) > maxDecisionBytes {
		return result, fmt.Errorf("%s: decision exceeds %d bytes", name, maxDecisionBytes)
	}
	if basicVerdict(name, result) == "" {
		return result, fmt.Errorf("%s: invalid or unsuccessful decision", name)
	}
	return result, nil
}
