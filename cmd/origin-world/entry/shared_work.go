package entry

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

var (
	sharedWorkUnavailable = problem{"shared-work-unavailable", "The one usable shared ledger within this package's work scope is not open.", "Check oh.exe and the work scope beside the program, then reopen locally; no other residence will be used."}
	sharedWorkRoute       = problem{"shared-work-route", "This operation is not for the shared workbench.", "Only the selected shared ledger can be viewed here, or one ordinary material question can be registered."}
	sharedWorkStale       = problem{"shared-work-stale", "The shared ledger or the selected ledger view has changed.", "Not registered against the previous confirmation; recheck the shared ledger."}
	sharedWorkSession     = problem{"shared-work-session", "The current page has not selected the shared ledger opened for this session.", "Return to the workbench opened for this session and verify; do not directly resubmit the old page's draft."}
	sharedWorkNotFiled    = problem{"intake-not-filed", "Unable to confirm whether this question was registered.", "Check the question read-only; do not resubmit it directly."}
	sharedWorkNotPassed   = problem{"shared-work-not-passed", "The selected passed submission was not found in this shared ledger.", "Not registered; return to the original response and verify; it will not be changed into another question."}
)

type sharedWork struct {
	local      localResidence
	scope      *resident.WorkScope
	programDir string
	program    [3]string
	physical   string
	step       int
	digest     string
}

// OpenSharedWork admits just the shared book named next to this package's
// oh.exe. It neither searches for a private volume nor opens a world root.
func OpenSharedWork(ctx context.Context, programDir string) (Engine, error) {
	if !filepath.IsAbs(programDir) {
		return Engine{}, sharedWorkUnavailable
	}
	programDir = filepath.Clean(programDir)
	program, closeProgram, err := pinSharedProgram(programDir)
	if err != nil {
		return Engine{}, sharedWorkUnavailable
	}
	defer closeProgram()
	executable := filepath.Join(programDir, "oh.exe")
	if moveInExecutableInfo(executable) == nil {
		return Engine{}, sharedWorkUnavailable
	}
	scope, err := resident.ReadWorkScope(executable)
	if err != nil {
		return Engine{}, sharedWorkUnavailable
	}
	dir, err := scope.SharedBook()
	if err != nil {
		return Engine{}, sharedWorkUnavailable
	}
	physical, closeVolume, err := pinSharedVolume(dir, false)
	if err != nil {
		return Engine{}, sharedWorkUnavailable
	}
	defer closeVolume()

	work := &sharedWork{
		local: localResidence{residenceMount: residenceMount{
			ID: string(oh.BytesDigest([]byte(nonce()))), Label: "Shared work", dir: dir,
		}},
		scope: scope, programDir: programDir, program: program, physical: physical,
	}
	snapshot, _, err := work.open(ctx)
	if err != nil || snapshot.PrefixDigest(len(snapshot.Log)) != snapshot.Digest {
		return Engine{}, sharedWorkUnavailable
	}
	work.step, work.digest = len(snapshot.Log), snapshot.Digest
	return Engine{sharedWork: work}, nil
}

func (s *sharedWork) pin(write bool) (func(), error) {
	program, closeProgram, err := pinSharedProgram(s.programDir)
	if err != nil {
		return nil, sharedWorkStale
	}
	if program != s.program {
		closeProgram()
		return nil, sharedWorkStale
	}
	physical, closeVolume, err := pinSharedVolume(s.local.dir, write)
	if err != nil {
		closeProgram()
		if errors.Is(err, humanSeatBusy) {
			return nil, problem{"shared-work-busy", "The shared ledger is in use by another operation.", "Refresh, then personally decide whether to register it."}
		}
		return nil, sharedWorkStale
	}
	if physical != s.physical {
		closeVolume()
		closeProgram()
		return nil, sharedWorkStale
	}
	return func() { closeVolume(); closeProgram() }, nil
}

