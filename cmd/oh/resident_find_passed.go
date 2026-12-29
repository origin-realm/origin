package main

import (
	"context"
	"errors"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var errResidentFindPassedUsage = errors.New("Only if you are authorized to query all currently passing submissions in this standalone local ordinary materials volume, use oh --ledger <original-volume> --material resident handoff --find-passed=<nonempty-exact-text>. Do not combine with other handoff options")
var errResidentFindPassedBook = errors.New("Could not verify the standalone local ordinary materials volume, or it changed during the query; no matches returned")

type residentFindPassedView struct {
	Meaning            string                    `json:"meaning"`
	State              string                    `json:"state"`
	Digest             string                    `json:"digest"`
	ThroughStep        int                       `json:"throughStep"`
	Eligible           int                       `json:"eligibleCurrentPassed"`
	Searched           int                       `json:"bodiesSearched"`
	Unavailable        int                       `json:"unavailableBodies"`
	AdoptionEdgesState string                    `json:"adoptionEdgesState,omitempty"`
	Matches            []residentFindPassedMatch `json:"matches"`
}

type residentFindPassedMatch struct {
	resident.PassedBodyMatch
	RecheckArgs  []string                `json:"sameLedgerRecheckArgs"`
	UsedByPassed []residentFindPassedUse `json:"usedByPassed"`
}

type residentFindPassedUse struct {
	Task           string `json:"task"`
	Submission     oh.Ref `json:"submission"`
	SubmissionStep int    `json:"submissionStep"`
	ReviewStep     int    `json:"reviewStep"`
}

func (cmd command) residentFindPassed(ctx context.Context, needle string) error {
	return cmd.readOrdinaryResidentBook(ctx, errResidentFindPassedUsage, errResidentFindPassedBook, func(book command, s oh.Snapshot) (any, error) {
		// If the archive cannot be opened, current candidates are unverified,
		// not findings of absence. The projection never opens other objects.
		archive, _ := resident.Open(book.dir)
		found, err := archive.FindPassedBodyText(ctx, s, needle)
		if err != nil {
			return nil, err
		}
		view := residentFindPassedView{
			Meaning: "Searches for exact contiguous text in currently passing submission bodies in this volume, excluding supporting evidence, and requires permission to query those bodies. Checks only the ledger's current pass status and body binding; it does not reverify receipts, endorse, or adopt anything. An unverified entry is not a non-match. The body digest identifies the entire submission body, including supporting evidence if present. Recheck arguments are not executed and are for this same volume only; further reading requires its own authorization. Direct bindings cover only the exact currently passing tickets at both ends, not supersession or the latest judgment. If ledger links could not all be checked, an empty column does not prove that none were registered. " + registeredMaterialUseMeaning,
			State:   "searched", Digest: s.Digest, ThroughStep: len(s.Log), Eligible: found.Eligible,
			Searched: found.Searched, Unavailable: found.Eligible - found.Searched,
			Matches: make([]residentFindPassedMatch, 0, len(found.Matches)),
		}
		if view.Unavailable != 0 {
			view.State = "partial"
		}
		if len(found.Matches) == 0 {
			return view, nil
		}

		passed := make(map[string]oh.Row)
		var tasks []string
		for _, row := range s.Rows() {
			if row.Status == oh.Passed {
				passed[row.Task] = row
				tasks = append(tasks, row.Task)
			}
		}
		uses, complete := projectResidentPassedUses(s, tasks, passed)
		view.AdoptionEdgesState = "checked"
		if !complete {
			view.AdoptionEdgesState = "partial"
		}
		for _, hit := range found.Matches {
			match := residentFindPassedMatch{
				PassedBodyMatch: hit, RecheckArgs: []string{"replay", "--submission", string(hit.Submission)},
				UsedByPassed: make([]residentFindPassedUse, 0, len(uses[hit.Task])),
			}
			for _, use := range uses[hit.Task] {
				match.UsedByPassed = append(match.UsedByPassed, residentFindPassedUse{
					Task: use.Task, Submission: passed[use.Task].Ticket, SubmissionStep: use.SubmissionStep, ReviewStep: use.ReviewStep,
				})
			}
			view.Matches = append(view.Matches, match)
		}
		return view, nil
	})
}
