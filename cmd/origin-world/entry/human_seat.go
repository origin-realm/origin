package entry

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const (
	humanSeatRoute   = "/v1/human-seat"
	humanSeatMaxBody = 2 << 20
)

var (
	humanSeatUnavailable = problem{"human-seat-unavailable", "Cannot verify this local signing seat.", "Reopen from the original system account and private book; do not claim it using an old name."}
	humanSeatBusy        = problem{"human-seat-busy", "The local residence is in use by another operation.", "Wait for the current operation to finish, then refresh and choose again."}
	humanSeatStale       = problem{"human-seat-stale", "The local book or selected claim has changed.", "Reread the ledger and signing identity; no automatic new claim was made."}
	humanSeatOther       = problem{"human-seat-not-yours", "This claim does not belong to the selected local signing identity.", "Open it from your own signing seat and the verified original ticket."}
	humanSeatAlias       = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{M}\p{N}_ -]{0,23}$`)
	humanSeatTicket      = regexp.MustCompile(`^[a-z0-9.]{1,96}$`)
)

func humanSeatID(s string) bool { return len(s) == 48 && lowerHex.MatchString(s) }

func humanSeatTask(task string) bool { return valid(task) && residenceTask(task) == task }

func humanSeatName(s string) bool {
	return humanSeatAlias.MatchString(s) && s == strings.TrimSpace(s) && residenceName(s) == s && !containsIntakeCredential(s) &&
		!strings.EqualFold(s, "human") && !strings.EqualFold(s, moveInFamily) && s != moveInBy && s != moveInPermission
}

func (l *localResidence) handleHumanSeat(w http.ResponseWriter, r *http.Request) (Row, int, error) {
	if l == nil {
		return nil, http.StatusNotFound, humanSeatUnavailable
	}
	action := strings.TrimPrefix(r.URL.Path, humanSeatRoute)
	method := http.MethodPost
	switch action {
	case "":
		method = http.MethodGet
	case "/enroll", "/claim", "/resume", "/submit", "/release-preview", "/release":
	default:
		return nil, http.StatusNotFound, bad("Unknown local signing operation.")
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		return nil, http.StatusMethodNotAllowed, bad("Use GET to read local signing information and POST for explicit operations.")
	}
	if method == http.MethodGet {
		query, err := url.ParseQuery(r.URL.RawQuery)
		seat := query.Get("seat")
		if err != nil || r.ContentLength != 0 || len(query["id"]) != 1 || len(query["seat"]) > 1 ||
			len(query) > 1 && (len(query) != 2 || !humanSeatID(seat)) {
			return nil, http.StatusBadRequest, bad("Specify a local book; you may also include one local signing seat.")
		}
		if query.Get("id") != l.ID {
			return nil, http.StatusNotFound, humanSeatUnavailable
		}
		return l.readHumanSeats(r.Context(), seat)
	}
	maxRequest := int64(4 << 10)
	if action == "/submit" {
		maxRequest += int64(base64.StdEncoding.EncodedLen(humanSeatMaxBody))
	}
	content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.URL.RawQuery != "" || content != "application/json" {
		return nil, http.StatusBadRequest, bad("Local signing operations accept only a JSON request body.")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequest))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		if action == "/submit" {
			return nil, http.StatusRequestEntityTooLarge, humanSeatBodySize
		}
		return nil, http.StatusRequestEntityTooLarge, bad("Local signing request is limited to 4 KiB.")
	}
	input := humanSeatInput{}
	if err != nil || !input.decode(action, raw) {
		return nil, http.StatusBadRequest, bad("Local signing request fields do not match.")
	}
	if input.ID != l.ID {
		return nil, http.StatusNotFound, humanSeatUnavailable
	}
	if action == "/release-preview" || action == "/release" {
		return l.authorizeHumanSeat(r.Context(), action, input)
	}
	return l.changeHumanSeat(r.Context(), action, input)
}

type humanSeatInput struct {
	ID       string `json:"id"`
	Digest   string `json:"digest"`
	Name     string `json:"name,omitempty"`
	Seat     string `json:"seat,omitempty"`
	Task     string `json:"task,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
	ClaimRef oh.Ref `json:"claimRef,omitempty"`
	Body     string `json:"body,omitempty"`
	Choice   string `json:"choice,omitempty"`
	Consent  string `json:"consent,omitempty"`
}

