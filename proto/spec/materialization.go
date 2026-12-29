package spec

import (
	"errors"
	"fmt"
)

// SubstanceTier separates address, commitment, and active causation.
type SubstanceTier string

const (
	TierLatent             SubstanceTier = "latent"
	TierCausallyDemandable SubstanceTier = "causally-demandable"
	TierGeneratedInert     SubstanceTier = "generated-but-inert"
	TierSimulated          SubstanceTier = "simulated"
)

// Sanctify rejects a hidden materialization tier.
func (t SubstanceTier) Sanctify() error {
	switch t {
	case TierLatent, TierCausallyDemandable, TierGeneratedInert, TierSimulated:
		return nil
	default:
		return fmt.Errorf("unknown materialization tier %q", t)
	}
}

// MayBecome enforces monotone refinement within one aion run.
func (t SubstanceTier) MayBecome(next SubstanceTier) bool {
	return (t == TierLatent && next == TierCausallyDemandable) ||
		(t == TierCausallyDemandable && next == TierGeneratedInert) ||
		(t == TierGeneratedInert && next == TierSimulated)
}

// CommitmentStatus is orthogonal to simulation tier.
type CommitmentStatus string

const (
	CommitmentSummary CommitmentStatus = "summary-committed"
	CommitmentDetail  CommitmentStatus = "detail-committed"
)

// SummaryConstraint is the truth that all future detail must imply.
type SummaryConstraint struct {
	Path    string  `json:"path"`
	Kind    string  `json:"kind"`
	Minimum *int64  `json:"minimum,omitempty"`
	Maximum *int64  `json:"maximum,omitempty"`
	Exact   *string `json:"exact,omitempty"`
}

// RegionSubstance freezes one deterministic generator and demand surface.
type RegionSubstance struct {
	RegionID         RegionID         `json:"region_id"`
	InitialTier      SubstanceTier    `json:"initial_tier"`
	CommitmentStatus CommitmentStatus `json:"commitment_status"`
	SummaryHash      Hash             `json:"summary_hash"`
	Materializer     string           `json:"materializer"`
	Version          string           `json:"version"`
	EntropyStream    StreamID         `json:"entropy_stream"`
	DemandPaths      []string         `json:"demand_paths"`
	CatchUpLaw       *LawID           `json:"catch_up_law,omitempty"`
}

// Sanctify requires latent detail to begin under a committed summary.
func (r RegionSubstance) Sanctify() error {
	if err := sanctifyName("region_id", string(r.RegionID)); err != nil {
		return err
	}
	if err := r.InitialTier.Sanctify(); err != nil {
		return err
	}
	if r.Materializer == "" || r.EntropyStream == "" || len(r.DemandPaths) == 0 {
		return errors.New("materialized region lacks generator, entropy, or demand path")
	}
	if err := sanctifyVersion("materializer version", r.Version); err != nil {
		return err
	}
	if err := sanctifyHash("region summary hash", r.SummaryHash); err != nil {
		return err
	}
	if r.InitialTier == TierLatent && r.CommitmentStatus != CommitmentSummary {
		return errors.New("latent region requires a summary commitment")
	}
	if (r.InitialTier == TierGeneratedInert || r.InitialTier == TierSimulated) && r.CommitmentStatus != CommitmentDetail {
		return errors.New("generated region requires a detail commitment")
	}
	return nil
}

// RefinementCommitment proves that detail preserves every causal summary.
type RefinementCommitment struct {
	RegionID           RegionID            `json:"region_id"`
	Invariant          string              `json:"invariant"`
	SummaryConstraints []SummaryConstraint `json:"summary_constraints"`
	Projection         string              `json:"projection"`
	ProjectionVersion  string              `json:"projection_version"`
}

// Sanctify rejects refinement that cannot be checked mechanically.
func (r RefinementCommitment) Sanctify() error {
	if r.RegionID == "" || r.Invariant != "detail-implies-summary-v1" || r.Projection == "" {
		return errors.New("refinement lacks region, invariant, or projection")
	}
	if err := sanctifyVersion("projection version", r.ProjectionVersion); err != nil {
		return err
	}
	if len(r.SummaryConstraints) == 0 {
		return errors.New("refinement has no summary constraints")
	}
	for _, constraint := range r.SummaryConstraints {
		if constraint.Path == "" {
			return errors.New("summary constraint lacks path")
		}
		switch constraint.Kind {
		case "interval":
			if constraint.Minimum == nil || constraint.Maximum == nil || *constraint.Minimum > *constraint.Maximum || constraint.Exact != nil {
				return errors.New("interval summary constraint is invalid")
			}
		case "exact":
			if constraint.Exact == nil || constraint.Minimum != nil || constraint.Maximum != nil {
				return errors.New("exact summary constraint is invalid")
			}
		default:
			return fmt.Errorf("unknown summary constraint kind %q", constraint.Kind)
		}
	}
	return nil
}

// TemporaryStateEdict keeps disposable computation outside authoritative life.
type TemporaryStateEdict struct {
	Discardable               bool `json:"discardable"`
	MayCause                  bool `json:"may_cause"`
	MayBePerceived            bool `json:"may_be_perceived"`
	MayBeExported             bool `json:"may_be_exported"`
	MayConsumeSemanticEntropy bool `json:"may_consume_semantic_entropy"`
}

// Sanctify admits temporary state only while it remains causally silent.
func (p TemporaryStateEdict) Sanctify() error {
	if !p.Discardable || p.MayCause || p.MayBePerceived || p.MayBeExported || p.MayConsumeSemanticEntropy {
		return errors.New("temporary state must be discardable and causally silent")
	}
	return nil
}

// SubstanceTransition records promotion before any new causal surface acts.
type SubstanceTransition struct {
	EventID          EventID       `json:"event_id"`
	RegionID         RegionID      `json:"region_id"`
	From             SubstanceTier `json:"from"`
	To               SubstanceTier `json:"to"`
	DemandCause      EventID       `json:"demand_cause"`
	InputCommitments []Hash        `json:"input_commitments"`
	EntropyAudits    []EventID     `json:"entropy_audits"`
	OutputHash       Hash          `json:"output_hash"`
	RefinementProof  Hash          `json:"refinement_proof"`
	At               WorldMoment   `json:"at"`
}

// Sanctify rejects implicit promotion and retroactive detail.
func (t SubstanceTransition) Sanctify() error {
	if t.EventID == "" || t.RegionID == "" || t.DemandCause == "" || !t.From.MayBecome(t.To) {
		return errors.New("materialization transition lacks cause or valid tier edge")
	}
	if len(t.InputCommitments) == 0 {
		return errors.New("materialization transition lacks input commitments")
	}
	if err := sanctifyHash("materialization output hash", t.OutputHash); err != nil {
		return err
	}
	return sanctifyHash("refinement proof", t.RefinementProof)
}
