package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/installation"
	"github.com/origin-realm/origin/kosmos/aions/metron"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

type deskInspection struct {
	Instance             string                         `json:"instance"`
	ManifestDigest       spec.Hash                      `json:"manifest_digest"`
	Disposition          string                         `json:"disposition"`
	WorldPrefixVerified  bool                           `json:"world_prefix_verified"`
	OperationsConsistent bool                           `json:"operations_consistent"`
	Phases               []supervision.PhaseView        `json:"phases"`
	Unknowns             []string                       `json:"unknowns"`
	Issues               []supervision.InspectionIssue  `json:"issues"`
	Observations         map[spec.SelfID]spec.Percept   `json:"observations,omitempty"`
}

func inspectInstallation(ctx context.Context, catalog installation.InstallationCatalog, directory string, document []byte, operatorObservations bool, encoder *json.Encoder) error {
	// Native inspection takes temporary custody, not an append handle. Keep
	// the private carrier internal: export only verified resident deliveries.
	result, err := catalog.InspectPlanned(ctx, directory, document, supervision.OperatorAccess{
		TrustedOperator: operatorObservations, IncludePrivate: operatorObservations,
	})
	if len(result.Domains) == 0 {
		return err
	}
	domain := result.Domains[0]
	view := domain.Evidence
	report := deskInspection{
		Instance: domain.Instance, ManifestDigest: result.ManifestDigest,
		Disposition: view.Disposition, WorldPrefixVerified: view.WorldPrefixVerified,
		OperationsConsistent: view.OperationsConsistent, Phases: view.Phases, Unknowns: view.Unknowns, Issues: view.Issues,
	}
	if view.WorldPrefixVerified && view.OperationsConsistent && view.Private != nil {
		var observationErr error
		report.Observations, observationErr = readObservations(view)
		err = errors.Join(err, observationErr)
	}
	return errors.Join(err, encoder.Encode(report))
}

func readObservations(view supervision.Inspection) (map[spec.SelfID]spec.Percept, error) {
	beta, err := admittedResearcher(view)
	if err != nil {
		return nil, err
	}
	observations := make(map[spec.SelfID]spec.Percept, 2)
	for _, standing := range []resident.Request{
		{SelfID: metron.ResearcherA, IncarnationID: metron.ResearcherAIncarnation, MindEpochID: metron.ResearcherAMindEpoch},
		beta,
	} {
		for index := len(view.Private.History) - 1; index >= 0; index-- {
			deed := view.Private.History[index]
			delivery, err := resident.RecordedDelivery(deed, view.RunID, view.Scripture, standing)
			if errors.Is(err, resident.ErrNoPercept) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read %s delivery: %w", standing.SelfID, err)
			}
			observations[standing.SelfID] = delivery.Percept
			break
		}
		if _, found := observations[standing.SelfID]; !found {
			return nil, fmt.Errorf("read %s delivery: %w", standing.SelfID, resident.ErrNoPercept)
		}
	}
	return observations, nil
}

func admittedResearcher(view supervision.Inspection) (resident.Request, error) {
	conflict := fmt.Errorf("read %s admission: %w", metron.ResearcherB, supervision.ErrConflict)
	state, history := view.Private.State, view.Private.History
	if state.Config.Ark.SelfID != metron.ResearcherB || len(state.Boundaries) != 2 {
		return resident.Request{}, conflict
	}
	ack := state.Boundaries[1]
	decision := ack.Decision
	if ack.Kind != "admission" || ack.After == nil || ack.Before.Count < 0 ||
		ack.After.Count <= ack.Before.Count || ack.After.Count > len(history) ||
		decision == nil || !decision.Accepted || decision.RequestID != state.Config.AdmissionID ||
		decision.AdmissionEventID == "" || decision.DestinationIncarnation == nil ||
		decision.DestinationIncarnation.SelfID != metron.ResearcherB ||
		decision.DestinationIncarnation.IncarnationID == "" || decision.MindEpochID == nil || *decision.MindEpochID == "" {
		return resident.Request{}, conflict
	}

	// An Ark names the incoming standing, not the one the world admitted.
	// Use the acknowledged destination only when it matches the verified deed.
	want, err := spec.CanonicalDigest(decision)
	if err != nil {
		return resident.Request{}, conflict
	}
	for _, deed := range history[ack.Before.Count:ack.After.Count] {
		event := deed.Event
		if event.EventID != decision.AdmissionEventID {
			continue
		}
		var payload struct {
			RequestID string                 `json:"request_id"`
			Decision  spec.AdmissionDecision `json:"decision"`
		}
		if event.Type != "granted" || event.Origin != spec.OriginBoundary ||
			event.RunID != view.RunID || event.AionContentHash != view.Scripture ||
			json.Unmarshal(event.Payload, &payload) != nil || payload.RequestID != decision.RequestID {
			return resident.Request{}, conflict
		}
		got, err := spec.CanonicalDigest(payload.Decision)
		if err != nil || got != want {
			return resident.Request{}, conflict
		}
		return resident.Request{
			SelfID: metron.ResearcherB, IncarnationID: decision.DestinationIncarnation.IncarnationID,
			MindEpochID: *decision.MindEpochID,
		}, nil
	}
	return resident.Request{}, conflict
}
