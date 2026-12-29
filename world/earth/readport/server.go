package readport

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/origin-realm/origin/world/earth"
	"github.com/origin-realm/origin/world/earth/model"
)

const route = "/earth/v1/"

type server struct {
	host    string
	catalog *catalog
	static  http.Handler
	jobs    chan struct{}
	cache   *fieldCache
	report  func(error)
}

func newServer(host string, c *catalog, static http.Handler, report func(error)) *server {
	return &server{host: host, catalog: c, static: static, jobs: make(chan struct{}, 1), cache: newFieldCache(), report: report}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || peer != "127.0.0.1" || r.Host != s.host || !sameOrigin(r, s.host) {
		refuse(w, http.StatusForbidden, "unknown")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		refuse(w, http.StatusMethodNotAllowed, "unsupported-method")
		return
	}
	switch r.URL.Path {
	case route + "meta":
		s.meta(w, r)
	case route + "field":
		s.field(w, r)
	case route + "cell":
		s.cell(w, r)
	case route + "events":
		s.events(w, r)
	case route + "tiles":
		s.tiles(w, r)
	default:
		if strings.HasPrefix(r.URL.Path, "/earth/") || r.URL.Path == "/earth" {
			refuse(w, http.StatusNotFound, "unknown")
		} else if s.static != nil {
			s.static.ServeHTTP(w, r)
		} else if r.URL.Path == "/" {
			jsonResponse(w, http.StatusOK, map[string]string{"read": Protocol, "meta": route + "meta"})
		} else {
			refuse(w, http.StatusNotFound, "unknown")
		}
	}
}

func sameOrigin(r *http.Request, host string) bool {
	origin := r.Header.Values("Origin")
	if len(origin) > 1 || (len(origin) == 1 && origin[0] != "http://"+host) {
		return false
	}
	site := r.Header.Values("Sec-Fetch-Site")
	return len(site) == 0 || (len(site) == 1 && (site[0] == "same-origin" || site[0] == "none"))
}

func jsonResponse(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func refuse(w http.ResponseWriter, code int, name string) {
	jsonResponse(w, code, map[string]string{"refusal": name})
}

func busy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	refuse(w, http.StatusServiceUnavailable, "busy-recomputing")
}

func (s *server) takeSeek(ctx context.Context) func() {
	if ctx.Err() != nil {
		return nil
	}
	select {
	case s.jobs <- struct{}{}:
		return func() { <-s.jobs }
	default:
		return nil
	}
}

func (s *server) failure(w http.ResponseWriter, err error) {
	s.report(err)
	refuse(w, http.StatusServiceUnavailable, "archive-unavailable")
}

func query(w http.ResponseWriter, r *http.Request, allowed ...string) (url.Values, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		refuse(w, http.StatusBadRequest, "unknown")
		return nil, false
	}
	for key, values := range q {
		known := false
		for _, name := range allowed {
			known = known || name == key
		}
		if !known || len(values) != 1 || values[0] == "" {
			refuse(w, http.StatusBadRequest, "unknown")
			return nil, false
		}
	}
	return q, true
}

func (s *server) available(w http.ResponseWriter) (*ready, status) {
	r, st, _ := s.catalog.get()
	if r == nil {
		if st.State == "verifying" {
			busy(w)
		} else {
			refuse(w, http.StatusServiceUnavailable, "archive-unavailable")
		}
	}
	return r, st
}

func (s *server) meta(w http.ResponseWriter, r *http.Request) {
	if _, ok := query(w, r); !ok {
		return
	}
	current, st := s.available(w)
	if current == nil {
		return
	}
	metadata := make([]layerMeta, 0, len(current.layers))
	fields := make(map[string]cellMeta, len(current.layers))
	for _, layer := range current.layers {
		metadata = append(metadata, layer.meta)
		fields[layer.meta.CellField] = layer.exact
	}
	jsonResponse(w, http.StatusOK, map[string]any{
		"read": Protocol, "world": current.snapshot.World,
		"calendar": map[string]any{"name": "365-day", "days_per_year": 365, "month_lengths": monthLengths,
			"seconds_per_day": model.SecondsPerDay, "day_zero": "initial", "positive_days": "end-of-day"},
		"grids": []grid{current.grid}, "grid_relationship": map[string]any{"parent": "g0", "child": "g1", "children_per_side": 10},
		"layers": metadata, "cell_fields": fields, "sources": current.snapshot.Source,
		"head": current.head, "status": st,
		"tiles_enabled":  current.snapshot.Coordinates.DynamicExpansionEnabled,
		"network_writes": false,
	})
}

