package house

import (
	"fmt"
	"slices"
)

const HandoffBytes = 16_000

var errHandoffTooLarge = fmt.Errorf("handoff declined: the latest instructions and required source material exceed the %d-byte limit", HandoffBytes)

// FitHandoff keeps the caller's required material intact and adds whole recent
// items as space permits. Archive references count toward the same wire budget.
// History, returned items and archive references are in chronological order.
func FitHandoff[E, T any](history []E, load func(E) (T, error), line func(E) int,
	encode func([]T, []int) ([]byte, error)) ([]T, []int, error) {
	var kept []T
	var omitted []int
	for _, item := range history {
		omitted = append(omitted, line(item))
	}
	wire, err := encode(nil, omitted)
	if err != nil {
		return nil, nil, err
	}
	if len(wire) > HandoffBytes {
		return nil, nil, errHandoffTooLarge
	}
	for i := len(history) - 1; i >= 0; i-- {
		item, err := load(history[i])
		if err != nil {
			return nil, nil, err
		}
		candidate := append([]T{item}, kept...)
		archive := slices.Delete(slices.Clone(omitted), i, i+1)
		wire, err := encode(candidate, archive)
		if err != nil {
			return nil, nil, err
		}
		if len(wire) <= HandoffBytes {
			kept, omitted = candidate, archive
		}
	}
	return kept, omitted, nil
}
