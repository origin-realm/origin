package resident

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

var (
	errReturnedDraftClaim   = errors.New("Use the current claim ticket, seat name, and family for the same native question. The original, claim packet, and actual prerequisite tickets must all be verifiable")
	errReturnedDraftMissing = errors.New("No verifiable draft from the immediately preceding claimant was returned; earlier drafts are not searched")
)

// HasReturnedDraft shows only eligibility to try an explicit read. It does
// not expose contents or claim to have recomputed the failure.
func (a Archive) HasReturnedDraft(ctx context.Context, s oh.Snapshot, task string, claim oh.Ref, by oh.Actor) bool {
	previous := precedingDraftReturn(s, task, claim)
	if previous.Entry.Waste == nil || !IsReturnedDraftReason(previous.Entry.Waste.Reason) {
		return false
	}
	_, err := a.ReturnedDraft(ctx, s, task, claim, by)
	return err == nil
}

// ReturnedDraft verifies the direct predecessor without changing the volume.
// CLI callers must recompute and compare the native failure before display.
// An oversized result also needs fresh, typed confirmation of InputBytesLimit.
func (a Archive) ReturnedDraft(ctx context.Context, s oh.Snapshot, task string, claim oh.Ref, by oh.Actor) (DraftHandoff, error) {
	current, err := a.draftClaimAt(ctx, s, len(s.Log), task, claim, by)
	if err != nil {
		return DraftHandoff{}, err
	}
	previous := precedingDraftReturn(s, task, claim)
	draft, _, err := a.draftAtReturn(ctx, s, previous)
	if err != nil || draft.ClaimRef == claim || draft.QuestionRef != current.QuestionRef ||
		draft.OriginalRef != current.OriginalRef || draft.Checker != current.Task.Question.MaterialChecker ||
		!slices.Equal(draft.Upstream, current.Packet.Upstream) {
		return DraftHandoff{}, errReturnedDraftMissing
	}
	return draft, nil
}

// ReturnedDraftRefAt lists one validated archival attachment for custody
// export. It never grants draft read access to a resident or returns its body.
// Ordinary returns have no attachment. Damage only affects this lookup.
func (a Archive) ReturnedDraftRefAt(ctx context.Context, s oh.Snapshot, wasteStep int) (oh.Ref, error) {
	if wasteStep < 1 || wasteStep > len(s.Log) {
		return "", errReturnedDraftMissing
	}
	record := s.Log[wasteStep-1]
	if record.Rejection != "" || record.Entry.Waste == nil || !IsReturnedDraftReason(record.Entry.Waste.Reason) {
		return "", nil
	}
	_, ref, err := a.draftAtReturn(ctx, s, record)
	return ref, err
}

func (a Archive) draftAtReturn(ctx context.Context, s oh.Snapshot, record oh.Record) (DraftHandoff, oh.Ref, error) {
	waste := record.Entry.Waste
	if record.Rejection != "" || waste == nil || waste.Claim == "" ||
		waste.Submission != "" || waste.Scope != "" || waste.At != "" {
		return DraftHandoff{}, "", errReturnedDraftMissing
	}
	suffix, found := strings.CutPrefix(waste.Reason, returnedDraftMarker)
	ref := oh.Ref(suffix)
	if !found || !rules.ValidRef(ref) {
		return DraftHandoff{}, "", errReturnedDraftMissing
	}
	task := record.Entry.Task
	after, ok := s.RowAt(record.Step, task)
	if !ok || after.Status != oh.Blocked || after.Claim != nil || after.Because != waste.Reason {
		return DraftHandoff{}, "", errReturnedDraftMissing
	}
	old, err := a.draftClaimAt(ctx, s, record.Step-1, task, waste.Claim, waste.By)
	if err != nil {
		return DraftHandoff{}, "", errReturnedDraftMissing
	}
	raw, err := a.Raw(ctx, ref)
	var draft DraftHandoff
	if err != nil || json.Unmarshal(raw, &draft) != nil {
		return DraftHandoff{}, "", errReturnedDraftMissing
	}
	// Accept only this writer's canonical object. This also rejects extra
	// keys, duplicates, alternate shapes, and malformed UTF-8 strings.
	canonical, err := json.Marshal(draft)
	if err != nil || !bytes.Equal(raw, canonical) || draft.Kind != returnedDraftKind ||
		draft.Status != returnedDraftStatus || draft.Meaning != returnedDraftMeaning ||
		draft.Task != task || draft.Author != waste.By || draft.ClaimRef != waste.Claim ||
		draft.BeforeDigest != s.PrefixDigest(record.Step-1) ||
		draft.QuestionRef != old.QuestionRef || draft.OriginalRef != old.OriginalRef ||
		draft.PacketRef != old.Task.Claim.Packet || draft.Checker != old.Task.Question.MaterialChecker ||
		!slices.Equal(draft.Upstream, old.Packet.Upstream) || draft.BodySha256 != oh.BytesDigest([]byte(draft.Body)) ||
		draft.InputBytesLimit != (len(draft.Body) > maxReturnedDraftBody) ||
		CheckReturnedDraftInput([]byte(draft.Body), draft.Note) != nil || !validReturnedDraftDiagnostic(draft.Diagnostic) {
		return DraftHandoff{}, "", errReturnedDraftMissing
	}
	return draft, ref, nil
}

func precedingDraftReturn(s oh.Snapshot, task string, claim oh.Ref) oh.Record {
	foundClaim := false
	for i := len(s.Log) - 1; i >= 0; i-- {
		record := s.Log[i]
		if record.Rejection != "" || record.Entry.Task != task {
			continue
		}
		if foundClaim {
			return record
		}
		if record.Entry.Claim == nil || rules.Ticket(record.Step, record.Ref) != claim {
			return oh.Record{}
		}
		foundClaim = true
	}
	return oh.Record{}
}

func (a Archive) draftClaimAt(ctx context.Context, s oh.Snapshot, step int, task string, claim oh.Ref, by oh.Actor) (Detail, error) {
	row, ok := s.RowAt(step, task)
	if !ok || s.HistoricalRefusal() != "" || s.PrefixDigest(step) == "" || !hasSeparateNativeBody(row.Question) ||
		claim == "" || row.ClaimRef != claim || row.Claim == nil || !sameReturnedClaimActor(row.Claim.By, by) {
		return Detail{}, errReturnedDraftClaim
	}
	detail, err := a.DetailAt(ctx, s, row, step)
	if err != nil || detail.Packet == nil || detail.Packet.Commit != "" || detail.Packet.Tree != "" ||
		len(detail.Packet.Upstream) != len(row.Question.Needs) {
		return Detail{}, errReturnedDraftClaim
	}
	for i, need := range row.Question.Needs {
		upstream, ok := s.RowAt(step, need)
		if !ok || upstream.Status != oh.Passed || upstream.Question.Material == "" || upstream.Submission == nil {
			return Detail{}, errReturnedDraftClaim
		}
		use := oh.Use{Task: need, Submission: upstream.Ticket, Tree: upstream.Submission.Tree,
			CheckInput: upstream.Submission.CheckInput}
		if detail.Packet.Upstream[i] != use {
			return Detail{}, errReturnedDraftClaim
		}
		if _, err := a.DetailAt(ctx, s, upstream, step); err != nil {
			return Detail{}, errReturnedDraftClaim
		}
	}
	return detail, nil
}
