package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	returnedDraftKind          = "oh-returned-draft/v1"
	returnedDraftMarker        = returnedDraftKind + ":"
	returnedDraftStatus        = "blocked-draft"
	returnedDraftMeaning       = "A blocked draft explicitly returned by the previous claimant. It was not filed as a submission and proves nothing. The attribution is self-reported in the ledger."
	maxReturnedDraftBody       = 16 << 10
	maxReturnedDraftNote       = 512
	maxReturnedDraftDiagnostic = 2048
)

// DraftFailure is the caller's result from rerunning the pure native checker.
// InputBytesLimit means its typed result is exactly resident_limit/input_bytes;
// it must not be inferred from a rendered diagnostic.
type DraftFailure struct {
	Diagnostic      string
	InputBytesLimit bool
}

// DraftHandoff is an explicitly returned, unsubmitted and unproved draft.
type DraftHandoff struct {
	Kind            string   `json:"kind"`
	Status          string   `json:"status"`
	Meaning         string   `json:"meaning"`
	Task            string   `json:"task"`
	QuestionRef     oh.Ref   `json:"questionRef"`
	OriginalRef     oh.Ref   `json:"originalSha256"`
	ClaimRef        oh.Ref   `json:"claimRef"`
	PacketRef       oh.Ref   `json:"packetSha256"`
	BeforeDigest    string   `json:"beforeDigest"`
	Checker         string   `json:"checker"`
	Upstream        []oh.Use `json:"upstream"`
	Author          oh.Actor `json:"author"`
	Body            string   `json:"body"`
	BodySha256      oh.Ref   `json:"bodySha256"`
	Note            string   `json:"note"`
	Diagnostic      string   `json:"diagnostic"`
	InputBytesLimit bool     `json:"inputBytesLimit,omitempty"`
}

// IsReturnedDraftReason reserves this marker even if the suffix is malformed.
func IsReturnedDraftReason(reason string) bool {
	return strings.HasPrefix(strings.TrimSpace(reason), returnedDraftMarker)
}

// CheckReturnedDraftInput checks exact bytes before preview or storage.
func CheckReturnedDraftInput(body []byte, note string) error {
	if len(body) > maxMaterial {
		return errors.New("The returned draft body exceeds 2 MiB and cannot be returned in full; the original claim was retained")
	}
	text := string(body)
	if !utf8.Valid(body) || strings.TrimSpace(text) == "" {
		return errors.New("The returned draft body must be nonempty UTF-8 and unchanged")
	}
	if !validReturnedDraftText(note, maxReturnedDraftNote) {
		return errors.New("The returned draft requires a short, nonempty UTF-8 note of no more than 512 bytes")
	}
	if seatbudget.ContainsCredential(text, "") || seatbudget.ContainsCredential(note, "") {
		return errors.New("The returned draft body or note may contain credentials; nothing was archived")
	}
	return nil
}

// SaveReturnedDraft stores one attachment and verifies readback. The caller
// must compute diagnostic on these exact bytes and append against s, without
// refreshing the head. No record refers to the object if the append fails.
func (a Archive) SaveReturnedDraft(ctx context.Context, s oh.Snapshot, task string, claim oh.Ref, by oh.Actor,
	body []byte, note string, failure DraftFailure) (string, error) {
	if err := CheckReturnedDraftInput(body, note); err != nil {
		return "", err
	}
	if !validReturnedDraftDiagnostic(failure.Diagnostic) {
		return "", errors.New("The returned draft lacks the exact, bounded, credential-free native preflight failure diagnostic")
	}
	oversized := len(body) > maxReturnedDraftBody
	if oversized && !failure.InputBytesLimit {
		return "", errors.New("The returned draft exceeds 16 KiB; only a native replay that explicitly hit the input byte limit can return it in full; the original claim was retained")
	}
	step := len(s.Log)
	d, err := a.draftClaimAt(ctx, s, step, task, claim, by)
	if err != nil {
		return "", err
	}
	if s.IntakeClosedAfterClaimReturn(task) {
		return "", errors.New("Returning this claim would leave the ledger closed to further claims; the draft was not saved and the claim was not released")
	}
	draft := DraftHandoff{
		Kind: returnedDraftKind, Status: returnedDraftStatus, Meaning: returnedDraftMeaning, Task: task,
		QuestionRef: d.QuestionRef, OriginalRef: d.OriginalRef, ClaimRef: claim, PacketRef: d.Task.Claim.Packet,
		BeforeDigest: s.PrefixDigest(step), Checker: d.Task.Question.MaterialChecker, Upstream: d.Packet.Upstream,
		Author: by, Body: string(body), BodySha256: oh.BytesDigest(body), Note: note,
		Diagnostic: failure.Diagnostic, InputBytesLimit: oversized,
	}
	raw, err := json.Marshal(draft)
	if err != nil {
		return "", errors.New("Could not package the returned draft; the claim was not released")
	}
	if len(raw) > maxMaterial {
		return "", errors.New("The returned draft including its JSON envelope exceeds 2 MiB and cannot be returned in full; the original claim was retained")
	}
	ref, err := a.Put(ctx, raw)
	if err != nil {
		return "", errors.New("Could not archive the returned draft attachment; the claim was not released")
	}
	stored, err := a.Raw(ctx, ref)
	if err != nil || !bytes.Equal(stored, raw) {
		return "", errors.New("Could not read back the exact returned draft attachment; the claim was not released")
	}
	return returnedDraftMarker + string(ref), nil
}

func validReturnedDraftText(text string, limit int) bool {
	return len(text) <= limit && utf8.ValidString(text) && strings.TrimSpace(text) != ""
}

func validReturnedDraftDiagnostic(text string) bool {
	return validReturnedDraftText(text, maxReturnedDraftDiagnostic) && !seatbudget.ContainsCredential(text, "")
}
