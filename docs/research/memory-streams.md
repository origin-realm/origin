# Learning from a recorded stream

Use `memory.NewCueComparison` to compare two learners on the same sequence of decisions and outcomes from your own records. [Adaptive](../../nous/memory/adaptive.go) looks for harm associated with one cue at a time. [Interaction](../../nous/memory/interaction.go) also looks for conditional patterns in cue pairs and triples; on wide inputs it samples cues and subsets within fixed budgets. Both produce an estimated risk of harm before either sees the outcome for that row.

## Prepare your records

- Pick one decision and define what counts as harm for that decision. Keep the encounters in the order they happened, including encounters with no observed result. For each one, use only cues that were available at decision time.
- Give the boolean cues a fixed list of one or more distinct nonempty names. The comparison copies this list in order. Build each row's map from those names. A cue set to `false` is present; a missing or extra key is an error, even if there are as many keys as expected. New combinations of the same cues are valid.
- Supply a pointer to the observed outcome (`true` for harm, `false` for a witnessed harmless result). Use `nil` if no outcome was observed or if the outcome was not yet available before the next prediction. If outcomes arrive late, do not add them retroactively to earlier learning rows. Keep the original records and document that limitation.

For example, decode the `ignite-ledger.jsonl` from a [Genesis Ignite memory run](../../cmd/genesis-ignite/README.md). For each `kind: "chao-choice"`, derive your cues from the pre-decision depth in `chao_choice.sight.tide_mm`. Match `chao_choice.sight.moment` to `hour.moment` on a `kind: "hour"` record; do not join by the write timestamp `at`. For a settled `chao_choice.action` of `"cross"`, use `hour.chao_lesson.outcome`: `"refused"` is harm and `"crossed"` is harmless. Keep `"not-tried"` and choices without a settled hour as `nil`, not harmless. Feed the rows in world-moment order.

## Compare on your stream

Copy this into a Go file in a package that depends on ORIGIN. Pass your decoded rows, the end index of the warm-up prefix, and the start index of the final holdout. The indices are zero-based; the holdout starts at `holdoutStart`. Set `holdoutStart` to `len(rows)` to keep learning to the end, or to `prefixEnd` to freeze the learners immediately after the prefix.

```go
package streamcheck

import (
	"fmt"

	"github.com/origin-realm/origin/nous/memory"
)

type Encounter struct {
	Cues    map[string]bool
	Harmful *bool
}

type StreamScores struct {
	Prefix   memory.CueScores
	Learning memory.CueScores
	Holdout  memory.CueScores
}

// CompareRecordedStream scores the prefix, the subsequent learning segment,
// and the frozen final segment separately.
func CompareRecordedStream(names []string, rows []Encounter, prefixEnd, holdoutStart int) (StreamScores, error) {
	if prefixEnd < 0 || holdoutStart < prefixEnd || holdoutStart > len(rows) {
		return StreamScores{}, fmt.Errorf("want 0 <= prefixEnd <= holdoutStart <= %d", len(rows))
	}
	comparison, err := memory.NewCueComparison(names)
	if err != nil {
		return StreamScores{}, err
	}
	for index, row := range rows[:prefixEnd] {
		if _, err := comparison.Learn(row.Cues, row.Harmful); err != nil {
			return StreamScores{}, fmt.Errorf("row %d: %w", index, err)
		}
	}
	prefix, _ := comparison.Scores()
	comparison.ResetScores()
	for index, row := range rows[prefixEnd:holdoutStart] {
		if _, err := comparison.Learn(row.Cues, row.Harmful); err != nil {
			return StreamScores{}, fmt.Errorf("row %d: %w", prefixEnd+index, err)
		}
	}
	for index, row := range rows[holdoutStart:] {
		if _, err := comparison.Holdout(row.Cues, row.Harmful); err != nil {
			return StreamScores{}, fmt.Errorf("row %d: %w", holdoutStart+index, err)
		}
	}
	learning, holdout := comparison.Scores()
	return StreamScores{Prefix: prefix, Learning: learning, Holdout: holdout}, nil
}
```

`Learn` returns both forecasts made before the update, and teaches both learners only when the outcome is non-nil. `Holdout` returns and scores forecasts the same way but never teaches. Capture the returned `CueForecast` alongside your own record ID if you need to audit individual predictions. The comparison does not retain the row map or outcome pointer. An invalid row changes neither model nor scores.

To score more consecutive learning segments, keep the same comparison, submit rows serially, take a `Scores` snapshot at each boundary, then call `ResetScores` to clear just the counters. Do not call `Learn` during a holdout if you intend to measure one frozen model state. To resume after a restart, rebuild with the same ordered schema and replay the original learning prefix in order; if you already learned through later segments, replay their learning rows too. Call `ResetScores()` after replay if you want scores only for the next segment; otherwise the replayed rows count toward its learning denominator. Scores are not a model checkpoint, and copying a comparison is not a way to save or fork its state.

## Read the result

Report `Observed` out of `Rows` for each segment; the difference is the number of encounters without feedback. The squared errors compare `Advice.Risk` against 1 for harm or 0 for a harmless outcome. Call `MeanSquaredError()` on the segment's `CueScores`: a lower mean is better on those labeled rows. If it returns `ok == false`, report **no observed outcomes**, not zero error. An entirely unlabeled final segment cannot tell you which learner predicts better.

This compares forecasts on the same recorded outcomes. It does not simulate what another policy would have encountered or done. If the original policy only tried some actions, the known outcomes may not represent all encounters. Delayed feedback can bias that set further. Choose the holdout boundary before inspecting its scores.

For chronological observation windows and a resident's firsthand evidence, see [`Recall` and `Timeline`](../../nous/memory/recall.go). This comparison works on caller-supplied cues for each decision. It does not replay a world, import old experiments, or reproduce their rules or policy.
