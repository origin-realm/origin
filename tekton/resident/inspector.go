// Package resident exposes Realm evidence to a trusted physical operator.
// It is separate from TEKTON's legacy inspector and grants no execution rights.
package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/nous/resident/supervision"
)

type Inspector struct{ view supervision.Inspection }

func Open(ctx context.Context, directory string, binding supervision.InspectionBinding, access supervision.OperatorAccess) (*Inspector, error) {
	view, err := supervision.InspectEvidence(ctx, directory, binding, access)
	return &Inspector{view: view}, err
}

// Snapshot copies every nested raw byte slice, phase and optional private field.
func (inspector *Inspector) Snapshot() supervision.Inspection {
	view := copyValue(inspector.view)
	view.RecoveryAdvice = inspector.view.RecoveryAdvice
	view.PopulationSummary = inspector.view.PopulationSummary
	return view
}

// Event is a cursor into a verified historical prefix, not a live-world step.
// Private access must have been explicitly requested when opening the inspector.
func (inspector *Inspector) Event(index int) (chronos.AionDecree, error) {
	if inspector == nil || !inspector.view.WorldPrefixVerified || inspector.view.Private == nil {
		return chronos.AionDecree{}, errors.New("resident inspector: verified trusted private view required")
	}
	if index < 0 || index >= len(inspector.view.Private.History) {
		return chronos.AionDecree{}, errors.New("resident inspector: cursor outside verified prefix")
	}
	return copyValue(inspector.view.Private.History[index]), nil
}

func copyValue[T any](value T) T {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var result T
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		panic(err)
	}
	return result
}
