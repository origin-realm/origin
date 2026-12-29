package entry

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const humanReleaseAuthority = "Local manual setting"

var humanReleaseConsentBad = problem{"human-seat-release-consent", "The book release preview expired or the book and selection do not match.", "Verify the current local residence again, then explicitly preview; no release, claim, or model start occurred."}

type humanReleaseConsent struct {
	token, physical, digest, choice string
	expires                         time.Time
}

func humanReleaseBlock(snapshot oh.Snapshot) string {
	if !resident.OrdinaryMaterialWork(snapshot) || snapshot.IntakeClosed() {
		return "closed"
	}
	filed := false
	for _, record := range snapshot.Log {
		if record.Rejection != "" {
			continue
		}
		if record.Entry.Release != nil {
			return "already-released"
		}
		if record.Entry.Submission != nil {
			return "closed"
		}
		filed = filed || filedQuestion(record) != nil
	}
	if !filed {
		return "no-question"
	}
	return ""
}

func humanReleaseRefusal(reason string) problem {
	switch reason {
	case "already-released":
		return problem{"human-seat-release-already-released", "This book is already released; it cannot be rewritten or supplemented with another seat class.", "Continue within the original release scope; no claim or model start occurred."}
	case "no-question":
		return problem{"human-seat-release-no-question", "No actual question has been recorded in the local residence yet.", "Write a new question first; this will not authorize or create a new book."}
	default:
		return problem{"human-seat-release-closed", "This book does not accept additional release permissions.", "Keep the existing book and recorded authorization; they cannot be overridden here."}
	}
}

func (l *localResidence) authorizeHumanSeat(ctx context.Context, action string, input humanSeatInput) (Row, int, error) {
	if !humanSeatOnWindows {
		return nil, http.StatusNotFound, humanSeatUnavailable
	}
	if !l.mu.TryLock() {
		return nil, http.StatusConflict, humanSeatBusy
	}
	defer l.mu.Unlock()
	confirm := action == "/release"
	pending := l.humanRelease
	if confirm {
		if pending.token == "" || pending.token != input.Consent {
			return nil, http.StatusConflict, humanReleaseConsentBad
		}
		l.humanRelease = humanReleaseConsent{}
		if pending.choice != input.Choice || pending.digest != input.Digest || !time.Now().Before(pending.expires) {
			return nil, http.StatusConflict, humanReleaseConsentBad
		}
	}
	if l.checkPath() != nil {
		return nil, http.StatusUnprocessableEntity, invalidResidence()
	}
	if _, err := os.Lstat(l.dir); err != nil {
		if errors.Is(err, os.ErrNotExist) && resident.CheckMaterialVolume(l.dir, oh.Snapshot{}) == nil {
			return nil, http.StatusConflict, humanReleaseRefusal("no-question")
		}
		return nil, http.StatusUnprocessableEntity, invalidResidence()
	}
	// Replay itself takes native read ownership; don't let a competing
	// preview or confirmation contend with the writer before this gate.
	physical, closeVolume, err := pinHumanReleaseVolume(l.dir, confirm)
	if err != nil {
		return nil, http.StatusConflict, err
	}
	defer closeVolume()
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if reason := humanReleaseBlock(snapshot); reason != "" {
		return nil, http.StatusConflict, humanReleaseRefusal(reason)
	}
	if snapshot.Digest != input.Digest || confirm && pending.physical != physical {
		return nil, http.StatusConflict, humanSeatStale
	}
	if _, _, err := l.humanSeatFile(physical, snapshot); err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	if !confirm {
		consent := nonce()
		l.humanRelease = humanReleaseConsent{token: consent, physical: physical, digest: input.Digest, choice: input.Choice, expires: time.Now().Add(2 * time.Minute)}
		return Row{"v": 1, "ok": true, "type": "human-seat-release-preview", "id": l.ID, "digest": input.Digest,
			"choice": input.Choice, "consent": consent, "maxUsdCents": 0, "irreversible": true}, http.StatusOK, nil
	}
	if ctx.Err() != nil || !time.Now().Before(pending.expires) {
		return nil, http.StatusConflict, humanReleaseConsentBad
	}
	return l.appendHumanSeatRelease(ctx, snapshot, input.Choice)
}

func (l *localResidence) appendHumanSeatRelease(ctx context.Context, base oh.Snapshot, choice string) (Row, int, error) {
	families := []string{"human"}
	if choice == "human+qwen" {
		families = append(families, moveInFamily)
	}
	release := oh.Release{Households: len(families), Families: families, DecidedBy: humanReleaseAuthority}
	snapshot, err := oh.NewLedger(l.dir).Append(base, oh.Entry{Release: &release})
	if errors.Is(err, oh.ErrLedgerChanged) {
		return nil, http.StatusConflict, humanSeatStale
	}
	if err != nil {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		snapshot, _, _, _ = l.openLocal(read)
	}
	return l.humanSeatReleaseResult(snapshot, base, release, choice)
}

func (l *localResidence) humanSeatReleaseResult(snapshot, base oh.Snapshot, release oh.Release, choice string) (Row, int, error) {
	if record, status := volumeReleaseReceipt(snapshot, base, release); status == releaseReceiptVerified {
		return Row{"v": 1, "ok": true, "type": "human-seat-released", "id": l.ID, "digest": snapshot.Digest,
			"choice": choice, "step": record.Step, "ref": record.Ref}, http.StatusOK, nil
	}

	return nil, http.StatusConflict, problem{"human-seat-release-unverified", "Could not verify whether the release permission was recorded.", "Refresh and check the current ledger first; do not authorize again. No claim or model was started."}
}