func (input *humanSeatInput) decode(action string, raw []byte) bool {
	fields := residenceObject(raw)
	if fields == nil || !utf8.Valid(raw) || strict(raw, input) != nil || !residenceRef(input.ID) || !moveInDigest(input.Digest) {
		return false
	}
	if action == "/enroll" {
		return len(fields) == 3 && humanSeatName(input.Name)
	}
	if action == "/release-preview" || action == "/release" {
		if fields["choice"] == nil || input.Choice != "human" && input.Choice != "human+qwen" {
			return false
		}
		if action == "/release-preview" {
			return len(fields) == 3
		}
		return len(fields) == 4 && fields["consent"] != nil && humanSeatID(input.Consent)
	}
	if !humanSeatID(input.Seat) || !humanSeatTask(input.Task) {
		return false
	}
	if action == "/submit" {
		return len(fields) == 6 && fields["body"] != nil && displayRef(input.ClaimRef) != ""
	}
	if len(fields) != 5 {
		return false
	}
	if action == "/claim" {
		return humanSeatTicket.MatchString(input.Ticket)
	}
	return displayRef(input.ClaimRef) != ""
}

func humanSeatRelease(snapshot oh.Snapshot) string {
	if !resident.OrdinaryMaterialWork(snapshot) {
		return "not-ordinary-material"
	}
	switch existingVolumeRelease(snapshot, "human") {
	case releaseAllowed:
		return ""
	case releaseInapplicable:
		return "human-not-released"
	default:
		return "not-released"
	}
}

func humanMaterial(q oh.Question) bool {
	return resident.OnlyMaterial(q) && displayRef(q.Material) != "" && q.MaterialChecker == ""
}

func (l *localResidence) readHumanSeats(ctx context.Context, selected string) (Row, int, error) {
	snapshot, _, empty, err := l.openLocal(ctx)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	seats := []Row{}
	view := Row{"v": 1, "ok": true, "type": "human-seat", "id": l.ID, "digest": snapshot.Digest, "canClaim": false, "seats": seats}
	view["canRelease"] = humanSeatOnWindows && humanReleaseBlock(snapshot) == ""
	if reason := humanSeatRelease(snapshot); reason != "" {
		view["reason"] = reason
		return view, http.StatusOK, nil
	}
	if empty || l.checkPath() != nil {
		return nil, http.StatusUnprocessableEntity, humanSeatUnavailable
	}
	physical, closeVolume, err := pinHumanSeatVolume(l.dir, false)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	defer closeVolume()
	snapshot, _, _, err = l.openLocal(ctx)
	if err != nil || humanSeatRelease(snapshot) != "" {
		return nil, http.StatusConflict, humanSeatStale
	}
	view["digest"] = snapshot.Digest
	path, binding, err := l.humanSeatFile(physical, snapshot)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	state, err := readHumanSeatState(path, binding)
	if err != nil {
		return nil, http.StatusUnprocessableEntity, err
	}
	return humanSeatList(view, snapshot, state, selected)
}

func humanSeatList(view Row, snapshot oh.Snapshot, state humanSeatState, selected string) (Row, int, error) {
	seats := []Row{}
	for _, seat := range state.Seats {
		row := seat.view()
		held, _ := locateHumanClaim(snapshot, seat)
		if held.nonManual {
			row["nonManualHold"] = true
		} else if held.ref != "" {
			row["held"] = Row{"task": held.row.Task, "step": held.step, "ref": held.ref, "claimRef": held.row.ClaimRef}
		}
		seats = append(seats, row)
	}
	view["seats"] = seats
	if state.Last != "" {
		view["lastSeat"] = state.Last
		if humanSeatTask(state.Task) {
			view["lastTask"] = state.Task
		}
	}
	if snapshot.IntakeClosed() {
		view["reason"] = "intake-closed"
		return view, http.StatusOK, nil
	}
	view["canClaim"] = true
	if selected == "" {
		return view, http.StatusOK, nil
	}
	seat, ok := state.seat(selected)
	if !ok {
		return nil, http.StatusNotFound, humanSeatOther
	}
	if position, held := locateHumanClaim(snapshot, seat); held {
		view["canClaim"], view["reason"] = false, "already-holding"
		if position.nonManual {
			view["reason"] = "non-manual-claim"
		}
		return view, http.StatusOK, nil
	}
	choices := []Row{}
	for _, choice := range resident.ClaimChoices(snapshot, seat.actor()) {
		current, ok := snapshot.RowAt(len(snapshot.Log), choice.Task)
		if ok && humanSeatTask(choice.Task) && humanMaterial(current.Question) && humanSeatTicket.MatchString(choice.Ticket) {
			// Hint is free-form question text; use the existing safe ledger view instead.
			choices = append(choices, Row{"task": choice.Task, "hint": "", "ticket": choice.Ticket})
		}
	}
	view["choices"] = choices
	return view, http.StatusOK, nil
}
