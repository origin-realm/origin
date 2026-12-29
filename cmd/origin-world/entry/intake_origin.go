package entry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	originDirectoryName = ".origin-ui"
	maxOriginJSON       = 1024
)

type originPosition struct {
	ID   string `json:"id"`
	Step int    `json:"step"`
	Ref  oh.Ref `json:"ref"`
}

func (p originPosition) valid() bool {
	return residenceRef(p.ID) && p.Step > 0 && residenceRef(string(p.Ref))
}

type originSelection struct {
	originPosition
	Task string `json:"task"`
}

type originChild struct {
	Task       string `json:"task"`
	Step       int    `json:"step"`
	Ref        oh.Ref `json:"ref"`
	SourceTask string `json:"sourceTask"`
}

// A personal bookmark is an app shortcut, never a ledger action, claim, or
// dependency. The destination record is bound in the content as well as
// the filename so a misplaced or restored file cannot change its destination.
type originBookmark struct {
	originPosition
	TaskKey   oh.Ref `json:"taskKey"`
	RecordRef oh.Ref `json:"recordRef"`
	QuoteRef  oh.Ref `json:"quoteRef,omitempty"`
}

func originTaskKey(task string) oh.Ref { return oh.BytesDigest([]byte(task)) }

func (r Residences) locateOrigin(ctx context.Context, position originPosition, localSnapshot *oh.Snapshot, matches func(string) bool) (string, bool) {
	var mount *residenceMount
	for i := range r.mounts {
		if r.mounts[i].ID != position.ID {
			continue
		}
		if mount != nil {
			return "", false
		}
		mount = &r.mounts[i]
	}
	var snapshot oh.Snapshot
	var err error
	switch {
	case position.ID == r.local.ID:
		if mount != nil {
			return "", false
		}
		if localSnapshot != nil {
			snapshot = *localSnapshot
		} else {
			snapshot, _, _, err = r.local.openLocal(ctx)
		}
	case mount != nil:
		snapshot, _, err = mount.open(ctx)
	default:
		return "", false
	}
	if err != nil {
		return "", false
	}
	record, ok := originRecord(snapshot, position)
	if !ok {
		return "", false
	}
	var task string
	for _, row := range snapshot.Rows() {
		if !matches(row.Task) || !originRelatedTask(snapshot, record, row.Task) {
			continue
		}
		if task != "" {
			return "", false
		}
		task = row.Task
	}
	return task, task != ""
}

func originRecord(snapshot oh.Snapshot, position originPosition) (oh.Record, bool) {
	if position.Step < 1 || position.Step > len(snapshot.Log) {
		return oh.Record{}, false
	}
	record := snapshot.Log[position.Step-1]
	return record, position.Step == record.Step && position.Ref == record.Ref
}

func originRelatedTask(snapshot oh.Snapshot, record oh.Record, task string) bool {
	after, exists := snapshot.RowAt(record.Step, task)
	if !exists || task == "" {
		return false
	}
	if record.Entry.Task == task {
		return true
	}
	if record.Rejection != "" {
		return false
	}
	for _, use := range record.Uses {
		if use.Task == task {
			return true
		}
	}
	for _, expired := range record.Expired {
		if expired == task {
			return true
		}
	}
	// Some dependency changes withdraw a claim without putting the row in
	// Record.Expired. Ask the reducer for both rows instead of guessing.
	before, had := snapshot.RowAt(record.Step-1, task)
	return had && (before.Status != after.Status || before.Ticket != after.Ticket || before.ClaimRef != after.ClaimRef)
}

func (r Residences) rememberOrigin(ctx context.Context, child oh.Ref, childStep int, raw json.RawMessage, newQuestion bool) string {
	var choice originSelection
	if len(raw) > maxOriginJSON || len(residenceObject(raw)) != 4 || strict(raw, &choice) != nil || !choice.valid() ||
		choice.Task == "" || residenceName(choice.Task) != choice.Task {
		return "unavailable"
	}
	if choice.ID == r.local.ID && choice.Step >= childStep {
		return "unavailable"
	}
	task, ok := r.locateOrigin(ctx, choice.originPosition, nil, func(native string) bool {
		return residenceTask(native) == choice.Task
	})
	if !ok {
		return "unavailable"
	}
	want := originBookmark{originPosition: choice.originPosition, TaskKey: originTaskKey(task), RecordRef: child}
	if stored, err := r.local.readOrigin(child); err == nil {
		return compareOrigin(stored, want)
	} else if !errors.Is(err, os.ErrNotExist) || !newQuestion {
		// Don't manufacture a source for a pre-existing question. If the
		// ledger survived a crash without its bookmark, it remains filed.
		return "unavailable"
	}
	if err := r.local.writeOrigin(child, want); err == nil {
		return "saved"
	} else if errors.Is(err, os.ErrExist) {
		if stored, err := r.local.readOrigin(child); err == nil {
			return compareOrigin(stored, want)
		}
	}
	return "unavailable"
}

