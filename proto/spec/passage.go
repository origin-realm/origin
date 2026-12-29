package spec

import (
	"errors"
	"fmt"
)

// PortableArtifact is content admitted independently from its former body.
type PortableArtifact struct {
	ArtifactID ArtifactID `json:"artifact_id"`
	Kind       string     `json:"kind"`
	StateHash  Hash       `json:"state_hash"`
	Provenance []EventID  `json:"provenance"`
}

// Sanctify keeps an artifact from floating without content or cause.
func (a PortableArtifact) Sanctify() error {
	if a.ArtifactID == "" || a.Kind == "" {
		return errors.New("portable artifact lacks identity or kind")
	}
	if err := sanctifyHash("artifact state", a.StateHash); err != nil {
		return err
	}
	return sanctifyUnique("artifact provenance", a.Provenance)
}

// CredentialRef carries external authority without redefining the Self.
type CredentialRef struct {
	CredentialID string `json:"credential_id"`
	Issuer       string `json:"issuer"`
	Kind         string `json:"kind"`
	Commitment   Hash   `json:"commitment"`
}

// Sanctify rejects a credential that commits to nothing.
func (c CredentialRef) Sanctify() error {
	if c.CredentialID == "" || c.Issuer == "" || c.Kind == "" {
		return errors.New("credential lacks identity, issuer, or kind")
	}
	return sanctifyHash("credential commitment", c.Commitment)
}

// ProvenanceRef proves one exported claim without merging a source ledger.
type ProvenanceRef struct {
	Kind      string  `json:"kind"`
	EventID   EventID `json:"event_id"`
	ClaimHash Hash    `json:"claim_hash"`
}

// Sanctify rejects provenance that names no event or claim.
func (p ProvenanceRef) Sanctify() error {
	if p.Kind == "" || p.EventID == "" {
		return errors.New("provenance lacks kind or event")
	}
	return sanctifyHash("provenance claim", p.ClaimHash)
}

// Ark carries continuity through a passage, never a source body.
type Ark struct {
	ProtocolVersion   string             `json:"protocol_version"`
	SelfID            SelfID             `json:"self_id"`
	ContinuityRoot    ContinuityRoot     `json:"continuity_root"`
	IncarnationID     IncarnationID      `json:"incarnation_id"`
	MemoryLineage     AncestryRef        `json:"memory_lineage"`
	LedgerLineage     LedgerLineageRef   `json:"ledger_lineage"`
	Capabilities      []CapabilityID     `json:"capabilities"`
	PortableArtifacts []PortableArtifact `json:"portable_artifacts"`
	Credentials       []CredentialRef    `json:"credentials"`
	Provenance        []ProvenanceRef    `json:"provenance"`
	OriginAion        RealmID            `json:"origin_aion"`
	ExitEvent         EventID            `json:"exit_event"`
	EnvelopeHash      Hash               `json:"envelope_hash"`
}

// Sanctify rejects passage without source lineage and terminal cause. The
// envelope names the protocol of the aion that sealed it, so the closed set
// is judged here by the same authority the loader uses.
func (e Ark) Sanctify() error {
	if err := SanctifyProtocolVersion(e.ProtocolVersion); err != nil {
		return fmt.Errorf("transit envelope %w", err)
	}
	if e.SelfID == "" || e.ContinuityRoot == "" || e.IncarnationID == "" || e.OriginAion == "" || e.ExitEvent == "" {
		return errors.New("transit envelope lacks protocol, identity, origin, or exit")
	}
	if err := e.MemoryLineage.Sanctify(); err != nil {
		return err
	}
	if err := e.LedgerLineage.Sanctify(); err != nil {
		return err
	}
	if err := sanctifyHash("envelope hash", e.EnvelopeHash); err != nil {
		return err
	}
	if err := sanctifyUnique("transit capability", e.Capabilities); err != nil {
		return err
	}
	artifacts := make([]ArtifactID, 0, len(e.PortableArtifacts))
	for _, artifact := range e.PortableArtifacts {
		if err := artifact.Sanctify(); err != nil {
			return err
		}
		artifacts = append(artifacts, artifact.ArtifactID)
	}
	if err := sanctifyUnique("portable artifact", artifacts); err != nil {
		return err
	}
	credentials := make([]string, 0, len(e.Credentials))
	for _, credential := range e.Credentials {
		if err := credential.Sanctify(); err != nil {
			return err
		}
		credentials = append(credentials, credential.CredentialID)
	}
	if err := sanctifyUnique("transit credential", credentials); err != nil {
		return err
	}
	claims := make([]string, 0, len(e.Provenance))
	for _, provenance := range e.Provenance {
		if err := provenance.Sanctify(); err != nil {
			return err
		}
		claims = append(claims, string(provenance.EventID)+":"+provenance.Kind)
	}
	return sanctifyUnique("transit provenance claim", claims)
}