func chooseCut(w http.ResponseWriter, q url.Values, current *ready) (cut, bool) {
	if sec := q.Get("sec"); sec != "" && sec != "0" {
		offset, err := strconv.ParseInt(sec, 10, 32)
		if err != nil {
			refuse(w, http.StatusBadRequest, "unknown")
			return cut{}, false
		}
		if offset != 0 {
			refuse(w, http.StatusUnprocessableEntity, "unsupported-at-this-resolution")
			return cut{}, false
		}
	}
	value := q.Get("day")
	if value == "" || value == "head" {
		return current.head, true
	}
	day, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		refuse(w, http.StatusBadRequest, "unknown")
		return cut{}, false
	}
	if day < 0 || day > int64(current.head.Day) {
		refuse(w, http.StatusNotFound, "not-committed")
		return cut{}, false
	}
	selected, err := current.snapshot.cut(int(day))
	if err != nil {
		refuse(w, http.StatusServiceUnavailable, "archive-unavailable")
		return cut{}, false
	}
	return selected, true
}

func chooseGrid(w http.ResponseWriter, request string, current *ready) bool {
	if request == "" || request == current.grid.ID {
		return true
	}
	switch {
	case request == "g0" || request == "g1":
		refuse(w, http.StatusUnprocessableEntity, "unsupported-at-this-resolution")
	case strings.HasPrefix(request, "t:") && len(request) > 2 && len(request) <= 16:
		refuse(w, http.StatusNotFound, "not-materialized")
	default:
		refuse(w, http.StatusBadRequest, "unknown")
	}
	return false
}

func chooseLayers(w http.ResponseWriter, request string, current *ready) ([]layer, bool) {
	if request == "all" {
		return current.layers, true
	}
	if request == "" {
		request = "t_air,sea_ice,plant_live"
	}
	ids := strings.Split(request, ",")
	if len(ids) > len(current.layers) {
		refuse(w, http.StatusBadRequest, "unknown")
		return nil, false
	}
	available := make(map[string]layer, len(current.layers))
	for _, l := range current.layers {
		available[l.meta.ID] = l
	}
	layers := make([]layer, 0, len(ids))
	for _, id := range ids {
		l, found := available[id]
		if !found {
			refuse(w, http.StatusBadRequest, "unknown")
			return nil, false
		}
		delete(available, id) // a repeated layer is not a second column
		layers = append(layers, l)
	}
	return layers, true
}

func (s *server) field(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r, "grid", "day", "sec", "layers")
	if !ok {
		return
	}
	current, _ := s.available(w)
	if current == nil || !chooseGrid(w, q.Get("grid"), current) {
		return
	}
	selected, ok := chooseCut(w, q, current)
	if !ok {
		return
	}
	layers, ok := chooseLayers(w, q.Get("layers"), current)
	if !ok {
		return
	}
	var ids []string
	wantsFlux := false
	for _, l := range layers {
		ids = append(ids, l.meta.ID)
		wantsFlux = wantsFlux || l.readFlux != nil
	}
	key := fieldKey{cut: selected, layers: strings.Join(ids, ",")}
	data := s.cache.get(key)
	if data == nil {
		var err error
		data, err = s.project(r, current, key, layers, wantsFlux)
		if r.Context().Err() != nil {
			return
		}
		if err != nil {
			s.failure(w, err)
			return
		}
		if data == nil {
			busy(w)
			return
		}
	}
	if r.Context().Err() != nil {
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("X-Earth-Cut-Position", strconv.FormatUint(uint64(selected.Anchor.Position), 10))
	w.Header().Set("X-Earth-State-SHA256", selected.StateSHA256)
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	_, _ = w.Write(data)
}

