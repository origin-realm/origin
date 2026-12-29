package entry

import (
	"context"
	"strings"
	"time"

	"github.com/origin-realm/origin/worldpack/oh"
)

var moveInReturnTicket = problem{
	"movein-return-ticket",
	"The selected claim has changed, or is not the current unsubmitted claim that the local resident may return.",
	"Refresh the local residence and check the question, claim, and current volume. Submitted items cannot be returned here.",
}

func moveInActor() oh.Actor { return oh.Actor{Name: moveInBy, Family: moveInFamily} }

func moveInOwns(actor oh.Actor) bool {
	return strings.EqualFold(strings.TrimSpace(actor.Name), moveInBy) &&
		strings.EqualFold(strings.TrimSpace(actor.Family), moveInFamily)
}

func moveInHeld(snapshot oh.Snapshot) (oh.Row, bool) {
	var held oh.Row
	for _, row := range snapshot.Rows() {
		if row.Claim == nil || row.ClaimRef == "" || !moveInOwns(row.Claim.By) {
			continue
		}
		if held.Task != "" {
			// Multiple live tickets unexpectedly found; never choose for the user.
			return oh.Row{}, false
		}
		held = row
	}
	return held, valid(held.Task) && residenceRef(string(held.ClaimRef)) &&
		held.Submission == nil && held.Ticket == "" && moveInOrdinary(held.Question)
}

func (state *moveInState) busyLocked() bool { return state.cancel != nil || state.returning }

func (state *moveInState) beginReturn() error {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.busyLocked() {
		return moveInBusy
	}
	state.returning = true
	return nil
}

func (state *moveInState) finishReturn(invalidate bool) {
	state.mu.Lock()
	defer state.mu.Unlock()
	if invalidate {
		state.preview = moveInConsent{}
		state.previewGeneration++
	}
	state.returning = false
}

func (l *localResidence) moveInReturn(ctx context.Context, task string, claim oh.Ref, digest string) (Row, error) {
	if err := l.moveIn.beginReturn(); err != nil {
		return nil, err
	}
	attempted := false
	defer func() { l.moveIn.finishReturn(attempted) }()

	l.mu.Lock()
	defer l.mu.Unlock()
	held, _, err := l.moveInReturnCurrent(ctx, task, claim, digest)
	if err != nil {
		return nil, err
	}
	files, err := l.moveInFiles(held.Question.Material)
	if err != nil {
		return nil, moveInStale
	}
	unpin, err := l.pinMoveIn(files)
	if err != nil {
		return nil, err
	}
	defer unpin()
	_, before, err := l.moveInReturnCurrent(ctx, task, claim, digest)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, moveInStale
	}

	waste := oh.Waste{By: moveInActor(), Claim: claim, Reason: "The local operator explicitly returned this unsubmitted claim."}
	// Reopen independently. An interrupted append can already have persisted;
	// only the verified descendant with this exact first new record is success.
	attempted = true
	_, _ = oh.NewLedger(l.dir).Append(before, oh.Entry{Task: task, Waste: &waste})
	read, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	after, _, _, err := l.openLocal(read)
	records := moveInAppended(after, before)
	if err != nil || !files.current() || len(records) == 0 || records[0].Rejection != "" ||
		records[0].Entry.Task != task || records[0].Entry.Waste == nil || *records[0].Entry.Waste != waste {
		return nil, problem{"movein-return-unverified", "Could not verify on the volume that this claim was returned.", "Keep the original ledger and refresh to check the current claim; no model was started and no automatic retry will occur."}
	}
	return Row{"ok": true, "state": "returned", "message": "The return of this claim was verified on the volume; no material was sent and no new claim was created."}, nil
}

func (l *localResidence) moveInReturnCurrent(ctx context.Context, task string, claim oh.Ref, digest string) (oh.Row, oh.Snapshot, error) {
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil || snapshot.Digest != digest {
		return oh.Row{}, oh.Snapshot{}, moveInStale
	}
	held, ok := moveInHeld(snapshot)
	if !ok || held.Task != task || held.ClaimRef != claim {
		return oh.Row{}, oh.Snapshot{}, moveInReturnTicket
	}
	return held, snapshot, nil
}
