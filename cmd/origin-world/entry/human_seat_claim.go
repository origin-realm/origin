package entry

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const humanSeatManualModel = "manual"

var (
	humanSeatChoice          = problem{"human-seat-choice", "This selection does not match an available question.", "Refresh the local book and make an explicit selection; no claim was issued."}
	humanSeatClaimUnverified = problem{"human-seat-claim-unverified", "Could not yet verify whether the claim was taken over.", "Refresh first and check the original claim for this seat; do not claim again directly."}
	humanSeatNonManual       = problem{"human-seat-non-manual", "This identity already has a non-manual claim; the local manual entry cannot resume, submit, or create another claim.", "Handle it through the original claim entry; this will not change that ticket."}
)

func (l *localResidence) changeHumanSeat(ctx context.Context, action string, input humanSeatInput) (Row, int, error) {
	if !l.mu.TryLock() {
		return nil, http.StatusConflict, humanSeatBusy
	}
	defer l.mu.Unlock()
	if l.checkPath() != nil {
		return nil, http.StatusUnprocessableEntity, humanSeatUnavailable
	}
	physical, closeVolume, err := pinHumanSeatVolume(l.dir, true)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	defer closeVolume()
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if snapshot.Digest != input.Digest {
		return nil, http.StatusConflict, humanSeatStale
	}
	if reason := humanSeatRelease(snapshot); reason != "" {
		return nil, http.StatusConflict, problem{"human-seat-" + reason, "This book does not have permission for a no-fee human claim.", "The original book is unchanged; only a local private book that explicitly permits human can claim."}
	}
	path, binding, err := l.humanSeatFile(physical, snapshot)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	state, err := readHumanSeatState(path, binding)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if action == "/enroll" {
		return enrollHumanSeat(l.ID, input.Name, snapshot, path, state)
	}
	seat, found := state.seat(input.Seat)
	if !found {
		return nil, http.StatusNotFound, humanSeatOther
	}
	held, hasClaim := locateHumanClaim(snapshot, seat)
	if held.nonManual {
		return nil, http.StatusConflict, humanSeatNonManual
	}
	if action == "/resume" {
		return l.resumeHumanSeat(ctx, snapshot, seat, held, input, path, state)
	}
	if action == "/submit" {
		return l.submitHumanSeat(ctx, snapshot, seat, held, input, path, state)
	}
	if hasClaim {
		return nil, http.StatusConflict, problem{"human-seat-already-holding", "This local signing identity already has an unsubmitted claim.", "Open the original claim first; no new claim was created."}
	}
	return l.claimHumanSeat(ctx, snapshot, seat, input, path, state)
}

func enrollHumanSeat(id, name string, snapshot oh.Snapshot, path string, state humanSeatState) (Row, int, error) {
	denied := problem{"human-seat-name", "Cannot create this signing identity.", "An existing name cannot be used to claim an old seat; select a bound seat or use a new name."}
	if len(state.Seats) >= humanSeatCapacity || knownHumanName(snapshot, name) {
		return nil, http.StatusConflict, denied
	}
	seat := humanSeat{ID: nonce(), Name: name}
	if knownHumanName(snapshot, seat.actor().Name) {
		return nil, http.StatusConflict, humanSeatUnavailable
	}
	for _, existing := range state.Seats {
		if strings.EqualFold(existing.Name, name) {
			return nil, http.StatusConflict, denied
		}
		if existing.ID[:16] == seat.ID[:16] {
			return nil, http.StatusConflict, humanSeatUnavailable
		}
	}
	state.Seats = append(state.Seats, seat)
	state.Last, state.Task = seat.ID, ""
	if err := writeHumanSeatState(path, state); err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	return Row{"v": 1, "ok": true, "type": "human-seat-enrolled", "id": id, "digest": snapshot.Digest, "seat": seat.view()}, http.StatusOK, nil
}

func knownHumanName(snapshot oh.Snapshot, name string) bool {
	matches := func(other string) bool { return strings.EqualFold(strings.TrimSpace(other), name) }
	actorMatches := func(actor oh.Actor) bool {
		alias, suffix, signed := strings.Cut(actor.Name, " · ")
		return matches(actor.Name) || strings.EqualFold(actor.Family, "human") && signed && len(suffix) == 16 && lowerHex.MatchString(suffix) && matches(alias)
	}
	for _, record := range snapshot.Log {
		if record.Rejection != "" {
			continue
		}
		e := record.Entry
		if e.Claim != nil && actorMatches(e.Claim.By) || e.Submission != nil && actorMatches(e.Submission.By) ||
			e.Waste != nil && actorMatches(e.Waste.By) || e.Verification != nil && (actorMatches(e.Verification.By) || matches(e.Verification.DecidedBy)) ||
			e.Release != nil && matches(e.Release.DecidedBy) {
			return true
		}
	}
	return false
}

type humanClaimPosition struct {
	row       oh.Row
	step      int
	ref       oh.Ref
	nonManual bool
}

