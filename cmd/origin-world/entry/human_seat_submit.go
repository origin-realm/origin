package entry

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var (
	humanSeatBodySize         = problem{"human-seat-body-size", "Submission body is limited to 2 MiB.", "Provide a shorter body; nothing was submitted."}
	humanSeatBodyInvalid      = problem{"human-seat-body", "Submission must be non-empty UTF-8 text.", "Check the body; nothing was submitted."}
	humanSeatBodyPrivate      = problem{"human-seat-private", "Submission may contain local paths, commands, access credentials, or non-text content.", "Remove this content, then review it yourself."}
	humanSeatSubmitUnverified = problem{"human-seat-submit-unverified", "Could not verify that this submission was recorded as pending review.", "Check the original ticket and record from the local residence first; it will not be resubmitted automatically."}
)

func (l *localResidence) submitHumanSeat(ctx context.Context, snapshot oh.Snapshot, seat humanSeat, held humanClaimPosition, input humanSeatInput, path string, state humanSeatState) (Row, int, error) {
	if held.ref == "" || held.row.Task != input.Task || held.row.ClaimRef != input.ClaimRef {
		return nil, http.StatusConflict, humanSeatOther
	}
	if len(input.Body) > base64.StdEncoding.EncodedLen(humanSeatMaxBody) {
		return nil, http.StatusRequestEntityTooLarge, humanSeatBodySize
	}
	body, err := base64.StdEncoding.Strict().DecodeString(input.Body)
	if err != nil || !utf8.Valid(body) || strings.TrimSpace(string(body)) == "" {
		return nil, http.StatusBadRequest, humanSeatBodyInvalid
	}
	if len(body) > humanSeatMaxBody {
		return nil, http.StatusRequestEntityTooLarge, humanSeatBodySize
	}
	if !safeSubmissionBody(string(body)) {
		return nil, http.StatusForbidden, humanSeatBodyPrivate
	}
	state.Last, state.Task = seat.ID, input.Task
	if err := writeHumanSeatState(path, state); err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if ctx.Err() != nil {
		return nil, http.StatusConflict, humanSeatStale
	}
	return l.appendHumanSubmission(ctx, snapshot, seat, input, body)
}

func (l *localResidence) appendHumanSubmission(ctx context.Context, snapshot oh.Snapshot, seat humanSeat, input humanSeatInput, body []byte) (Row, int, error) {
	result, err := resident.SubmitMaterial(ctx, l.dir, snapshot, seat.actor(), input.Task, input.ClaimRef, body)
	updated, bodyRef := result.Snapshot, oh.BytesDigest(body)
	if err == nil && result.BodyRef != bodyRef {
		return nil, http.StatusConflict, humanSeatSubmitUnverified
	}
	if err != nil {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		updated, _, _, err = l.openLocal(read)
		if err != nil {
			return nil, http.StatusConflict, humanSeatSubmitUnverified
		}
		ctx = read
	}
	return l.confirmHumanSubmission(ctx, snapshot, updated, seat, input, bodyRef)
}

func (l *localResidence) confirmHumanSubmission(ctx context.Context, before, after oh.Snapshot, seat humanSeat, input humanSeatInput, bodyRef oh.Ref) (Row, int, error) {
	appended := moveInAppended(after, before)
	if len(appended) == 0 {
		return nil, http.StatusConflict, humanSeatSubmitUnverified
	}
	record := appended[0]
	submission := record.Entry.Submission
	current, ok := after.RowAt(len(after.Log), input.Task)
	if record.Rejection != "" || record.Entry.Task != input.Task || submission == nil || submission.By != seat.actor() || submission.Claim != input.ClaimRef ||
		!ok || current.Status != oh.Pending || current.Submission == nil || *current.Submission != *submission || displayRef(current.Ticket) == "" {
		return nil, http.StatusConflict, humanSeatSubmitUnverified
	}
	verified, _, err := l.boundSubmission(ctx, after, submissionSelection{task: input.Task, step: record.Step, recordRef: record.Ref, bodyRef: bodyRef, ordinary: true})
	if err != nil || verified.row.Status != oh.Pending || verified.row.Ticket != current.Ticket {
		return nil, http.StatusConflict, humanSeatSubmitUnverified
	}
	return Row{"v": 1, "ok": true, "type": "human-seat-submission", "state": "pending", "id": l.ID, "digest": after.Digest,
		"seat": seat.view(), "task": input.Task, "step": record.Step, "ref": record.Ref, "claimRef": input.ClaimRef,
		"submissionRef": current.Ticket, "bodyRef": bodyRef}, http.StatusOK, nil
}
