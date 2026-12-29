package reservoirwork

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	noteComponent              spec.ComponentID = "note"
	notePath                                    = "subject.note"
	verbReportNote             spec.VerbID      = "report-note"
	lawReportNote              spec.LawID       = "law.report-note"
	reportNoteImplementation                    = "residentnote/report-note-v1"
	noteIdentityImplementation                  = "residentnote/note-identity-v1"
	contentMaxBytes                             = 128
	lawContentCap                               = 1024
)

// reportNote is the callable behind law.report-note. The declaration carries
// the effect source, so this callable answers no implementation-valued path;
// it only rechecks the resident's target and bounded content before the
// executor resolves intent.content.
func reportNote(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	if len(invocation.Prayer.Targets) != 0 {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "report-note target")
	}
	var payload struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(invocation.Prayer.Payload, &payload); err != nil {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "report-note content")
	}
	content := payload.Content
	if content == "" || !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0 || len(content) > lawContentCap {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialInvariantViolation, "report-note content")
	}
	return genesis.LawImplementationResult{Values: map[string]any{}}, nil
}

func noteIdentity(invocation genesis.ObservationInvocation) (any, error) {
	return invocation.Value, nil
}

func reportNoteVerb() spec.VerbDeclaration {
	return spec.VerbDeclaration{
		VerbID: verbReportNote, TargetKind: "none",
		Origins: []spec.IntentOrigin{spec.OriginResidentWill},
		Arguments: []spec.ArgumentDeclaration{
			{Name: "content", Kind: spec.ValueString, Required: true},
		},
		GoverningLaw: lawReportNote, Capability: "act.report-note", TemporalMode: "instant",
	}
}

func reportNoteLaw() spec.LawDeclaration {
	return spec.LawDeclaration{
		LawID: lawReportNote, Version: "0.1.0", Implementation: reportNoteImplementation,
		Governs: []spec.VerbID{verbReportNote},
		Reads:   []string{notePath}, Writes: []string{notePath},
		Precondition: spec.Clause{Op: "exists", Path: notePath},
		Effects: []spec.Effect{{
			Op: "set", Path: notePath, Value: json.RawMessage(`{"from":"intent.content"}`),
		}},
		Invariants: []spec.Clause{{Op: "exists", Path: notePath}},
	}
}