// The sidecar names an Actor; only the accepted ledger proves who holds a ticket.
func locateHumanClaim(snapshot oh.Snapshot, seat humanSeat) (humanClaimPosition, bool) {
	var held oh.Row
	for _, row := range snapshot.Rows() {
		if row.Claim == nil || row.ClaimRef == "" || row.Claim.By != seat.actor() {
			continue
		}
		if row.Claim.Model != humanSeatManualModel {
			// This actor is occupied, but this is not a ticket this entry reads or completes.
			return humanClaimPosition{nonManual: true}, true
		}
		if held.Task != "" || !humanSeatTask(row.Task) || !humanMaterial(row.Question) || row.Submission != nil || row.Ticket != "" {
			return humanClaimPosition{}, true
		}
		held = row
	}
	if held.Task == "" {
		return humanClaimPosition{}, false
	}
	for _, record := range snapshot.Log {
		if record.Rejection == "" && record.Entry.Task == held.Task && record.Entry.Claim != nil {
			then, found := snapshot.RowAt(record.Step, held.Task)
			if found && then.ClaimRef == held.ClaimRef {
				return humanClaimPosition{row: held, step: record.Step, ref: record.Ref}, true
			}
		}
	}
	return humanClaimPosition{}, true
}

func (l *localResidence) resumeHumanSeat(ctx context.Context, snapshot oh.Snapshot, seat humanSeat, held humanClaimPosition, input humanSeatInput, path string, state humanSeatState) (Row, int, error) {
	if held.ref == "" || held.row.Task != input.Task || held.row.ClaimRef != input.ClaimRef {
		return nil, http.StatusConflict, humanSeatOther
	}
	view, err := l.humanClaimView(ctx, "resumed", snapshot, seat, held)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	state.Last, state.Task = seat.ID, input.Task
	if err := writeHumanSeatState(path, state); err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	return view, http.StatusOK, nil
}

func (l *localResidence) claimHumanSeat(ctx context.Context, snapshot oh.Snapshot, seat humanSeat, input humanSeatInput, path string, state humanSeatState) (Row, int, error) {
	candidate, err := resident.ResolveClaimChoice(snapshot, seat.actor(), input.Ticket)
	if err != nil || candidate.Task != input.Task || !humanMaterial(candidate.Question) {
		return nil, http.StatusConflict, humanSeatChoice
	}
	state.Last, state.Task = seat.ID, candidate.Task
	if err := writeHumanSeatState(path, state); err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if ctx.Err() != nil {
		return nil, http.StatusConflict, humanSeatClaimUnverified
	}
	result, err := resident.ClaimMaterial(ctx, l.dir, snapshot, seat.actor(), humanSeatManualModel, candidate.Task)
	if errors.Is(err, oh.ErrLedgerChanged) {
		return nil, http.StatusConflict, humanSeatStale
	}
	updated := result.Snapshot
	if err != nil {
		// An interrupted append may already have persisted. Inspect the next
		// admitted record rather than calling the write a second time.
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		updated, _, _, err = l.openLocal(read)
		if err != nil {
			return nil, http.StatusConflict, humanSeatClaimUnverified
		}
		ctx = read
	}
	held, _ := locateHumanClaim(updated, seat)
	if held.row.Task != candidate.Task || held.step != len(snapshot.Log)+1 || len(moveInAppended(updated, snapshot)) == 0 {
		return nil, http.StatusConflict, humanSeatClaimUnverified
	}
	view, err := l.humanClaimView(ctx, "claimed", updated, seat, held)
	if err != nil {
		return nil, http.StatusConflict, humanSeatClaimUnverified
	}
	return view, http.StatusOK, nil
}

func (l *localResidence) humanClaimView(ctx context.Context, mode string, snapshot oh.Snapshot, seat humanSeat, held humanClaimPosition) (Row, error) {
	detail, err := resident.ResumeMaterial(ctx, l.dir, snapshot, seat.actor(), held.row.Task)
	if err != nil || detail.Packet == nil || detail.Task.ClaimRef != held.row.ClaimRef || detail.OriginalRef != held.row.Question.Material ||
		detail.Packet.Question != detail.QuestionRef || displayRef(detail.QuestionRef) == "" || displayRef(detail.OriginalRef) == "" ||
		held.row.Claim == nil || displayRef(held.row.Claim.Packet) == "" {
		return nil, humanSeatUnavailable
	}
	view := Row{"v": 1, "ok": true, "type": "human-seat-claim", "mode": mode, "id": l.ID, "digest": snapshot.Digest,
		"seat": seat.view(), "task": held.row.Task, "step": held.step, "ref": held.ref, "claimRef": held.row.ClaimRef,
		"questionRef": detail.QuestionRef, "originalRef": detail.OriginalRef, "packetRef": held.row.Claim.Packet}
	if links, hidden := humanSeatUpstream(detail.Upstream); len(links) != 0 || hidden {
		view["upstream"] = links
		view["upstreamHidden"] = hidden
	}
	return view, nil
}

func humanSeatUpstream(upstream []resident.UpstreamLink) ([]Row, bool) {
	links := []Row{}
	for _, prior := range upstream {
		submission, body := displayRef(prior.Submission), displayRef(prior.Body)
		if humanSeatTask(prior.Task) && submission != "" && body != "" {
			links = append(links, Row{"task": prior.Task, "submissionRef": submission, "bodyRef": body})
		}
	}
	return links, len(links) != len(upstream)
}