// The caller holds the program, scope, volume, and material directory pins
// through the projection or write. Never reparse scope to choose a new book.
func (s *sharedWork) open(ctx context.Context) (oh.Snapshot, string, error) {
	if err := s.scope.Unchanged(); err != nil {
		return oh.Snapshot{}, "", sharedWorkStale
	}
	snapshot, boundary, err := s.local.residenceMount.openWith(ctx, s.replay)
	if err != nil || len(snapshot.Log) == 0 ||
		s.step != 0 && snapshot.PrefixDigest(s.step) != s.digest ||
		s.scope.CheckSharedSnapshot(snapshot) != nil {
		return oh.Snapshot{}, "", sharedWorkStale
	}
	return snapshot, boundary, nil
}

func (s *sharedWork) replay() (oh.Snapshot, error) {
	// The portable replay verifies only this standalone committed journal:
	// unlike a general world replay it cannot follow a native fork's source.
	snapshot, err := oh.NewLedger(s.local.dir).ReplayForCopy()
	if err != nil || !resident.OrdinaryMaterialWork(snapshot) || resident.CheckMaterialVolume(s.local.dir, snapshot) != nil {
		return oh.Snapshot{}, sharedWorkStale
	}
	return snapshot, nil
}

type sharedIntake struct {
	intakeRequest
	atDigest string
	follow   *sharedFollow
}

type sharedFollow struct {
	Step int    `json:"step"`
	Ref  oh.Ref `json:"ref"`
}

// The selected verification is a position in this same committed journal,
// not a task name, body hash, copied text, or a claim about reading the body.
func (f sharedFollow) passedTask(snapshot oh.Snapshot, seen int) (string, bool) {
	if f.Step < 1 || f.Step > seen {
		return "", false
	}
	record := snapshot.Log[f.Step-1]
	review := record.Entry.Verification
	if record.Step != f.Step || record.Ref != f.Ref || record.Rejection != "" || review == nil || !review.Approved {
		return "", false
	}
	task := record.Entry.Task
	accepted, ok := snapshot.RowAt(f.Step, task)
	if !ok || accepted.Status != oh.Passed || accepted.Ticket == "" || !resident.IsQuestion(accepted.Question) ||
		accepted.Question.MaterialChecker != "" {
		return "", false
	}
	// A passed ordinary material task cannot replace its accepted ticket.
	// Check it here as well, since Needs is the only link put in the journal.
	current, ok := snapshot.RowAt(len(snapshot.Log), task)
	return task, ok && current.Status == oh.Passed && current.Ticket == accepted.Ticket
}

// A declared dependency can precede its first approval. Only project an
// approval as a source if it was already in the book when the question was
// filed; this does not attest that anyone clicked, read, or agreed with it.
func (f sharedFollow) matchesQuestion(snapshot oh.Snapshot, record oh.Record) bool {
	q := filedQuestion(record)
	if q == nil || q.MaterialChecker != "" || len(q.Needs) != 1 {
		return false
	}
	task, ok := f.passedTask(snapshot, record.Step-1)
	return ok && q.Needs[0] == task
}

