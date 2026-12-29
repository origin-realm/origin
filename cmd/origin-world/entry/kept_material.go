package entry

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const keptMaterialRoute = "/v1/kept-material"

var (
	keptMaterialMissing  = problem{"kept-material-missing", "This is not this machine's ordinary work volume, or the selected original could not be verified.", "Reread the local work home page."}
	keptMaterialStale    = problem{"kept-material-stale", "The local volume no longer matches what you just saw; nothing was forwarded.", "Draft can be kept; reread the current volume before deciding whether to retain it."}
	keptMaterialInput    = problem{"kept-material-input", "Public-material checks failed; the original was not retained.", "Check the ticket label, complete UTF-8 original, and whether it contains material unsuitable for public disclosure."}
	keptMaterialReadOnly = problem{"kept-material-read-only", "Previously retained originals in this volume can still be retrieved; no new submission can be accepted here.", "Draft can be kept; it will not be forwarded to another volume."}
	keptMaterialUnknown  = problem{"kept-material-unconfirmed", "Could not verify the original retained this time.", "Reread the list first; do not infer from the ticket label whether it was written."}
)

type keptMaterialRequest struct {
	ID     string `json:"id"`
	Anchor oh.Ref `json:"anchor"`
	Label  string `json:"label"`
	Body   []byte `json:"body"`
}

// WithKeptWorkspace lets an already resolved native workspace create its one
// missing residence directory on a valid explicit leave, not during startup.
func (r Residences) WithKeptWorkspace(root string) Residences {
	if r.local == nil || !filepath.IsAbs(root) {
		return r
	}
	resolved, info := resident.ScopeDirectory(root)
	if info != nil && filepath.Join(resolved, "residence", "acceptance") == r.local.dir &&
		timeline.CheckPortableDirectory(resolved) == nil {
		r.local.keptRoot = resolved
		r.local.keptRootInfo = info
	}
	return r
}

// A process-local observation is shared by the local Work tray and its
// original pages. It is not a portable storage anchor or a page selection.
type workVolumeObservation struct {
	ticket      oh.Ref
	path        string
	info        os.FileInfo
	initialized bool
}

type keptMaterialView struct {
	workVolumeObservation
	storage oh.Ref
}

func (l *localResidence) observeWorkDirectory(path string, info os.FileInfo, initialized bool) workVolumeObservation {
	if path != l.dir {
		// With no directory at the configured path there is no former volume
		// to recover. A later missing state must not resurrect an old ticket.
		missing := l.keptMissing
		if missing.path == path && missing.info != nil && os.SameFile(missing.info, info) {
			return missing
		}
		l.keptMissing = workVolumeObservation{ticket: oh.BytesDigest([]byte(nonce())), path: path, info: info}
		return l.keptMissing
	}
	l.keptMissing = workVolumeObservation{}
	for _, seen := range l.workVolumes {
		if seen.initialized == initialized && os.SameFile(seen.info, info) {
			return seen
		}
	}
	observed := workVolumeObservation{ticket: oh.BytesDigest([]byte(nonce())), path: path, info: info, initialized: initialized}
	l.workVolumes = append(l.workVolumes, observed)
	return observed
}

// The caller holds l.mu and already verified that its configured volume is virgin.
func (l *localResidence) observeKeptVirgin() (workVolumeObservation, error) {
	for path := l.dir; ; path = filepath.Dir(path) {
		if _, err := os.Lstat(path); err == nil {
			// ScopeDirectory captures a handle-based file ID on Windows.
			// Retaining an Lstat result can defer that lookup until after a swap.
			resolved, info := resident.ScopeDirectory(path)
			if resolved != path || info == nil {
				return workVolumeObservation{}, keptMaterialMissing
			}
			return l.observeWorkDirectory(path, info, false), nil
		} else if !errors.Is(err, os.ErrNotExist) || filepath.Dir(path) == path {
			return workVolumeObservation{}, keptMaterialMissing
		}
	}
}

func (o workVolumeObservation) current() bool {
	path, info := resident.ScopeDirectory(o.path)
	return path == o.path && info != nil && os.SameFile(o.info, info)
}

func (o workVolumeObservation) pin() (func(), error) {
	release := func() {}
	if runtime.GOOS == "windows" && filepath.Dir(o.path) != o.path {
		// This existing directory pin allows journal children to change. No
		// seat is opened and no MoveIn child or volume writer lock is started.
		_, unpin, err := pinHumanSeatVolume(o.path, false)
		if err != nil {
			return nil, keptMaterialStale
		}
		release = unpin
	}
	if !o.current() {
		release()
		return nil, keptMaterialStale
	}
	return release, nil
}