func compareOrigin(stored, want originBookmark) string {
	if stored == want {
		return "same"
	}
	return "conflict"
}

func (r Residences) intakeOrigin(ctx context.Context, rawQuery string) (Row, int, error) {
	query, err := url.ParseQuery(rawQuery)
	id, child := query.Get("id"), oh.Ref(query.Get("recordRef"))
	if err != nil || len(query) != 2 || len(query["id"]) != 1 || len(query["recordRef"]) != 1 || !residenceRef(id) || !residenceRef(string(child)) {
		return nil, http.StatusBadRequest, bad("Provide the local volume ID and the opening recordRef for the new question.")
	}
	missing := problem{"intake-origin-missing", "This local question has no traceable origin.", "Select a registered question again from the local residence."}
	if id != r.local.ID {
		return nil, http.StatusNotFound, missing
	}
	snapshot, _, _, err := r.local.openLocal(ctx)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	for _, record := range snapshot.Log {
		question := filedQuestion(record)
		if record.Ref != child || question == nil {
			continue
		}
		row := Row{"v": 1, "ok": true, "type": "intake-origin", "id": id, "recordRef": child, "state": "none"}
		if quoteIDShape.MatchString(record.Entry.Task) {
			// This namespace has no bookmark fallback. A sidecar cannot
			// supply missing authority for a ledger citation.
			row["state"] = "unavailable"
			if quote, line, ok := r.citedOrigin(snapshot, record, question); ok {
				if _, _, err := r.local.checkedSubmission(ctx, snapshot, quote.selection()); err == nil {
					row["state"], row["from"], row["quoteRef"], row["citeLine"] = "available", quote.from, quote.ref, line
				}
			}
			return row, http.StatusOK, nil
		}
		bookmark, err := r.local.readOrigin(child)
		if errors.Is(err, os.ErrNotExist) {
			return row, http.StatusOK, nil
		}
		row["state"] = "unavailable"
		if err == nil && bookmark.QuoteRef != "" {
			if bookmark.Step < record.Step {
				if source, ok := r.quotedOrigin(ctx, snapshot, question, bookmark); ok {
					row["state"], row["from"], row["quoteRef"] = "available", source, bookmark.QuoteRef
				}
			}
			return row, http.StatusOK, nil
		}
		if err == nil && (bookmark.ID != id || bookmark.Step < record.Step) {
			task, ok := r.locateOrigin(ctx, bookmark.originPosition, &snapshot, func(native string) bool {
				return originTaskKey(native) == bookmark.TaskKey
			})
			if ok {
				row["state"] = "available"
				row["from"] = originSelection{originPosition: bookmark.originPosition, Task: residenceTask(task)}
			}
		}
		return row, http.StatusOK, nil
	}
	return nil, http.StatusNotFound, missing
}

func (l *localResidence) originDir(create bool) (string, error) {
	if err := l.checkPath(); err != nil {
		return "", err
	}
	dir := filepath.Join(l.dir, originDirectoryName)
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", invalidResidence()
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if rel, relErr := filepath.Rel(dir, resolved); err != nil || relErr != nil || rel != "." {
		return "", invalidResidence()
	}
	return dir, nil
}

func (l *localResidence) readOrigin(child oh.Ref) (originBookmark, error) {
	var bookmark originBookmark
	if !residenceRef(string(child)) {
		return bookmark, invalidResidence()
	}
	dir, err := l.originDir(false)
	if err != nil {
		return bookmark, err
	}
	path := filepath.Join(dir, string(child)+".json")
	info, err := os.Lstat(path)
	if err != nil {
		return bookmark, err
	}
	return readOriginFile(path, child, info)
}

