package entry

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const pageNoteRoute = "/v1/page-note"

var (
	pageNoteMissing  = problem{"page-note-missing", "Could not verify this original question on this machine.", "Reopen the original question from the local residence and read the original text."}
	pageNoteStale    = problem{"page-note-stale", "The original question page attached to the quotation has changed.", "Keep your draft. Reopen the original text and check it. Nothing will be posted to another page."}
	pageNoteReadOnly = problem{"page-note-read-only", "You can still read existing notes on this page, but this volume no longer accepts new ones.", "You can keep the original draft. It will not be posted to another page."}
	pageNoteInput    = problem{"page-note-input", "Leave a verbatim quotation and a note beside the same original text.", "The quotation may be up to 1 KiB, and the note up to 8 KiB."}
	pageNoteUnknown  = problem{"page-note-unconfirmed", "Could not confirm that this page note was written.", "Check the same page again first. Keep the original quotation and note if you retry."}
)

type pageNoteLocation struct {
	ID        string `json:"id"`
	Ref       oh.Ref `json:"ref"`
	RecordRef oh.Ref `json:"recordRef"`
}

type pageNoteRequest struct {
	pageNoteLocation
	PageAnchor oh.Ref `json:"pageAnchor"`
	PageTicket oh.Ref `json:"pageTicket"`
	resident.PageNote
}

func pageNoteQuery(r *http.Request) (pageNoteLocation, oh.Ref, oh.Ref, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	anchor, ticket := query.Get("pageAnchor"), query.Get("pageTicket")
	if err != nil || r.ContentLength != 0 || len(query["pageAnchor"]) != 1 || len(query["pageTicket"]) != 1 ||
		!residenceRef(anchor) || !residenceRef(ticket) {
		return pageNoteLocation{}, "", "", pageNoteInput
	}
	query.Del("pageAnchor")
	query.Del("pageTicket")
	id, ref, recordRef, err := parseIntakeMaterialQuery(query.Encode())
	if err != nil || recordRef == "" {
		return pageNoteLocation{}, "", "", pageNoteInput
	}
	return pageNoteLocation{ID: id, Ref: ref, RecordRef: recordRef}, oh.Ref(anchor), oh.Ref(ticket), nil
}

func readPageNoteRequest(w http.ResponseWriter, r *http.Request) (pageNoteRequest, int, error) {
	var request pageNoteRequest
	content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.URL.RawQuery != "" || content != "application/json" {
		return request, http.StatusBadRequest, pageNoteInput
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return request, http.StatusRequestEntityTooLarge, pageNoteInput
	}
	if err != nil || !utf8.Valid(raw) || object(raw) != nil || strict(raw, &request) != nil ||
		!residenceRef(request.ID) || !residenceRef(string(request.Ref)) ||
		!residenceRef(string(request.RecordRef)) || !residenceRef(string(request.PageAnchor)) || !residenceRef(string(request.PageTicket)) {
		return request, http.StatusBadRequest, pageNoteInput
	}
	return request, http.StatusOK, nil
}

func ordinaryPageAnchor(snapshot oh.Snapshot, record oh.Record) oh.Ref {
	q := filedQuestion(record)
	if q == nil || q.MaterialChecker != "" || snapshot.HistoricalRefusal() != "" {
		return ""
	}
	if _, continued := snapshot.Continuation(); continued {
		return ""
	}
	return snapshot.SelectionAnchor(record.Step)
}

// Resolve only an exact question the private original reader already opens.
// A mount or a carried/read-only bundle does not acquire this capability.
func (l *localResidence) pageNoteTarget(ctx context.Context, location pageNoteLocation) (oh.Snapshot, string, oh.Ref, error) {
	if l == nil || location.ID != l.ID || location.RecordRef == "" {
		return oh.Snapshot{}, "", "", pageNoteMissing
	}
	snapshot, _, empty, err := l.openLocal(ctx)
	if err != nil || empty {
		return oh.Snapshot{}, "", "", pageNoteMissing
	}
	for _, record := range snapshot.Log {
		if record.Ref != location.RecordRef {
			continue
		}
		anchor := ordinaryPageAnchor(snapshot, record)
		if anchor == "" {
			break
		}
		if _, err := l.originalAt(ctx, snapshot, location.Ref, location.RecordRef, false); err != nil {
			break
		}
		return snapshot, record.Entry.Task, anchor, nil
	}
	return oh.Snapshot{}, "", "", pageNoteMissing
}