// The caller holds l.mu. Reading cannot start a volume or infer access from
// a carried artifact, a read-only mount, a question, or a resident seat.
func (l *localResidence) keptMaterialHead(ctx context.Context) (keptMaterialView, bool, error) {
	_, opened := resident.ScopeDirectory(l.dir)
	snapshot, _, empty, err := l.openLocal(ctx)
	if err != nil {
		return keptMaterialView{}, false, keptMaterialMissing
	}
	if empty {
		observed, err := l.observeKeptVirgin()
		return keptMaterialView{workVolumeObservation: observed}, err == nil, err
	}
	if _, continued := snapshot.Continuation(); continued {
		return keptMaterialView{}, false, keptMaterialMissing
	}
	storage, err := resident.KeptMaterialAnchor(ctx, l.dir)
	if err != nil {
		return keptMaterialView{}, false, keptMaterialMissing
	}
	path, current := resident.ScopeDirectory(l.dir)
	if path != l.dir || opened == nil || current == nil || !os.SameFile(opened, current) {
		return keptMaterialView{}, false, keptMaterialStale
	}
	observed := l.observeWorkDirectory(l.dir, current, true)
	return keptMaterialView{workVolumeObservation: observed, storage: storage}, resident.OrdinaryMaterialWork(snapshot) && !snapshot.Sealed(), nil
}

func readKeptMaterialRequest(w http.ResponseWriter, r *http.Request) (keptMaterialRequest, int, error) {
	var input keptMaterialRequest
	content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if content != "application/json" || r.URL.RawQuery != "" {
		return input, http.StatusBadRequest, keptMaterialInput
	}
	const wireLimit = ((resident.MaxKeptMaterialBytes+2)/3)*4 + 2048
	wire, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wireLimit))
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return input, http.StatusRequestEntityTooLarge, keptMaterialInput
	}
	if err != nil || !utf8.Valid(wire) || len(residenceObject(wire)) != 4 || strict(wire, &input) != nil ||
		!residenceRef(input.ID) || !residenceRef(string(input.Anchor)) {
		return input, http.StatusBadRequest, keptMaterialInput
	}
	if resident.ValidateKeptMaterial(input.Label, input.Body) != nil {
		return input, http.StatusUnprocessableEntity, keptMaterialInput
	}
	return input, http.StatusOK, nil
}

func keptMaterialSummary(item resident.KeptMaterialSummary) Row {
	return Row{"ref": item.Ref, "label": item.Label, "bytes": item.Bytes}
}

func (l *localResidence) handleKeptMaterial(w http.ResponseWriter, r *http.Request) (Row, int, error) {
	if r.Method == http.MethodGet {
		query, err := url.ParseQuery(r.URL.RawQuery)
		id, anchor, ref := query.Get("id"), query.Get("anchor"), query.Get("ref")
		detail := len(query) == 3 && len(query["anchor"]) == 1 && residenceRef(anchor) &&
			len(query["ref"]) == 1 && residenceRef(ref)
		if err != nil || r.ContentLength != 0 || len(query["id"]) != 1 || !residenceRef(id) || (len(query) != 1 && !detail) {
			return nil, http.StatusBadRequest, keptMaterialInput
		}
		if l == nil || l.ID != id {
			return nil, http.StatusNotFound, keptMaterialMissing
		}
		return l.readKeptMaterial(r.Context(), oh.Ref(anchor), oh.Ref(ref))
	}

	input, status, err := readKeptMaterialRequest(w, r)
	if err != nil {
		return nil, status, err
	}
	if l == nil || l.ID != input.ID {
		return nil, http.StatusNotFound, keptMaterialMissing
	}
	return l.writeKeptMaterial(r.Context(), input)
}

func (l *localResidence) readKeptMaterial(ctx context.Context, seenAnchor, ref oh.Ref) (Row, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	view, canLeave, err := l.keptMaterialHead(ctx)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if ref != "" && (view.storage == "" || seenAnchor != view.ticket) {
		return nil, http.StatusConflict, keptMaterialStale
	}
	items := []Row{}
	incomplete := false
	if view.storage != "" {
		release, err := view.pin()
		if err != nil {
			return nil, http.StatusConflict, err
		}
		defer release()
		if ref != "" {
			item, err := resident.ReadKeptMaterial(ctx, l.dir, view.storage, ref)
			if err != nil || !view.current() {
				return nil, http.StatusNotFound, keptMaterialMissing
			}
			return Row{"v": 1, "ok": true, "type": "kept-original", "id": l.ID, "anchor": view.ticket,
				"ref": item.Ref, "label": item.Label, "bytes": item.Bytes, "bodySHA256": item.BodySHA256,
				"original": string(item.Body)}, http.StatusOK, nil
		}
		list, skipped, err := resident.ListKeptMaterials(ctx, l.dir, view.storage)
		if err != nil || !view.current() {
			return nil, http.StatusUnprocessableEntity, keptMaterialUnknown
		}
		incomplete = skipped
		for _, item := range list {
			items = append(items, keptMaterialSummary(item))
		}
	}
	return Row{"v": 1, "ok": true, "type": "kept-materials", "id": l.ID, "anchor": view.ticket,
		"items": items, "incomplete": incomplete, "canLeave": canLeave}, http.StatusOK, nil
}