// MemoryAdmissionMode adjudicates access without rewriting source remembrance.
type MemoryAdmissionMode string

const (
	MemoryAdmit  MemoryAdmissionMode = "admit"
	MemorySeal   MemoryAdmissionMode = "seal"
	MemoryReject MemoryAdmissionMode = "reject"
)

// Sanctify rejects a hidden memory mode.
func (m MemoryAdmissionMode) Sanctify() error {
	switch m {
	case MemoryAdmit, MemorySeal, MemoryReject:
		return nil
	default:
		return fmt.Errorf("unknown memory admission mode %q", m)
	}
}

// ArtifactAdmissionEdict filters portable state by explicit kind.
type ArtifactAdmissionEdict struct {
	Mode         string   `json:"mode"`
	AllowedKinds []string `json:"allowed_kinds"`
}

// Sanctify keeps an artifact policy from being self-contradictory.
func (p ArtifactAdmissionEdict) Sanctify() error {
	switch p.Mode {
	case "none":
		if len(p.AllowedKinds) != 0 {
			return errors.New("artifact mode none cannot allow kinds")
		}
	case "allow-list":
		if len(p.AllowedKinds) == 0 {
			return errors.New("artifact allow-list is empty")
		}
	default:
		return fmt.Errorf("unknown artifact policy mode %q", p.Mode)
	}
	return sanctifyUnique("admitted artifact kind", p.AllowedKinds)
}

// AdmissionEdict determines a destination incarnation from an envelope.
type AdmissionEdict struct {
	PolicyID              string                 `json:"policy_id"`
	AllowedOriginAions    []RealmID              `json:"allowed_origin_aions"`
	MemoryMode            MemoryAdmissionMode    `json:"memory_mode"`
	AllowedCapabilities   []CapabilityID         `json:"allowed_capabilities"`
	ArtifactPolicy        ArtifactAdmissionEdict `json:"artifact_policy"`
	CredentialKinds       []string               `json:"credential_kinds"`
	DestinationArchetype  ArchetypeID            `json:"destination_archetype"`
	DestinationProfile    ProfileID              `json:"destination_profile"`
	EntranceAnchor        LocationID             `json:"entrance_anchor"`
	CreateLocalBody       bool                   `json:"create_local_body"`
	RequireExclusiveLease bool                   `json:"require_exclusive_lease"`
}

// Sanctify rejects admission that would import a body or duplicate a branch.
func (p AdmissionEdict) Sanctify() error {
	if p.PolicyID == "" || p.DestinationArchetype == "" || p.DestinationProfile == "" || p.EntranceAnchor == "" {
		return errors.New("admission policy lacks identity, embodiment, or entrance")
	}
	switch p.MemoryMode {
	case MemoryAdmit, MemorySeal, MemoryReject:
	default:
		return fmt.Errorf("unknown memory admission mode %q", p.MemoryMode)
	}
	if !p.CreateLocalBody || !p.RequireExclusiveLease {
		return errors.New("v0.1 admission requires a local body and exclusive lease")
	}
	if err := sanctifyUnique("allowed origin aion", p.AllowedOriginAions); err != nil {
		return err
	}
	if err := sanctifyUnique("allowed capability", p.AllowedCapabilities); err != nil {
		return err
	}
	if err := p.ArtifactPolicy.Sanctify(); err != nil {
		return err
	}
	return sanctifyUnique("admitted credential kind", p.CredentialKinds)
}