func (s *server) project(r *http.Request, current *ready, key fieldKey, layers []layer, wantsFlux bool) ([]byte, error) {
	release := s.takeSeek(r.Context())
	if release == nil {
		return nil, nil
	}
	defer release()
	if data := s.cache.get(key); data != nil {
		return data, nil
	}
	var frame earth.Frame
	var flux []Flux
	var err error
	if wantsFlux && key.cut.Day != 0 {
		frame, flux, err = current.snapshot.ReadWithFlux(key.cut.Day)
		if err == nil && len(flux) != len(frame.Cells) {
			err = fmt.Errorf("native day %d lacks its complete cell flux", key.cut.Day)
		}
	} else {
		frame, err = current.snapshot.Read(key.cut.Day)
	}
	if r.Context().Err() != nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := checkFrame(frame, current, key.cut); err != nil {
		return nil, err
	}
	data, err := encodeField(frame, flux, current.grid.ID, layers)
	if err == nil {
		s.cache.add(key, data)
	}
	return data, err
}

func checkFrame(frame earth.Frame, current *ready, selected cut) error {
	if frame.Day != selected.Day || frame.StateSHA256 != selected.StateSHA256 || frame.ClockSeconds != selected.Clock ||
		frame.CutAnchor != selected.Anchor || frame.Calendar != selected.Calendar || frame.Coordinates != current.snapshot.Coordinates ||
		frame.Source.InputSHA256 != current.snapshot.Source.InputSHA256 || len(frame.Cells) != current.grid.Rows*current.grid.Cols {
		return fmt.Errorf("recomputed frame does not match verified native day %d", selected.Day)
	}
	return nil
}

func (s *server) cell(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r, "grid", "day", "sec", "row", "col")
	if !ok {
		return
	}
	current, _ := s.available(w)
	if current == nil || !chooseGrid(w, q.Get("grid"), current) {
		return
	}
	selected, ok := chooseCut(w, q, current)
	if !ok {
		return
	}
	row, rowErr := strconv.Atoi(q.Get("row"))
	col, colErr := strconv.Atoi(q.Get("col"))
	g := current.grid
	if rowErr != nil || colErr != nil || row < 0 || row >= g.Rows || col < 0 || col >= g.Cols {
		refuse(w, http.StatusBadRequest, "unknown")
		return
	}
	release := s.takeSeek(r.Context())
	if release == nil {
		if r.Context().Err() == nil {
			busy(w)
		}
		return
	}
	defer release()
	value, flux, err := current.snapshot.CellAt(selected.Day, row, col)
	if r.Context().Err() != nil {
		return
	}
	if err == nil && (selected.Day == 0) != (flux == nil) {
		err = fmt.Errorf("native cell interval availability disagrees with day %d", selected.Day)
	}
	if err == nil && (value.Row != row || value.Col != col || value.LatitudeMilliDeg != g.Lat0+int32(row)*g.DLat || value.LongitudeMilliDegEast != g.Lon0+int32(col)*g.DLon) {
		err = fmt.Errorf("native cell coordinates disagree with declared grid")
	}
	if err != nil {
		s.failure(w, err)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(15 * time.Second))
	jsonResponse(w, http.StatusOK, struct {
		cut
		Grid      string         `json:"grid"`
		Row       int            `json:"row"`
		Col       int            `json:"col"`
		Latitude  int32          `json:"latitude_millideg"`
		Longitude int32          `json:"longitude_millideg_east"`
		Values    map[string]any `json:"values"`
	}{selected, g.ID, row, col, value.LatitudeMilliDeg, value.LongitudeMilliDegEast, exactValues(current.layers, &value, flux)})
}

func (s *server) tiles(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r, "day", "sec")
	if !ok {
		return
	}
	current, _ := s.available(w)
	if current == nil {
		return
	}
	selected, ok := chooseCut(w, q, current)
	if !ok {
		return
	}
	if current.snapshot.Coordinates.DynamicExpansionEnabled {
		refuse(w, http.StatusUnprocessableEntity, "unsupported-at-this-resolution")
		return
	}
	jsonResponse(w, http.StatusOK, struct {
		cut
		Tiles []any `json:"tiles"`
	}{selected, []any{}})
}

