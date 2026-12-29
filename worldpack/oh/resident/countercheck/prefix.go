package countercheck

import (
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
)

const supportedPrefixVersion = "counter-prefix/v1"

// PrefixHalts checks a standalone short-prefix proof of halting.
const PrefixHalts = supportedPrefixVersion + "/halts"

func prefixMaterialCheck(
	machine func([]byte) (string, error),
	check func(problem, body []byte) ([]byte, error),
) oh.MaterialCheck {
	return oh.MaterialCheck{
		SeparateAnswer: true,
		Run: func(manifest oh.MaterialManifest, prior *oh.MaterialManifest) ([]byte, error) {
			if err := validateProblem(manifest.Original, machine); err != nil {
				return nil, fmt.Errorf("%s: %w", PrefixHalts, err)
			}
			if prior != nil || len(manifest.Upstream) != 0 {
				return nil, fmt.Errorf("%s: unexpected upstream evidence", PrefixHalts)
			}
			if err := validateProofBody(manifest); err != nil {
				return nil, fmt.Errorf("%s: %w", PrefixHalts, err)
			}
			result, err := check(manifest.Original, manifest.Body)
			return verifyProblemDecision(PrefixHalts, result, err)
		},
	}
}
