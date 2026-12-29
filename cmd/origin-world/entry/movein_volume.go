package entry

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/internal/tenantprompt"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

func moveInQuestion(snapshot oh.Snapshot, task string) (oh.Question, string, string) {
	var selected oh.Row
	rows := snapshot.Rows()
	for _, row := range rows {
		if row.Task == task {
			selected = row
			break
		}
	}
	q := selected.Question
	if !moveInOrdinary(q) {
		return oh.Question{}, "blocked", "Only ordinary material questions registered locally are supported; no upstream or specified checker is allowed."
	}
	if selected.Status == oh.Pending {
		return q, "pending", "Receipt recorded on the volume; awaiting independent verification. The model did not validate its own answer."
	}
	_, returned := resident.ReturnedClaim(snapshot, selected, moveInActor())
	if (selected.Status != oh.NotSubmitted && !returned) || selected.Submission != nil || snapshot.IntakeClosed() {
		return q, "closed", "This question has already been handled or this volume no longer accepts new claims; it will not be submitted again."
	}
	for _, row := range rows {
		if row.Task != task && row.Question.Material == q.Material {
			return q, "blocked", "The same original fingerprint belongs to multiple questions, so the target question is ambiguous."
		}
		if row.Claim != nil && row.ClaimRef != "" && moveInOwns(row.Claim.By) {
			return q, "closed", "The local resident already has a claim; to avoid resubmission, you cannot create another or automatically resume one here."
		}
	}
	if selected.ClaimRef != "" {
		return q, "closed", "This question already has a claim; it cannot be resumed automatically here to avoid resubmission."
	}
	for _, record := range snapshot.Log {
		e := record.Entry
		if !returned && record.Rejection == "" && e.Task == task && (e.Claim != nil || e.Submission != nil || e.Waste != nil) {
			return q, "closed", "This question previously had a claim or submission; it cannot be retried automatically from here."
		}
	}
	if _, err := moveInNeedsRelease(snapshot); err != nil {
		return q, "blocked", moveInNoRelease.msg
	}
	if moveInOtherHouseholdClaim(snapshot, rows) {
		return q, "closed", "An existing Qwen claim occupies the only authorized household. No new claim was created."
	}
	if returned {
		return q, "ready", "The old claim has been returned; you can preview again, but creating a new claim requires separate confirmation."
	}
	return q, "ready", "Connect to a trusted, running local Qwen service through the local /v1/movein/connect API."
}

// This is a capacity check only. A different name must not become
// authorized to return, resume, or submit the current claim.
func moveInOtherHouseholdClaim(snapshot oh.Snapshot, rows []oh.Row) bool {
	for _, record := range snapshot.Log {
		if release := record.Entry.Release; record.Rejection == "" && release != nil {
			if release.Households != 1 || existingVolumeRelease(snapshot, moveInFamily) != releaseAllowed {
				return false
			}
			return slices.ContainsFunc(rows, func(row oh.Row) bool {
				return row.Claim != nil && row.ClaimRef != "" && row.Submission == nil && row.Ticket == "" &&
					!moveInOwns(row.Claim.By) && strings.EqualFold(strings.TrimSpace(row.Claim.By.Family), moveInFamily)
			})
		}
	}
	return false
}

func moveInOrdinary(q oh.Question) bool {
	return resident.OnlyMaterial(q) && residenceRef(string(q.Material)) && len(q.Check) == 2 &&
		oh.Ref(q.Check[1]) == q.Material && q.MaterialChecker == "" && len(q.Needs) == 0
}

func moveInReturnedRef(snapshot oh.Snapshot, task string) oh.Ref {
	row, exists := snapshot.RowAt(len(snapshot.Log), task)
	if !exists {
		return ""
	}
	ref, _ := resident.ReturnedClaim(snapshot, row, moveInActor())
	return ref
}

func (l *localResidence) moveInCurrent(ctx context.Context, task, digest string) (oh.Snapshot, oh.Question, error) {
	snapshot, _, _, err := l.openLocal(ctx)
	if err != nil || snapshot.Digest != digest {
		return oh.Snapshot{}, oh.Question{}, moveInStale
	}
	q, state, message := moveInQuestion(snapshot, task)
	if state != "ready" {
		return oh.Snapshot{}, oh.Question{}, problem{"movein-question", message, "Refresh the local residence and check whether this question can be claimed again."}
	}
	return snapshot, q, nil
}

func (l *localResidence) moveInInput(ctx context.Context, q oh.Question) (string, error) {
	archive, err := resident.Open(l.dir)
	if err != nil {
		return "", moveInStale
	}
	data, err := archive.Raw(ctx, q.Material)
	if err != nil || !utf8.ValidString(q.Words) || strings.TrimSpace(q.Words) == "" {
		return "", moveInStale
	}

	original := string(data)
	if _, err := tenantprompt.Build(q.Words, original, nil); err != nil {
		return "", problem{"movein-size", "The prompt and original exceed the context available to the local model for this request; nothing was truncated or sent.", "Register a shorter original and prompt, then review the full preview."}
	}
	if seatbudget.ContainsCredential(q.Words, "") || seatbudget.ContainsCredential(original, "") {
		return "", problem{"movein-private", "The prompt or original may contain access credentials; nothing was sent.", "Remove the credentials and register the material you actually want to submit as a new question."}
	}
	return original, nil
}

