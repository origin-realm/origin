package precedent

import (
	"context"
	"errors"
	"maps"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	maxRows    = 40
	maxRecords = 128
)

var (
	errSearchBudget = errors.New("Precedent search was skipped: the shared volume or candidate count exceeds the search limit")
	errNotCurrent   = errors.New("The shared volume has changed, does not match this handoff packet, or its current history cannot be verified")

	nativeChecks, nativeChecksErr = resident.FixedNativeMaterialChecks()
)

type currentVolume struct {
	dir    string
	ledger *oh.Ledger
}

func openLedger(dir string, supplied oh.Snapshot) *oh.Ledger {
	var checks map[string]oh.Check
	for _, row := range supplied.Rows() {
		if row.Question.Checker == "" {
			continue
		}
		// Use the same native, in-process checks as the Oh entry point for
		// mixed volumes. A manual-only volume needn't scan for gate names.
		checks = make(map[string]oh.Check)
		for name, check := range counter.Registry(dir, counter.LedgerJudge, "") {
			checks[name] = check
		}
		break
	}
	return oh.NewLedger(dir, checks).WithMaterialChecks(materialChecks())
}

func materialChecks() map[string]oh.MaterialCheck {
	return maps.Clone(nativeChecks)
}

func (v *currentVolume) read(ctx context.Context, expected oh.Snapshot) (oh.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return oh.Snapshot{}, err
	}
	head, err := timeline.Head(v.dir)
	if err != nil {
		return oh.Snapshot{}, errNotCurrent
	}
	if head > maxRecords || len(expected.Log) > maxRecords {
		return oh.Snapshot{}, errSearchBudget
	}
	if expected.Digest == "" || head != len(expected.Log) {
		return oh.Snapshot{}, errNotCurrent
	}
	// Head is an inexpensive guard, not a volume identity. Only the
	// native Open attests the committed history, including same-step forks.
	if v.ledger == nil {
		v.ledger = openLedger(v.dir, expected)
	}
	current, err := v.ledger.Open()
	if cancel := ctx.Err(); cancel != nil {
		return oh.Snapshot{}, cancel
	}
	if err != nil {
		if nativeChecksErr != nil {
			return oh.Snapshot{}, nativeChecksErr
		}
		return oh.Snapshot{}, errNotCurrent
	}
	if len(current.Log) > maxRecords || len(current.Rows()) > maxRows {
		return oh.Snapshot{}, errSearchBudget
	}
	if current.Digest != expected.Digest || len(current.Log) != head {
		return oh.Snapshot{}, errNotCurrent
	}
	return current, nil
}