func readOriginFile(path string, child oh.Ref, info os.FileInfo) (originBookmark, error) {
	var bookmark originBookmark
	if !residenceRef(string(child)) || !info.Mode().IsRegular() || info.Size() > maxOriginJSON {
		return bookmark, invalidResidence()
	}
	f, err := os.Open(path)
	if err != nil {
		return bookmark, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return bookmark, invalidResidence()
	}
	data, err := io.ReadAll(io.LimitReader(f, maxOriginJSON+1))
	fields := residenceObject(data)
	quote := fields["quoteRef"] != nil
	if err != nil || len(data) > maxOriginJSON || len(fields) != 5 && (len(fields) != 6 || !quote) || strict(data, &bookmark) != nil ||
		!bookmark.valid() || !residenceRef(string(bookmark.TaskKey)) || bookmark.RecordRef != child {
		return originBookmark{}, invalidResidence()
	}
	if quote && (len(fields) != 6 || !residenceRef(string(bookmark.QuoteRef))) || !quote && bookmark.QuoteRef != "" {
		return originBookmark{}, invalidResidence()
	}
	return bookmark, nil
}

func (l *localResidence) writeOrigin(child oh.Ref, bookmark originBookmark) error {
	if !residenceRef(string(child)) || bookmark.RecordRef != child {
		return invalidResidence()
	}
	dir, err := l.originDir(true)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".bookmark-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(json.NewEncoder(f).Encode(bookmark), f.Sync(), f.Close()); err != nil {
		return err
	}
	if _, err := l.originDir(false); err != nil {
		return err
	}
	// Publish only after the content is complete and never overwrite an
	// existing source, even if another process won a concurrent filing.
	return os.Link(f.Name(), filepath.Join(dir, string(child)+".json"))
}

func (r Residences) markOrigins(snapshot oh.Snapshot, log []Row) {
	dir, dirErr := r.local.originDir(false)
	localID := r.local.ID
	for _, mount := range r.mounts {
		if mount.ID == localID {
			localID = "" // A duplicated mount identity cannot resolve a source.
			break
		}
	}
	tasksByKey := map[oh.Ref]string{}
	projectedCount := map[string]int{}
	for _, row := range snapshot.Rows() {
		key := originTaskKey(row.Task)
		if _, duplicate := tasksByKey[key]; duplicate {
			tasksByKey[key] = ""
		} else {
			tasksByKey[key] = row.Task
		}
		projectedCount[residenceTask(row.Task)]++
	}
	for i, record := range snapshot.Log {
		question := filedQuestion(record)
		if question == nil || !residenceRef(string(record.Ref)) {
			continue
		}
		if quoteIDShape.MatchString(record.Entry.Task) {
			quote, _, ok := r.citedOrigin(snapshot, record, question)
			if !ok {
				continue
			}
			source := snapshot.Log[quote.from.Step-1]
			previous := log[source.Step-1]
			materials, _ := previous["materials"].(Row)
			// The same snapshot's normal material projection already checked
			// the exact manifest and bytes; don't open the ledger again.
			if materials["submissionMaterialRef"] == source.Entry.Submission.CheckInput && materials["bodyRef"] == quote.ref {
				log[i]["hasOrigin"] = true
				addOriginChild(previous, record, quote.from.Task)
			}
			continue
		}
		if dirErr != nil {
			continue
		}
		path := filepath.Join(dir, string(record.Ref)+".json")
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		log[i]["hasOrigin"] = true
		bookmark, err := readOriginFile(path, record.Ref, info)
		if err != nil || bookmark.ID != localID || bookmark.Step >= record.Step {
			continue
		}
		source, ok := originRecord(snapshot, bookmark.originPosition)
		sourceTask := tasksByKey[bookmark.TaskKey]
		if !ok || sourceTask == "" || !originRelatedTask(snapshot, source, sourceTask) {
			continue
		}
		previous := log[source.Step-1]
		if bookmark.QuoteRef != "" {
			materials, _ := previous["materials"].(Row)
			if question.Material != bookmark.QuoteRef || source.Entry.Task != sourceTask || source.Entry.Submission == nil ||
				materials["bodyRef"] != bookmark.QuoteRef {
				continue
			}
		}
		task, from := residenceTask(record.Entry.Task), residenceTask(sourceTask)
		if projectedCount[task] != 1 || projectedCount[from] != 1 {
			continue
		}
		addOriginChild(previous, record, from)
	}
}

func addOriginChild(source Row, child oh.Record, sourceTask string) {
	children, _ := source["children"].([]originChild)
	source["children"] = append(children, originChild{
		Task: residenceTask(child.Entry.Task), Step: child.Step, Ref: child.Ref, SourceTask: sourceTask,
	})
}