// Pin the configured local directory before resolving its original page.
func (l *localResidence) pinPageNoteVolume(id string) (workVolumeObservation, func(), error) {
	if l == nil || id != l.ID {
		return workVolumeObservation{}, nil, pageNoteMissing
	}
	l.mu.Lock()
	path, info := resident.ScopeDirectory(l.dir)
	if path != l.dir || info == nil {
		l.mu.Unlock()
		return workVolumeObservation{}, nil, pageNoteMissing
	}
	volume := workVolumeObservation{path: path, info: info}
	release, err := volume.pin()
	if err != nil {
		l.mu.Unlock()
		return workVolumeObservation{}, nil, pageNoteStale
	}
	return volume, func() { release(); l.mu.Unlock() }, nil
}

func (l *localResidence) handlePageNote(w http.ResponseWriter, r *http.Request) (Row, int, error) {
	ctx := r.Context()
	if r.Method == http.MethodGet {
		location, seenAnchor, seenTicket, err := pageNoteQuery(r)
		if err != nil {
			return nil, http.StatusBadRequest, err
		}
		volume, release, err := l.pinPageNoteVolume(location.ID)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		defer release()
		snapshot, task, anchor, err := l.pageNoteTarget(ctx, location)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		ticket := l.observeWorkDirectory(volume.path, volume.info, true).ticket
		if anchor != seenAnchor || ticket != seenTicket {
			return nil, http.StatusConflict, pageNoteStale
		}
		archive, err := resident.Open(l.dir)
		if err != nil {
			return nil, http.StatusUnprocessableEntity, pageNoteUnknown
		}
		notes, skipped := archive.ReadPageNotes(ctx, l.dir, snapshot, task)
		visible := make([]resident.PageNote, 0, len(notes))
		for _, note := range notes {
			if containsIntakeCredential(note.Quote) || containsIntakeCredential(note.Body) {
				skipped = true
				continue
			}
			visible = append(visible, note)
		}
		if !volume.current() {
			return nil, http.StatusConflict, pageNoteStale
		}
		return Row{"v": 1, "ok": true, "type": "page-notes", "id": location.ID, "ref": location.Ref, "recordRef": location.RecordRef,
			"pageAnchor": anchor, "pageTicket": ticket, "notes": visible, "incomplete": skipped,
			"canWrite": resident.OrdinaryMaterialWork(snapshot)}, http.StatusOK, nil
	}

	request, status, err := readPageNoteRequest(w, r)
	if err != nil {
		return nil, status, err
	}
	if containsIntakeCredential(request.Quote) || containsIntakeCredential(request.Body) {
		return nil, http.StatusForbidden, problem{"page-note-private", "The quotation or note may contain access credentials and was not saved.", "Remove the credentials before posting the note."}
	}
	volume, release, err := l.pinPageNoteVolume(request.ID)
	if err != nil {
		if err == pageNoteStale {
			return nil, http.StatusConflict, err
		}
		return nil, http.StatusNotFound, err
	}
	defer release()
	snapshot, task, anchor, err := l.pageNoteTarget(ctx, request.pageNoteLocation)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	ticket := l.observeWorkDirectory(volume.path, volume.info, true).ticket
	if !volume.current() || anchor != request.PageAnchor || ticket != request.PageTicket {
		return nil, http.StatusConflict, pageNoteStale
	}
	if !resident.OrdinaryMaterialWork(snapshot) {
		return nil, http.StatusForbidden, pageNoteReadOnly
	}
	noteRef, err := resident.FilePageNote(ctx, residenceLedger(l.dir), task, request.RecordRef, request.PageAnchor, request.PageNote)
	if err != nil || !volume.current() {
		return nil, http.StatusUnprocessableEntity, pageNoteUnknown
	}
	return Row{"v": 1, "ok": true, "type": "page-note", "id": l.ID, "ref": request.Ref, "recordRef": request.RecordRef,
		"pageAnchor": anchor, "pageTicket": ticket, "pageNoteRef": noteRef}, http.StatusOK, nil
}