// ExportEdict controls what an aion may place into a transit envelope.
type ExportEdict struct {
	MemoryMode          string         `json:"memory_mode"`
	AllowedArtifacts    []ArtifactID   `json:"allowed_artifacts"`
	AllowedCapabilities []CapabilityID `json:"allowed_capabilities"`
	LedgerMode          string         `json:"ledger_mode"`
	BodyMode            string         `json:"body_mode"`
}

// Sanctify keeps body and raw ledger state inside their aion.
func (p ExportEdict) Sanctify() error {
	switch p.MemoryMode {
	case "encoded-experience", "none":
	default:
		return fmt.Errorf("unknown export memory mode %q", p.MemoryMode)
	}
	if p.LedgerMode != "lineage-attestation" || p.BodyMode != "remain-in-aion" {
		return errors.New("v0.1 exports lineage attestations and never source bodies")
	}
	if err := sanctifyUnique("export artifact", p.AllowedArtifacts); err != nil {
		return err
	}
	return sanctifyUnique("export capability", p.AllowedCapabilities)
}

// AdmissionDecision is the only lawful mapping from transit to local body.
type AdmissionDecision struct {
	RequestID              string            `json:"request_id"`
	Accepted               bool              `json:"accepted"`
	Reason                 string            `json:"reason"`
	AdmissionEventID       EventID           `json:"admission_event_id"`
	DestinationIncarnation *Incarnation      `json:"destination_incarnation,omitempty"`
	Lease                  *IncarnationLease `json:"lease,omitempty"`
	MindEpochID            *MindEpochID      `json:"mind_epoch_id,omitempty"`
	ImportedMemorySealed   bool              `json:"imported_memory_sealed"`
}

// Sanctify keeps an acceptance complete and a rejection honest.
func (d AdmissionDecision) Sanctify() error {
	if d.RequestID == "" {
		return errors.New("admission decision lacks request identity")
	}
	if d.Accepted {
		if d.AdmissionEventID == "" || d.DestinationIncarnation == nil || d.Lease == nil || d.MindEpochID == nil {
			return errors.New("accepted admission lacks event, incarnation, lease, or epoch")
		}
		if d.Reason != "" {
			return errors.New("accepted admission carries a refusal reason")
		}
		if err := d.DestinationIncarnation.Sanctify(); err != nil {
			return err
		}
		return d.Lease.Sanctify()
	}
	if d.Reason == "" {
		return errors.New("refused admission lacks a reason")
	}
	if d.DestinationIncarnation != nil || d.Lease != nil || d.MindEpochID != nil || d.ImportedMemorySealed {
		return errors.New("refused admission carries destination state")
	}
	return nil
}

// Warrant is a wire shape only; v0.1 grants no network trust by itself.
type Warrant struct {
	TokenID            string         `json:"token_id"`
	Issuer             string         `json:"issuer"`
	Subject            SelfID         `json:"subject"`
	Audience           string         `json:"audience"`
	Grants             []CapabilityID `json:"grants"`
	NotBefore          LedgerPosition `json:"not_before"`
	ExpiresAt          LedgerPosition `json:"expires_at"`
	ParentTokenID      string         `json:"parent_token_id,omitempty"`
	Nonce              string         `json:"nonce"`
	SignatureAlgorithm string         `json:"signature_algorithm"`
	Signature          string         `json:"signature"`
}

// Sanctify keeps a warrant bounded in time and scope even before any
// signature is verified.
func (w Warrant) Sanctify() error {
	if w.TokenID == "" || w.Issuer == "" || w.Subject == "" || w.Audience == "" {
		return errors.New("warrant lacks token, issuer, subject, or audience")
	}
	if w.NotBefore > w.ExpiresAt {
		return errors.New("warrant expires before it begins")
	}
	return sanctifyUnique("warrant grant", w.Grants)
}