func moveInNeedsRelease(snapshot oh.Snapshot) (bool, error) {
	switch existingVolumeRelease(snapshot, moveInFamily) {
	case releaseAllowed:
		return false, nil
	case releaseMissing:
		return true, nil
	default:
		return false, moveInNoRelease
	}
}

var moveInReleaseUnverified = problem{"movein-release-unverified", "The volume release authorization for this operation was not confirmed as recorded; the resident was not started.", "Refresh and check the existing volume-release record first; an existing authorization cannot be replaced."}

func (l *localResidence) moveInRelease(base oh.Snapshot) (oh.Snapshot, error) {
	release := oh.Release{Households: 1, Families: []string{moveInFamily}, DecidedBy: moveInPermission}
	snapshot, err := oh.NewLedger(l.dir).Append(base, oh.Entry{Release: &release})
	return moveInReleaseResult(snapshot, base, release, err)
}

func moveInReleaseResult(snapshot, base oh.Snapshot, release oh.Release, appendErr error) (oh.Snapshot, error) {
	if appendErr != nil || len(snapshot.Log) != len(base.Log)+1 {
		return oh.Snapshot{}, moveInReleaseUnverified
	}
	switch _, status := volumeReleaseReceipt(snapshot, base, release); status {
	case releaseReceiptVerified:
		return snapshot, nil
	case releaseReceiptNoRelease:
		return oh.Snapshot{}, moveInNoRelease
	default:
		return oh.Snapshot{}, moveInReleaseUnverified
	}
}

// Look for a newly admitted claim and its exact persisted filing in a
// descendant of the verified pre-launch snapshot. openLocal already checks
// the original, packet, submission body and uses against the volume.
func moveInReceived(after, base oh.Snapshot, consent moveInConsent) string {
	by := moveInActor()
	var claim oh.Ref
	for _, record := range moveInAppended(after, base) {
		e := record.Entry
		if record.Rejection != "" || e.Task != consent.task {
			continue
		}
		if e.Claim != nil && e.Claim.By == by && e.Claim.Model == consent.target.model {
			row, _ := after.RowAt(record.Step, consent.task)
			claim = row.ClaimRef
		}
		if e.Submission != nil && claim != "" && e.Submission.Claim == claim &&
			e.Submission.By == by && e.Submission.Scope == consent.original && len(record.Uses) == 0 {
			row, _ := after.RowAt(len(after.Log), consent.task)
			if row.Status == oh.Pending && row.Submission != nil && *row.Submission == *e.Submission {
				return "pending"
			}
			return "closed"
		}
	}
	return ""
}

func moveInAppended(after, base oh.Snapshot) []oh.Record {
	if len(after.Log) <= len(base.Log) || !slices.EqualFunc(base.Log, after.Log[:len(base.Log)], func(a, b oh.Record) bool {
		return a.Ref == b.Ref && a.Rejection == b.Rejection
	}) {
		return nil
	}
	return after.Log[len(base.Log):]
}

type moveInFile struct {
	path string
	info os.FileInfo
}

type moveInFiles struct {
	volume    moveInFile
	materials moveInFile
	archive   moveInFile
	original  moveInFile
}

func (l *localResidence) moveInFiles(ref oh.Ref) (moveInFiles, error) {
	materials := filepath.Join(l.dir, "materials")
	archive := filepath.Join(materials, "resident")
	files := moveInFiles{
		volume: moveInFile{path: l.dir}, materials: moveInFile{path: materials},
		archive: moveInFile{path: archive}, original: moveInFile{path: filepath.Join(archive, string(ref))},
	}
	for _, file := range []*moveInFile{&files.volume, &files.materials, &files.archive, &files.original} {
		info, err := os.Lstat(file.path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, info) ||
			(file == &files.original && !info.Mode().IsRegular()) || (file != &files.original && !info.IsDir()) {
			return moveInFiles{}, moveInStale
		}
		file.info = info
	}
	return files, nil
}

func (files moveInFiles) current() bool {
	return files.volume.current() && files.materials.current() && files.archive.current() && files.original.current()
}

func (file moveInFile) current() bool {
	info, err := os.Lstat(file.path)
	return err == nil && file.info != nil && os.SameFile(file.info, info) && file.info.Mode() == info.Mode() &&
		(info.IsDir() || (file.info.Size() == info.Size() && file.info.ModTime().Equal(info.ModTime())))
}

func (l *localResidence) moveInExecutableCurrent() bool {
	if l.moveInOH == "" || l.moveInOHInfo == nil || !l.moveInOHInfo.Mode().IsRegular() {
		return false
	}
	return (moveInFile{path: l.moveInOH, info: l.moveInOHInfo}).current()
}
