package oh

import (
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh/rules"
)

type MaterialManifest = rules.MaterialManifest
type MaterialUse = rules.MaterialUse

const MaxMaterialManifestBytes = rules.MaxMaterialManifestBytes

// MaterialCheck runs deterministically on the admitted manifest. Needs, when
// set, names the checker version of the one required native upstream result.
// Run must return error unless it actually accepts the evidence.
type MaterialCheck struct {
	Needs string
	Run   func(MaterialManifest, *MaterialManifest) ([]byte, error)
	// SeparateAnswer allows a stand-alone check to validate a body distinct
	// from its original. MatchOriginal requires a relay's original to equal
	// the required upstream question's original. Both are versioned policy.
	SeparateAnswer bool
	MatchOriginal  bool
}

// WithMaterialChecks opens the same ledger with a separate registry for
// checked materials. An unregistered checker never becomes manual review.
func (l *Ledger) WithMaterialChecks(registry map[string]MaterialCheck) *Ledger {
	checks := make(map[Ref]rules.MaterialCheck, len(l.materialChecks)+len(registry))
	for version, check := range l.materialChecks {
		checks[version] = check
	}
	for name, check := range registry {
		var needs Ref
		if check.Needs != "" {
			needs = hash([]byte(check.Needs))
		}
		checks[hash([]byte(name))] = rules.MaterialCheck{
			Needs:          needs,
			Run:            check.Run,
			SeparateAnswer: check.SeparateAnswer,
			MatchOriginal:  check.MatchOriginal,
		}
	}
	next := newLedger(l.dir, l.checks, checks)
	next.parent, next.pageSession = l.parent, l.pageSession
	return next
}

// MaterialResult calculates the proof result for the live checked submission.
// Replay checks the same bytes again; callers cannot substitute an upstream.
func (l *Ledger) MaterialResult(s Snapshot, task string, input []byte) ([]byte, error) {
	if s.dir != l.dir || s.historicalRefusal != "" {
		return nil, fmt.Errorf("open this ledger before checking material")
	}
	row := s.state.Tasks[hash([]byte(task))]
	if row == nil {
		return nil, fmt.Errorf("unknown question %q", task)
	}
	return s.state.MaterialResult(row, input, l.materialChecks[row.MaterialChecker])
}
