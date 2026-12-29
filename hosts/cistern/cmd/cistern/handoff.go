package main

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/attemptstore"
	"github.com/origin-realm/origin/proto/spec"

	cistern "github.com/origin-realm/origin/hosts/cistern"
)

type handoffReport struct {
	RunID         spec.RunID           `json:"run_id"`
	Scripture     spec.Hash            `json:"scripture"`
	Prefix        chronos.PrefixAnchor `json:"prefix"`
	Status        string               `json:"status"`
	NextMoment    *spec.WorldMoment    `json:"next_moment,omitempty"`
	RequestID     string               `json:"request_id,omitempty"`
	AttemptDigest spec.Hash            `json:"attempt_digest,omitempty"`
}

func readHandoff(configuration options) (handoffReport, error) {
	runtime, history, err := openObservationSnapshot(configuration)
	if err != nil {
		return handoffReport{}, errors.New("could not verify the closed world journal")
	}
	deeds := len(runtime.History())
	if deeds < 1 || (deeds-1)%2 != 0 {
		return handoffReport{}, errors.New("world is not a complete authored prefix")
	}
	next := spec.WorldMoment((deeds - 1) / 2)
	if err := assertCompletedPrefix(runtime, next); err != nil {
		return handoffReport{}, fmt.Errorf("world is not a complete authored prefix: %w", err)
	}
	anchor, err := history.PrefixAnchor(spec.LedgerPosition(deeds))
	if err != nil {
		return handoffReport{}, err
	}
	answer := handoffReport{RunID: runtime.Run(), Scripture: runtime.Scripture(), Prefix: anchor, Status: "complete"}
	if next == cistern.MomentBudget {
		return answer, nil
	}

	if err := checkAuthoredAttemptPaths(configuration.attempts); err != nil {
		return handoffReport{}, err
	}
	requests := make([]resident.Request, cistern.MomentBudget)
	for moment := range requests {
		requests[moment] = cistern.RequestFor(spec.WorldMoment(moment))
	}
	attempts, err := attemptstore.InspectAttemptHistory(configuration.attempts, requests)
	if err != nil {
		return handoffReport{}, err
	}
	for moment := spec.WorldMoment(0); moment < next; moment++ {
		request := requests[moment]
		if saved := attempts[request.RequestID]; len(saved) > 0 {
			if err := checkCompletedAttempt(runtime, request, moment, saved); err != nil {
				return handoffReport{}, fmt.Errorf("completed moment %d has inconsistent attempt evidence: %w", moment, err)
			}
		}
	}
	for moment := next + 1; moment < cistern.MomentBudget; moment++ {
		request := requests[moment]
		if len(attempts[request.RequestID]) != 0 {
			return handoffReport{}, fmt.Errorf("future attempt %s at moment %d already exists; handoff is ambiguous", request.RequestID, moment)
		}
	}

	request := requests[next]
	answer.Status, answer.NextMoment, answer.RequestID = "no_cached_proposal", &next, request.RequestID
	records := attempts[request.RequestID]
	if len(records) == 0 {
		return answer, nil
	}
	saved := records[len(records)-1]
	if saved.Phase != resident.PhaseProposed {
		return handoffReport{}, fmt.Errorf("moment %d requires one saved definitely-unsubmitted proposal; phase=%s", next, saved.Phase)
	}
	if err := checkAttemptRevisions(runtime, records[:len(records)-1]); err != nil {
		return handoffReport{}, err
	}
	if _, err := restoreAuthoredProposal(runtime, request, saved, next, refuseHandoffCheckpoint); err != nil {
		return handoffReport{}, err
	}
	digest, err := spec.CanonicalDigest(saved)
	if err != nil {
		return handoffReport{}, err
	}
	answer.Status, answer.AttemptDigest = "ready_cached_proposal", digest
	return answer, nil
}

func checkCompletedAttempt(runtime *kernel.Runtime, request resident.Request, moment spec.WorldMoment, records []resident.Record) error {
	latest := records[len(records)-1]
	if latest.Phase != resident.PhaseSubmitted || latest.ExpectedMoment != moment {
		return fmt.Errorf("a completed moment requires a matching submitted record, found phase=%s moment=%d", latest.Phase, latest.ExpectedMoment)
	}
	if err := requireCanonicalEqual("saved request and completed host request", latest.Request, request); err != nil {
		return err
	}
	if err := checkAttemptRevisions(runtime, records); err != nil {
		return err
	}
	prayer, err := proposalPrayer(latest.Proposal)
	if err != nil {
		return err
	}
	_, err = cistern.OutcomeFor(runtime.History(), prayer)
	return err
}

func checkAttemptRevisions(runtime *kernel.Runtime, records []resident.Record) error {
	var previous resident.Record
	for _, record := range records {
		if _, err := resident.Restore(runtime, record, refuseHandoffCheckpoint); err != nil {
			return fmt.Errorf("attempt %s revision %d: %w", record.Request.RequestID, record.Revision, err)
		}
		if previous.Proposal != nil {
			if previous.Answer != record.Answer {
				return fmt.Errorf("attempt %s changes its saved answer at revision %d", record.Request.RequestID, record.Revision)
			}
			if err := requireCanonicalEqual("successive revisions' saved proposals", previous.Proposal, record.Proposal); err != nil {
				return fmt.Errorf("attempt %s revision %d: %w", record.Request.RequestID, record.Revision, err)
			}
		}
		previous = record
	}
	return nil
}

func refuseHandoffCheckpoint(uint64, resident.Record) error {
	return errors.New("observe handoff cannot checkpoint")
}