func (s *server) events(w http.ResponseWriter, r *http.Request) {
	q, ok := query(w, r, "after")
	if !ok {
		return
	}
	current, _ := s.available(w)
	if current == nil {
		return
	}
	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = q.Get("after")
	}
	lastDay, ok := findCursor(cursor, current)
	if !ok {
		refuse(w, http.StatusBadRequest, "unknown")
		return
	}
	if _, ok := w.(http.Flusher); !ok {
		refuse(w, http.StatusInternalServerError, "stream-unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	controller := http.NewResponseController(w)
	keepalive := time.NewTicker(4 * time.Second)
	defer keepalive.Stop()
	defer controller.SetWriteDeadline(time.Time{})
	lastStatus := status{}
	for {
		current, st, changed := s.catalog.get()
		if st.State != lastStatus.State || st.Mode != lastStatus.Mode || *st.Head != valueOf(lastStatus.Head) {
			if err := sendEvent(w, controller, "status", "", st); err != nil {
				return
			}
			lastStatus = st
		}
		for day := lastDay + 1; day <= current.head.Day; day++ {
			selected, err := current.snapshot.cut(day)
			if err != nil {
				return
			}
			id := strconv.FormatUint(uint64(selected.Anchor.Position), 10)
			if err := sendEvent(w, controller, "day", id, selected); err != nil {
				return
			}
			lastDay = day
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-keepalive.C:
			_, currentStatus, _ := s.catalog.get()
			if err := sendEvent(w, controller, "status", "", currentStatus); err != nil {
				return
			}
			lastStatus = currentStatus
		}
	}
}

func valueOf(c *cut) cut {
	if c == nil {
		return cut{}
	}
	return *c
}

func findCursor(value string, current *ready) (int, bool) {
	if value == "" {
		return current.head.Day - 1, true
	}
	if value == "0" {
		return -1, true
	}
	position, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, false
	}
	day := sort.Search(current.head.Day+1, func(i int) bool {
		_, anchor, err := current.snapshot.DayRef(i)
		return err != nil || uint64(anchor.Position) >= position
	})
	if day > current.head.Day {
		return 0, false
	}
	_, anchor, err := current.snapshot.DayRef(day)
	return day, err == nil && uint64(anchor.Position) == position
}

func sendEvent(w http.ResponseWriter, ctrl *http.ResponseController, name, cursor string, value any) error {
	_ = ctrl.SetWriteDeadline(time.Now().Add(10 * time.Second))
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if cursor != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", cursor); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data); err != nil {
		return err
	}
	return ctrl.Flush()
}

type fieldKey struct {
	cut    cut
	layers string
}

type cacheEntry struct {
	key  fieldKey
	data []byte
}

const fieldCacheBytes = 64 << 20

type fieldCache struct {
	lock  sync.Mutex
	bytes int
	order *list.List
	keys  map[fieldKey]*list.Element
}

func newFieldCache() *fieldCache {
	return &fieldCache{order: list.New(), keys: make(map[fieldKey]*list.Element)}
}

func (c *fieldCache) get(key fieldKey) []byte {
	c.lock.Lock()
	defer c.lock.Unlock()
	if entry := c.keys[key]; entry != nil {
		c.order.MoveToFront(entry)
		return entry.Value.(cacheEntry).data
	}
	return nil
}

func (c *fieldCache) add(key fieldKey, frame []byte) {
	if len(frame) > fieldCacheBytes {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	for c.bytes+len(frame) > fieldCacheBytes {
		old := c.order.Back()
		entry := old.Value.(cacheEntry)
		delete(c.keys, entry.key)
		c.order.Remove(old)
		c.bytes -= len(entry.data)
	}
	c.keys[key] = c.order.PushFront(cacheEntry{key: key, data: frame})
	c.bytes += len(frame)
}