func (s *sharedWork) file(ctx context.Context, snapshot oh.Snapshot, input sharedIntake) (Row, error) {
	stale := input.atDigest != snapshot.Digest
	seen := len(snapshot.Log)
	if stale {
		for seen = s.step; seen < len(snapshot.Log) && snapshot.PrefixDigest(seen) != input.atDigest; seen++ {
		}
		if seen == len(snapshot.Log) {
			return nil, sharedWorkStale
		}
	}
	input.needs = []string{}
	if input.follow != nil {
		task, ok := input.follow.passedTask(snapshot, seen)
		if !ok {
			return nil, sharedWorkNotPassed
		}
		input.needs = append(input.needs, task)
	}
	find := func(book oh.Snapshot) (Row, bool, error) {
		record, found, err := matchingIntakeRecord(book, input.intakeRequest)
		if err != nil || !found {
			return nil, found, err
		}
		if input.follow != nil && !input.follow.matchesQuestion(book, record) {
			return nil, true, intakeConflict
		}
		row := s.local.intakeReceipt(record)
		if input.follow != nil {
			row["follow"] = *input.follow
		}
		return row, true, nil
	}
	// A stale head is only good for reading back an identical filing.
	if row, found, err := find(snapshot); found && (!stale || err == nil) {
		return row, err
	}
	if stale {
		return nil, sharedWorkStale
	}

	question := resident.MaterialQuestion{ID: input.id, Words: input.words, Original: input.material, Needs: input.needs}
	updated, err := resident.FileMaterialQuestionAt(ctx, s.local.dir, question, snapshot)
	if err == nil {
		if row, found, matchErr := find(updated); found && matchErr == nil {
			return row, nil
		}
		return nil, sharedWorkNotFiled
	}

	// A concurrent identical append or a lost receipt can be confirmed by
	// reading the same pinned book once; no error causes a second write.
	current, _, readErr := s.open(ctx)
	if readErr == nil && current.PrefixDigest(len(snapshot.Log)) == snapshot.Digest {
		if row, found, matchErr := find(current); found && matchErr == nil {
			return row, nil
		}
		if errors.Is(err, resident.ErrFileMaterialStale) {
			return nil, sharedWorkStale
		}
	}
	return nil, sharedWorkNotFiled
}

func (s *sharedWork) catalog() Row {
	return Row{"v": 1, "ok": true, "type": "catalog", "worlds": []Row{},
		"residences": []Row{{"id": s.local.ID, "label": s.local.Label, "local": true, "shared": true, "state": "ready"}}}
}

func (s *sharedWork) view(ctx context.Context, snapshot oh.Snapshot, boundary string) (Row, error) {
	view, err := s.local.view(ctx, snapshot, boundary, true)
	if err != nil {
		return nil, err
	}
	view["local"] = true
	log := view["log"].([]Row)
	approvals := make(map[string]sharedFollow)
	for i, record := range snapshot.Log {
		if review := record.Entry.Verification; record.Rejection == "" && review != nil && review.Approved {
			approvals[record.Entry.Task] = sharedFollow{Step: record.Step, Ref: record.Ref}
		}
		if q := record.Entry.Question; q != nil && len(q.Needs) == 1 {
			if follow, ok := approvals[q.Needs[0]]; ok && follow.matchesQuestion(snapshot, record) {
				log[i]["follow"] = follow
			}
		}
	}
	return view, nil
}

func (s *sharedWork) readIntake(w http.ResponseWriter, r *http.Request) (sharedIntake, int, error) {
	var input sharedIntake
	data, status, err := readIntakeBody(w, r)
	if err != nil {
		return input, status, err
	}
	fields := residenceObject(data)
	input.follow, err = readSharedFollow(fields["follow"])
	if err != nil {
		return input, http.StatusBadRequest, err
	}
	delete(fields, "follow")
	var id string
	if len(fields) != 5 || fields["id"] == nil || fields["words"] == nil || fields["material"] == nil ||
		!moveInField(fields, "residenceId", &id) || !moveInField(fields, "atDigest", &input.atDigest) || !moveInDigest(input.atDigest) {
		return input, http.StatusBadRequest, badIntakeInput()
	}
	if id != s.local.ID {
		return input, http.StatusConflict, sharedWorkSession
	}
	delete(fields, "residenceId")
	delete(fields, "atDigest")
	input.intakeRequest, err = decodeIntakeFields(data, fields)
	if err != nil {
		if status := intakeStatus(err); status == http.StatusForbidden {
			return input, status, err
		}
		return input, http.StatusBadRequest, err
	}
	return input, http.StatusOK, nil
}

func readSharedFollow(raw json.RawMessage) (*sharedFollow, error) {
	if raw == nil {
		return nil, nil
	}
	fields := residenceObject(raw)
	var follow sharedFollow
	if len(fields) != 2 || fields["step"] == nil || fields["ref"] == nil || strict(raw, &follow) != nil ||
		follow.Step < 1 || !residenceRef(string(follow.Ref)) {
		return nil, bad("Select a passed review entry in the shared ledger.")
	}
	return &follow, nil
}
