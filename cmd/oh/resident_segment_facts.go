package main

import (
	"context"
	"encoding/json"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
)

type residentSegmentState struct {
	PC        string   `json:"pc"`
	Registers []string `json:"regs"`
	Steps     string   `json:"steps"`
	Cost      int      `json:"cost"`
	UsedPrior bool     `json:"used_prior"`
}

type residentSegmentCall struct {
	Position int    `json:"position"`
	Slot     int    `json:"slot"`
	Rounds   string `json:"rounds"`
}

type residentSegmentFacts struct {
	State            *residentSegmentState `json:"state"`
	DynamicWork      int                   `json:"dynamicWork"`
	Actions          int                   `json:"actions"`
	PriorSlot        int                   `json:"priorSlot"`
	DirectPriorCalls []residentSegmentCall `json:"directPriorCalls"`
	Meaning          string                `json:"meaning"`
}

const residentSegmentFactsMeaning = "steps counts cumulative actual primitive steps, cost is cumulative static cost, and dynamicWork is cumulative dynamic work. actions counts only top-level actions in this segment. directPriorCalls lists only top-level positive-round calls in this segment (one-based action numbers, zero-based slots, and rounds as the first argument in decimal). It does not describe indirect or earlier use. See state.used_prior in the replay output for whether prior evidence has been used at any point."

func readResidentSegmentFacts(ctx context.Context, archive resident.Archive, detail resident.Detail) *residentSegmentFacts {
	row := detail.Task
	checker := row.Question.MaterialChecker
	if !countercheck.IsSegment(checker) || row.Status != oh.Passed || row.Submission == nil ||
		detail.Native == nil || !detail.Native.Approved || !detail.Native.Replayed || detail.Native.Checker != checker {
		return nil
	}
	var verified struct {
		Accepted    bool                  `json:"accepted"`
		State       *residentSegmentState `json:"state"`
		DynamicWork int                   `json:"dynamic_work"`
	}
	if err := json.Unmarshal([]byte(detail.Native.Output), &verified); err != nil || !verified.Accepted || verified.State == nil {
		return nil
	}
	raw, err := archive.Raw(ctx, row.Submission.CheckInput)
	if err != nil {
		return nil
	}
	body := []byte(detail.Body)
	first := firstResidentSegment(raw, checker)
	inspection, err := counter.InspectSegment(first, body)
	if err != nil {
		return nil
	}
	calls := make([]residentSegmentCall, 0, len(inspection.Calls))
	for _, call := range inspection.Calls {
		if call.Slot == inspection.PriorSlot && call.Rounds != "0" {
			calls = append(calls, residentSegmentCall{Position: call.Position, Slot: call.Slot, Rounds: call.Rounds})
		}
	}
	return &residentSegmentFacts{
		State: verified.State, DynamicWork: verified.DynamicWork, Actions: inspection.Actions,
		PriorSlot: inspection.PriorSlot, DirectPriorCalls: calls, Meaning: residentSegmentFactsMeaning,
	}
}

// Archive.Detail and ledger replay have already bound this manifest and its
// direct ancestry. Follow those exact embedded bytes, not another branch
// with the same original or checker. At depth one the upstream is the rule,
// not part of the segment chain.
func firstResidentSegment(raw []byte, checker string) []byte {
	for countercheck.IsSegment(checker) {
		var manifest oh.MaterialManifest
		if err := json.Unmarshal(raw, &manifest); err != nil || len(manifest.Upstream) != 1 {
			return nil
		}
		checker = countercheck.SegmentNeeds(checker)
		if checker == countercheck.ProblemRule {
			return manifest.Body
		}
		raw = manifest.Upstream[0].Manifest
	}
	return nil
}
