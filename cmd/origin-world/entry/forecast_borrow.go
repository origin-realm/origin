package entry

import "encoding/json"

// These details were already verified by the normal learn_from path. They
// are for the read-only preview, not additional inputs to a v1 forecast plan.
type forecastLearningCase struct {
	evidence   forecastEvidence
	source     string
	cut        forecastCut
	before     float64
	changeEnd  float64
	againstEnd float64
}

type forecastBorrowVote struct {
	Probability float64 `json:"p_change_wins"`
	WouldSelect string  `json:"would_select"`
}

type forecastBorrowArm struct {
	PastEnd     float64  `json:"past_end"`
	PastDelta   float64  `json:"past_delta"`
	IfSameDelta *float64 `json:"if_same_delta"`
	RangeCheck  string   `json:"range_check"`
}

type forecastBorrowCase struct {
	Case       string            `json:"case"`
	PlanDigest string            `json:"plan_digest"`
	Source     string            `json:"source"`
	SourceCut  forecastCut       `json:"source_cut"`
	Before     float64           `json:"source_value"`
	Outcome    string            `json:"settled_outcome"`
	Change     forecastBorrowArm `json:"change"`
	Against    forecastBorrowArm `json:"against"`
}

type forecastBorrowPreview struct {
	Goal          forecastGoal         `json:"goal"`
	Source        string               `json:"source"`
	SourceCut     forecastCut          `json:"source_cut"`
	Before        float64              `json:"source_value"`
	Change        json.RawMessage      `json:"change"`
	Against       json.RawMessage      `json:"against"`
	DeclaredRange []float64            `json:"declared_range,omitempty"`
	WithoutCases  forecastBorrowVote   `json:"without_cases"`
	WithCases     forecastBorrowVote   `json:"with_cases"`
	Cases         []forecastBorrowCase `json:"cases"`
	Applicability string               `json:"applicability"`
	Meaning       string               `json:"meaning"`
	Next          string               `json:"next"`
}

func (p forecastPlan) borrowPreview(bounds []float64, learned []forecastLearningCase) forecastBorrowPreview {
	without, noCasesArm := forecastChoice(p.Prior, nil)
	preview := forecastBorrowPreview{
		Goal: p.Goal, Source: p.Source, SourceCut: p.SourceCut, Before: p.Before,
		Change: p.Change, Against: p.Against, DeclaredRange: bounds,
		WithoutCases: forecastBorrowVote{without, noCasesArm},
		WithCases:    forecastBorrowVote{p.Probability, p.Selected},
		Cases:        make([]forecastBorrowCase, 0, len(learned)), Applicability: "unestablished",
		Meaning: "The old case has been independently verified; neither current branch has been run. if_same_delta is only a hypothetical reuse of the old delta, not a current final value. Falling outside the bounds does not mean this arm will lose, and staying within the bounds does not prove that the old outcome can be reused.",
		Next:    "You can keep or remove selected learn_from cases, or create another forecast without learn_from. The forecast is written only when borrow_preview is omitted. You can pass this source_cut.digest back as expect_source_cut; if the cut changes, review it again.",
	}
	for _, old := range learned {
		preview.Cases = append(preview.Cases, forecastBorrowCase{
			Case: old.evidence.Case, PlanDigest: old.evidence.Plan, Source: old.source,
			SourceCut: old.cut, Before: old.before, Outcome: old.evidence.Outcome,
			Change:  borrowArm(old.changeEnd, old.before, p.Before, bounds),
			Against: borrowArm(old.againstEnd, old.before, p.Before, bounds),
		})
	}
	return preview
}

func borrowArm(oldEnd, oldStart, current float64, bounds []float64) forecastBorrowArm {
	arm := forecastBorrowArm{PastEnd: oldEnd, PastDelta: oldEnd - oldStart, RangeCheck: "not_computable"}
	projected := current + arm.PastDelta
	if finite(projected) == nil {
		return arm
	}
	arm.IfSameDelta = &projected
	switch {
	case len(bounds) != 2:
		arm.RangeCheck = "not_declared"
	case projected < bounds[0] || projected > bounds[1]:
		arm.RangeCheck = "outside_declared_range"
	default:
		arm.RangeCheck = "inside_declared_range"
	}
	return arm
}