// The installed workspace can have an absent residence parent, even when
// its work root is already present. Only the checked missing level is made;
// the host's material store still verifies and initializes the actual volume.
func (l *localResidence) prepareKeptParent(ctx context.Context, observed workVolumeObservation) error {
	parent := filepath.Dir(l.dir)
	if observed.path == l.dir || observed.path == parent {
		return nil
	}
	if l.keptRootInfo == nil || observed.path != l.keptRoot || parent != filepath.Join(l.keptRoot, "residence") {
		return keptMaterialMissing
	}
	_, currentRoot := resident.ScopeDirectory(l.keptRoot)
	if currentRoot == nil || !os.SameFile(l.keptRootInfo, currentRoot) {
		return keptMaterialStale
	}
	current, err := l.observeKeptVirgin()
	if err != nil || current.ticket != observed.ticket || ctx.Err() != nil {
		return keptMaterialStale
	}
	if err := os.Mkdir(parent, 0700); err != nil {
		return keptMaterialStale
	}
	_, currentRoot = resident.ScopeDirectory(l.keptRoot)
	if currentRoot == nil || !os.SameFile(l.keptRootInfo, currentRoot) || timeline.CheckPortableDirectory(parent) != nil {
		return keptMaterialStale
	}
	empty, err := l.inspectLocalDirectory()
	if err != nil || !empty {
		return keptMaterialStale
	}
	return nil
}

func (l *localResidence) writeKeptMaterial(ctx context.Context, input keptMaterialRequest) (Row, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	view, canLeave, err := l.keptMaterialHead(ctx)
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if input.Anchor != view.ticket {
		return nil, http.StatusConflict, keptMaterialStale
	}
	if !canLeave {
		return nil, http.StatusForbidden, keptMaterialReadOnly
	}
	release, err := view.pin()
	if err != nil {
		return nil, http.StatusConflict, err
	}
	defer release()
	if view.storage == "" {
		if err := l.prepareKeptParent(ctx, view.workVolumeObservation); err != nil {
			return nil, http.StatusConflict, err
		}
		if view.path != l.dir {
			parent := filepath.Dir(l.dir)
			if parent != view.path {
				path, info := resident.ScopeDirectory(parent)
				if path != parent || info == nil {
					return nil, http.StatusConflict, keptMaterialStale
				}
				releaseParent, err := (workVolumeObservation{path: path, info: info}).pin()
				if err != nil {
					return nil, http.StatusConflict, err
				}
				defer releaseParent()
			}
			// Another writer winning this creation is not permission to use
			// its volume. We require the originally observed absent leaf.
			if err := os.Mkdir(l.dir, 0700); err != nil {
				return nil, http.StatusConflict, keptMaterialStale
			}
			path, info := resident.ScopeDirectory(l.dir)
			if path != l.dir || info == nil {
				return nil, http.StatusConflict, keptMaterialStale
			}
			view.workVolumeObservation = l.observeWorkDirectory(path, info, false)
			releaseCreated, err := view.pin()
			if err != nil {
				return nil, http.StatusConflict, err
			}
			defer releaseCreated()
		}
		storage, err := resident.InitializeKeptMaterialVolume(ctx, l.dir)
		if err != nil || !view.current() {
			return nil, http.StatusConflict, keptMaterialUnknown
		}
		view = keptMaterialView{workVolumeObservation: l.observeWorkDirectory(l.dir, view.info, true), storage: storage}
	}
	item, err := resident.FileKeptMaterial(ctx, l.dir, view.storage, input.Label, input.Body)
	if err != nil || !view.current() {
		return nil, http.StatusUnprocessableEntity, keptMaterialUnknown
	}
	return Row{"v": 1, "ok": true, "type": "kept-material", "id": l.ID, "anchor": view.ticket, "seenAnchor": input.Anchor,
		"item": keptMaterialSummary(item), "bodySHA256": item.BodySHA256}, http.StatusOK, nil
}
