package resident

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
)

// ContinueMaterial starts a single explicit next page for ordinary materials.
// Only selected questions' original bytes are copied. Inherited proof is read
// against the pinned parent, never filed as a new submission or approval.
func ContinueMaterial(ctx context.Context, parentDir, childDir string, selected []string) (oh.Snapshot, error) {
	var empty oh.Snapshot
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := rejectHost(parentDir); err != nil {
		return empty, err
	}
	if err := rejectHost(childDir); err != nil {
		return empty, err
	}
	parent := oh.NewLedger(parentDir)
	base, err := parent.Open()
	if err != nil {
		return empty, err
	}
	if _, nested := base.Continuation(); nested || !base.IntakeClosed() || !base.Sealed() || !OrdinaryMaterialWork(base) {
		return empty, errors.New("A continuation requires a sealed, first-generation ordinary material ledger closed to new claims")
	}
	if _, _, ok := materialRelease(base); !ok {
		return empty, errors.New("The parent ledger has no actual zero-dollar release authorization")
	}
	if len(selected) == 0 {
		return empty, errors.New("Explicitly select the remaining questions to continue")
	}
	questions, prereqs, err := base.ContinuationRows(selected...)
	if err != nil {
		return empty, err
	}
	parentArchive, err := Open(parentDir)
	if err != nil {
		return empty, err
	}
	originals := make([]Detail, 0, len(questions))
	for _, row := range questions {
		d, err := parentArchive.parentOriginal(ctx, base, row)
		if err != nil {
			return empty, fmt.Errorf("Remaining parent question %q: %w", row.Task, err)
		}
		if continuationSpecialOriginal(d.Original) {
			return empty, errors.New("Continuations do not migrate earlier corrections, reviews, or clarification workflows; no selected questions were written")
		}
		originals = append(originals, d)
	}
	for _, row := range prereqs {
		if _, err := parentArchive.checkedParentProof(ctx, base, row); err != nil {
			return empty, fmt.Errorf("Parent prerequisite %q: %w", row.Task, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}

	setup := func(stageDir string) error {
		childArchive, err := Create(stageDir)
		if err != nil {
			return err
		}
		for _, d := range originals {
			ref, err := childArchive.Put(ctx, []byte(d.Original))
			if err != nil {
				return err
			}
			if ref != d.OriginalRef {
				return errors.New("The new ledger's original does not match its fingerprint")
			}
		}
		stage := oh.NewContinuationLedger(stageDir, parent)
		current, err := stage.Open()
		if err != nil {
			return err
		}
		_, err = Check(ctx, stageDir, current)
		return err
	}
	return parent.NextMaterialPage(childDir, base, setup, selected...)
}

// materialRelease reports the authentic admitted release and its effective
// step in this page. A parent's release is effective from the child's genesis.
func materialRelease(s oh.Snapshot) (*oh.Release, int, bool) {
	if _, continued := s.Continuation(); continued {
		parent, ok := s.Parent()
		if !ok {
			return nil, 0, false
		}
		release, _, ok := directMaterialRelease(parent)
		return release, 1, ok
	}
	return directMaterialRelease(s)
}

func directMaterialRelease(s oh.Snapshot) (*oh.Release, int, bool) {
	for _, record := range s.Log {
		if release := record.Entry.Release; record.Rejection == "" && release != nil {
			return release, record.Step, release.MaxUSDCents == 0
		}
	}
	return nil, 0, false
}

func continuationSpecialOriginal(original string) bool {
	var marker struct{ Kind string }
	if json.Unmarshal([]byte(original), &marker) != nil {
		return false
	}
	return marker.Kind == amendmentKind || marker.Kind == amendmentReviewKind || marker.Kind == reviewQuestionKind
}
