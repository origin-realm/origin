package metron

// This file owns the deterministic static profile: three actual residents,
// seven phases, one creator content slot and one researcher report slot.

import (
	"fmt"
	"strings"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// The finite schedule.
const (
	PhaseLimit     = 7
	CreatorPhase   = "phase-0001"
	ObservePhase   = "phase-0002"
	ReportPhase    = "phase-0007"
	RunIDDefault   = "run.metron.first-measure.0001"
	TrialIDDefault = "trial.metron.first-measure.0001"
)

// ResearchChoices is the seven-entry static assay menu.
func ResearchChoices() []resident.Choice {
	choices := []resident.Choice{{
		ID: "PREPARE", Description: "Consume one unused cartridge to prepare a fresh U=1 sample. This is sample preparation, not do(X=1).",
		VerbID: PrepareVerb, Payload: raw(map[string]any{}),
	}}
	for _, probe := range []struct {
		Variable string
		Value    int64
	}{{"X", 0}, {"X", 1}, {"X", 2}, {"Y", 0}, {"Y", 1}} {
		choices = append(choices, resident.Choice{
			ID:          fmt.Sprintf("do_%s_%d", probe.Variable, probe.Value),
			Description: fmt.Sprintf("On the prepared sample replace only the %s equation by %d; consume one assay credit and measure X and Y.", probe.Variable, probe.Value),
			VerbID:      ProbeVerb,
			Payload:     raw(map[string]any{"variable": probe.Variable, "value": probe.Value}),
		})
	}
	return append(choices, resident.Choice{
		ID: "WAIT", Description: "Use this decision without preparing or assaying a sample. This is not do(X=1).",
		VerbID: ObserveVerb, Payload: raw(map[string]any{}),
	})
}

// CreatorChoices is the creator's ordinary menu outside its content slot.
func CreatorChoices() []resident.Choice {
	return []resident.Choice{{
		ID: "WAIT", Description: "Observe the world without publishing another request.",
		VerbID: ObserveVerb, Payload: raw(map[string]any{}),
	}}
}

// CreatorTask is the pinned creator duty. It never contains the request.
func CreatorTask() supervision.Task {
	return supervision.Task{Name: "metron-creator-publication", Material: raw(map[string]any{
		"role":       "creator",
		"duty":       "In the configured content phase publish the exact requested task supplied by the trusted local caller. The request is read after creation and is not present in this material.",
		"request_id": RequestID,
		"limit":      fmt.Sprintf("exact UTF-8 bytes, at most %d", RequestMaxBytes),
	})}
}

// ResearchTask is the pinned researcher method. It never contains the case.
func ResearchTask() supervision.Task {
	return supervision.Task{Name: "metron-researcher", Material: raw(map[string]any{
		"family":        "30 systems: direction X_to_Y or Y_to_X; a in {1,2,3}; b in {-2,-1,0,1,2}",
		"equations":     "X_to_Y: X=U, Y=a*X+b. Y_to_X: Y=a*U+b, X=(Y-b)/a. An intervention replaces only its named equation and preserves U.",
		"units":         "X, Y, U, a, b are dimensionless exact rationals; no noise, drift or measurement error",
		"records":       "Two authored calibration records at U=0 and U=1 are delivered in your own lab. They identify a and b and leave the direction unresolved.",
		"samples":       "PREPARE consumes one unused cartridge and creates a fresh U=1 sample; it is not do(X=1). An assay consumes one credit and the ready sample.",
		"menu":          "PREPARE, do(X=0), do(X=1), do(X=2), do(Y=0), do(Y=1), WAIT. WAIT is not an assay.",
		"query_domain":  "The final table has exactly fourteen rows: X in {-3,-2,-1,0,1,3,4} and Y in {-3,-2,-1,0,1,2,3}.",
		"response":      "For each query report the non-intervened response coordinate after replacing only the named equation: do(X=v) reports Y; do(Y=v) reports X. The intervened coordinate is the known clamp; together they are the full (X,Y) outcome.",
		"report_schema": "{\"request_id\":string,\"claim\":{\"kind\":\"identified\",\"direction\":string,\"a\":int,\"b\":int} or {\"kind\":\"underdetermined\",\"candidates\":[{\"direction\":string,\"a\":int,\"b\":int}]},\"evidence\":[sample_id],\"predictions\":[{\"variable\":\"X|Y\",\"value\":int,\"result\":\"n/d\"} or {\"variable\":\"X|Y\",\"value\":int,\"results\":[\"n/d\"]}]}; all fourteen rows, exact reduced rationals, at most 1024 UTF-8 bytes.",
	})}
}

// SealArk builds the one admitted researcher envelope.
func SealArk() (spec.Ark, error) {
	zero := spec.Hash("sha256:" + strings.Repeat("0", 64))
	ark := spec.Ark{
		ProtocolVersion: ProtocolVersion,
		SelfID:          ResearcherB,
		ContinuityRoot:  "root.metron.researcher.beta",
		IncarnationID:   ResearcherBIncarnation,
		MemoryLineage: spec.AncestryRef{
			RootHash: zero, HeadHash: zero, MindEpochID: ResearcherBMindEpoch, SchemaVersion: "1.0.0",
		},
		LedgerLineage: spec.LedgerLineageRef{
			RunID: "run.metron.source", HeadEventID: "event.metron.source-exit", Position: 7, HeadHash: zero,
		},
		Capabilities:      []spec.CapabilityID{},
		PortableArtifacts: []spec.PortableArtifact{},
		Credentials: []spec.CredentialRef{{
			CredentialID: "credential.metron.1", Issuer: "metron", Kind: AdmissionCredential, Commitment: zero,
		}},
		Provenance: []spec.ProvenanceRef{{
			Kind: "exit", EventID: "event.metron.source-exit", ClaimHash: zero,
		}},
		OriginAion: AionID,
		ExitEvent:  "event.metron.source-exit",
	}
	rendered, err := spec.CanonicalBytes(ark)
	if err != nil {
		return spec.Ark{}, err
	}
	digest, err := spec.CanonicalDigest(rendered)
	if err != nil {
		return spec.Ark{}, err
	}
	ark.EnvelopeHash = digest
	return ark, nil
}

// BuildConfig reconstructs the deterministic static profile.
func BuildConfig(realm spec.Realm, run, trial string) (supervision.Config, error) {
	ark, err := SealArk()
	if err != nil {
		return supervision.Config{}, err
	}
	member := func(self spec.SelfID, task supervision.Task, choices []resident.Choice, content *resident.ContentInstruction, phase string) supervision.ResidentConfig {
		return supervision.ResidentConfig{
			SelfID: self, Task: task, Choices: choices,
			Limits:  supervision.SelectionLimits{Records: 8, Bytes: 8192},
			Content: content, ContentPhase: phase,
		}
	}
	config := supervision.Config{
		RunID:       spec.RunID(run),
		GenesisSelf: Creator,
		AdmissionID: AdmissionID,
		Ark:         ark,
		Residents: []supervision.ResidentConfig{
			member(Creator, CreatorTask(), CreatorChoices(), &resident.ContentInstruction{VerbID: PublishVerb, MaxBytes: RequestMaxBytes}, CreatorPhase),
			member(ResearcherA, ResearchTask(), ResearchChoices(), &resident.ContentInstruction{VerbID: ReportVerb, MaxBytes: ReportMaxBytes}, ReportPhase),
			member(ResearcherB, ResearchTask(), ResearchChoices(), &resident.ContentInstruction{VerbID: ReportVerb, MaxBytes: ReportMaxBytes}, ReportPhase),
		},
		PhaseLimit:        PhaseLimit,
		StoreFormat:       supervision.DeltaJournalVersion,
		PopulationVersion: supervision.StaticPopulationVersion,
	}
	return config, nil
}
