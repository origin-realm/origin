package main

import (
	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
)

type ruleFuturesReport struct {
	Cut        ruleFuturesCut                `json:"cut"`
	RuleChange ruleFuturesChange             `json:"rule_change"`
	Original   ruleFuturesSide               `json:"original"`
	Changed    ruleFuturesSide               `json:"changed"`
	Overlap    entry.AuthorStepRange         `json:"overlap"`
	PublicView entry.AuthorPublicViewCompare `json:"public_view"`
	Tail       *entry.AuthorUnpairedTail     `json:"unpaired_tail,omitempty"`
	Limits     string                        `json:"limits"`
}

type ruleFuturesCut struct {
	Step          int    `json:"step"`
	Position      int    `json:"position"`
	Prefix        string `json:"prefix"`
	ParentHistory string `json:"parent_history"`
}

type ruleFuturesChange struct {
	Step        int    `json:"step"`
	Position    int    `json:"position"`
	OriginalLaw string `json:"original_law"`
	ChangedLaw  string `json:"changed_law"`
}

type ruleFuturesSide struct {
	Head          int    `json:"head"`
	HistoryDigest string `json:"history_digest"`
}

// compareRuleFutures reports on evidence from the native direct-pair verifier.
// Its projection deliberately never treats a new law ID as a behavior change.
func compareRuleFutures(evidence ruleFuturesEvidence) (ruleFuturesReport, error) {
	at, fork := evidence.At, evidence.Fork
	if at < 0 || min(evidence.OriginalHead, evidence.ChangedHead) < at ||
		max(evidence.OriginalHead, evidence.ChangedHead) > taskMaxSteps {
		return ruleFuturesReport{}, entry.Invalid("The rule-futures histories do not cover a valid shared cut.")
	}
	if evidence.Position < 1 || fork.Kind != "fork" || fork.Step != at || fork.Position <= evidence.Position ||
		!nativeio.ValidName(fork.Parent) || fork.Digest != evidence.Prefix ||
		!nativeio.ValidNativeRoot(evidence.Prefix) ||
		!nativeio.ValidNativeRoot(evidence.OriginalDigest) ||
		!nativeio.ValidNativeRoot(evidence.ChangedDigest) {
		return ruleFuturesReport{}, entry.Invalid("The rule change is not pinned to the verified native cut.")
	}
	if evidence.OriginalLaw == "" || evidence.ChangedLaw == "" || evidence.OriginalLaw == evidence.ChangedLaw {
		return ruleFuturesReport{}, entry.Invalid("The verified cut does not record a change between distinct rules.")
	}

	original := ruleFutureViewWindow(at, evidence.OriginalHead, evidence.OriginalViews)
	changed := ruleFutureViewWindow(at, evidence.ChangedHead, evidence.ChangedViews)
	overlap, public, tail := entry.ComparePublicViewWindow(at, original, changed)
	return ruleFuturesReport{
		Cut: ruleFuturesCut{
			Step: at, Position: evidence.Position, Prefix: evidence.Prefix, ParentHistory: fork.Parent,
		},
		RuleChange: ruleFuturesChange{
			Step: fork.Step, Position: fork.Position, OriginalLaw: evidence.OriginalLaw, ChangedLaw: evidence.ChangedLaw,
		},
		Original:   ruleFuturesSide{Head: evidence.OriginalHead, HistoryDigest: evidence.OriginalDigest},
		Changed:    ruleFuturesSide{Head: evidence.ChangedHead, HistoryDigest: evidence.ChangedDigest},
		Overlap:    overlap,
		PublicView: public,
		Tail:       tail,
		Limits: "Left is the original rule; right is the changed rule. Only the authored public view is compared, " +
			"not the host's law identity, available actions, completion flag, or hidden state. " +
			"A gap leaves equality unknown, and an unpaired tail is not compared. " +
			"The common native cut does not prove later inputs matched or establish causation.",
	}, nil
}

func ruleFutureViewWindow(from, head int, views map[int]map[string]any) []map[string]any {
	window := make([]map[string]any, head-from+1)
	for index := range window {
		window[index] = views[from+index]
	}
	return window
}
