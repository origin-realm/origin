package entry

import (
	"sort"

	"github.com/origin-realm/origin/worldpack/timeline"
)

// nativeEventBoundary includes all records at the requested world step, even
// when multiple forks happened without advancing it.
func nativeEventBoundary(h timeline.History, step int) int {
	return sort.Search(len(h.Events), func(i int) bool { return h.Events[i].Step > step })
}

// nativeStepRange borrows the actual step records in (n,m] from one already
// verified native history. The final step's Digest is the exact root at m.
// The caller must not modify the borrowed records or their inputs.
func nativeStepRange(h timeline.History, n, m int) ([]timeline.Event, bool) {
	if n < 0 || m <= n || m >= len(h.States) || (h.ForkAt > n && h.ForkAt <= m) {
		return nil, false
	}
	start, end := nativeEventBoundary(h, n), nativeEventBoundary(h, m)
	if end-start != m-n {
		return nil, false
	}
	priorPosition := 1 // Genesis, before every recorded native step.
	if start > 0 {
		priorPosition = h.Events[start-1].Position
	}
	steps := h.Events[start:end:end]
	for i, event := range steps {
		if event.Kind != "step" || event.Step != n+i+1 || event.Position <= priorPosition ||
			event.Digest == "" {
			return nil, false
		}
		priorPosition = event.Position
	}
	return steps, true
}
