package catchment

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// Intervention is a caller's selection for one absolute, one-based step. It
// supplies no observation, resident record, or outcome.
type Intervention struct {
	Step     int         `json:"step"`
	Resident spec.SelfID `json:"resident"`
	Choice   string      `json:"choice"`
}

// ResearchInputSource identifies the selector on the native intervention witness.
const ResearchInputSource = "exogenous-research-input"

// InterventionWitness separates the unsubmitted policy proposal from the
// research input and the law's response to the submitted proposal.
type InterventionWitness struct {
	Intervention
	Moment           spec.WorldMoment `json:"moment"`
	Source           string           `json:"source"`
	OriginalChoice   string           `json:"original_choice"`
	InputHash        spec.Hash        `json:"input_hash"`
	DeliveryEvent    spec.EventID     `json:"delivery_event"`
	ObservationHash  spec.Hash        `json:"observation_hash"`
	OriginalProposal spec.Hash        `json:"original_proposal"`
	ExternalProposal spec.Hash        `json:"external_proposal"`
	Outcome          string           `json:"outcome"`
	Reason           string           `json:"reason,omitempty"`
}

func (input Intervention) validate(config ExperimentConfig, moments int) error {
	if config.Lesson != nil {
		return errors.New("catchment: a sealed lesson experiment cannot take research input")
	}
	if input.Step < 1 || input.Step > moments {
		return fmt.Errorf("catchment: intervention step %d is outside this prefix", input.Step)
	}
	if input.Resident != KeeperSelf {
		return fmt.Errorf("catchment: %q is not the keeper for this intervention", input.Resident)
	}
	return nil
}

func (input Intervention) propose(ctx context.Context, world *kernel.Runtime, request resident.Request, original resident.Record) (*resident.Attempt, *InterventionWitness, error) {
	if original.Phase != resident.PhaseProposed || original.Proposal == nil ||
		original.ExpectedMoment != spec.WorldMoment(input.Step-1) || original.Request.SelfID != input.Resident {
		return nil, nil, errors.New("catchment: original proposal does not match the intervention step and resident")
	}
	if input.Choice == original.Answer {
		return nil, nil, errors.New("catchment: research input must differ from the original proposal")
	}
	if !slices.ContainsFunc(request.Choices, func(choice resident.Choice) bool { return choice.ID == input.Choice }) {
		return nil, nil, fmt.Errorf("catchment: research choice %q is not offered", input.Choice)
	}
	attempt, err := newPrefixAttempt(world, request, original.ExpectedMoment)
	if err != nil {
		return nil, nil, err
	}
	// The immutable input hash seals the exact request, petition, moment and
	// authorized observation. An external answer can only select an offered
	// action on that same input; it cannot replace the built-in provider's reply.
	if attempt.Snapshot().InputHash != original.InputHash {
		return nil, nil, errors.New("catchment: research input did not capture the original proposal's observation and request")
	}
	external, err := attempt.Propose(ctx, fixedSelection{source: ResearchInputSource, choice: input.Choice})
	if err != nil {
		return nil, nil, err
	}
	originalSeal, err := spec.CanonicalDigest(original.Proposal)
	if err != nil {
		return nil, nil, err
	}
	externalSeal, err := spec.CanonicalDigest(external.Record.Proposal)
	if err != nil {
		return nil, nil, err
	}
	return attempt, &InterventionWitness{
		Intervention: input, Moment: original.ExpectedMoment, Source: ResearchInputSource,
		OriginalChoice: original.Answer, InputHash: original.InputHash,
		DeliveryEvent: original.Percept.DeliveryEventID, ObservationHash: original.Percept.ObservationHash,
		OriginalProposal: originalSeal, ExternalProposal: externalSeal,
	}, nil
}

// fixedSelection presents an already supplied answer to the ordinary resident
// validator. It calls no model or policy.
type fixedSelection struct {
	source string
	choice string
}

func (selection fixedSelection) Name() string { return selection.source }

func (fixedSelection) Awaken(context.Context) error { return nil }

func (fixedSelection) Silence(context.Context) error { return nil }

func (selection fixedSelection) Commune(_ context.Context, _ *oracle.Petition) (*oracle.Revelation, error) {
	return &oracle.Revelation{Content: selection.choice}, nil
}

func (selection fixedSelection) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	return resident.StreamPolicyReply(selection.Commune(ctx, petition))
}
