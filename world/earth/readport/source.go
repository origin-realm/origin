package readport

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth"
	"github.com/origin-realm/origin/world/earth/model"
)

const Protocol = "origin.earth.read/1"

type World struct {
	ID   string `json:"id"`
	Run  string `json:"run"`
	Hash string `json:"content_hash"`
}

// Snapshot is an already verified, immutable prefix. Read operations are
// bound to that prefix, even after the separate writer advances. The opener
// must not expose mutable simulation state or an open native moment.
type Snapshot struct {
	World        World
	Coordinates  earth.Coordinates
	Source       earth.Source
	HeadDay      int
	DayRef       func(day int) (stateSHA256 string, anchor chronos.PrefixAnchor, err error)
	Read         func(day int) (earth.Frame, error)
	ReadWithFlux func(day int) (earth.Frame, []Flux, error)
	CellAt       func(day, row, col int) (earth.CellRead, *Flux, error)
}

type cut struct {
	Day         int                  `json:"day"`
	Sec         int                  `json:"sec"`
	Clock       int64                `json:"clock_seconds"`
	Calendar    earth.Calendar       `json:"calendar"`
	StateSHA256 string               `json:"state_sha256"`
	Anchor      chronos.PrefixAnchor `json:"anchor"`
}

func (s Snapshot) cut(day int) (cut, error) {
	digest, anchor, err := s.DayRef(day)
	if err != nil {
		return cut{}, err
	}
	raw, err := hex.DecodeString(digest)
	if err != nil || len(raw) != 32 || anchor.Position == 0 || anchor.PrefixRoot == "" || anchor.PayloadDigest == "" {
		return cut{}, fmt.Errorf("day %d has no verified digest and native cut", day)
	}
	return cut{Day: day, Clock: int64(day) * model.SecondsPerDay, Calendar: cutCalendar(day), StateSHA256: digest, Anchor: anchor}, nil
}

type grid struct {
	ID              string `json:"id"`
	Rows            int    `json:"rows"`
	Cols            int    `json:"cols"`
	Lat0            int32  `json:"lat0_mdeg"`
	Lon0            int32  `json:"lon0_mdeg"`
	DLat            int32  `json:"dlat_mdeg"`
	DLon            int32  `json:"dlon_mdeg"`
	Order           string `json:"order"`
	Layout          string `json:"layout"`
	Parent          string `json:"parent,omitempty"`
	ChildrenPerSide int    `json:"children_per_side,omitempty"`
}

func globeGrid(c earth.Coordinates) (grid, error) {
	g := grid{Rows: c.Rows, Cols: c.Cols, DLat: c.LatitudeStepMilliDeg, DLon: c.LongitudeStepMilliDeg,
		Lat0: c.SouthEdgeMilliDeg + c.LatitudeStepMilliDeg/2, Lon0: c.WestEdgeMilliDegEast + c.LongitudeStepMilliDeg/2,
		Order: "south-to-north,east-from-0", Layout: "row-major"}
	switch {
	case g.Rows == 36 && g.Cols == 72:
		g.ID = "g0"
	case g.Rows == 360 && g.Cols == 720:
		g.ID, g.Parent, g.ChildrenPerSide = "g1", "g0", 10
	default:
		return grid{}, fmt.Errorf("unsupported whole-earth grid: %d by %d", g.Rows, g.Cols)
	}
	if c.SouthEdgeMilliDeg != -90_000 || c.WestEdgeMilliDegEast != 0 ||
		int(g.DLat)*g.Rows != 180_000 || int(g.DLon)*g.Cols != 360_000 {
		return grid{}, fmt.Errorf("unexpected native coordinates for %s", g.ID)
	}
	return g, nil
}

type status struct {
	State string `json:"state"`
	Mode  string `json:"mode"`
	Head  *cut   `json:"head,omitempty"`
	Pace  *pace  `json:"pace,omitempty"`
}

type pace struct {
	SecondsPerSecond float64 `json:"world_seconds_per_second"`
	DaysPerSecond    float64 `json:"days_per_second"`
}

type ready struct {
	snapshot Snapshot
	grid     grid
	head     cut
	layers   []layer
}

// catalog broadcasts only transitions, so an SSE connection cannot cause a
// simulation step, block the publisher, or hold a writer handle open.
type catalog struct {
	lock    sync.Mutex
	current *ready
	state   string
	pace    *pace
	changed chan struct{}
}

func newCatalog() *catalog { return &catalog{state: "verifying", changed: make(chan struct{})} }

func (c *catalog) get() (*ready, status, <-chan struct{}) {
	c.lock.Lock()
	defer c.lock.Unlock()
	result := status{State: c.state, Mode: "observe", Pace: c.pace}
	if c.pace != nil {
		result.Mode = "run"
	}
	if c.current != nil {
		head := c.current.head
		result.Head = &head
	}
	return c.current, result, c.changed
}

func (c *catalog) setPace(rate float64) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.pace = &pace{SecondsPerSecond: rate, DaysPerSecond: rate / float64(model.SecondsPerDay)}
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *catalog) update(state string, snapshot *ready) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.state == state && (snapshot == nil || c.current == snapshot) {
		return
	}
	c.state = state
	if snapshot != nil {
		c.current = snapshot
	}
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *catalog) publish(s Snapshot) error {
	if s.HeadDay < 0 || s.DayRef == nil || s.Read == nil || s.ReadWithFlux == nil || s.CellAt == nil ||
		s.World.ID == "" || s.World.Run == "" || s.World.Hash == "" {
		return fmt.Errorf("incomplete native read snapshot")
	}
	g, err := globeGrid(s.Coordinates)
	if err != nil {
		return err
	}
	head, err := s.cut(s.HeadDay)
	if err != nil {
		return err
	}
	old, _, _ := c.get()
	if old != nil {
		if s.World != old.snapshot.World || g != old.grid || s.HeadDay < old.head.Day {
			return fmt.Errorf("configured archive identity or committed extent changed")
		}
		prior, err := s.cut(old.head.Day)
		if err != nil || prior != old.head {
			return fmt.Errorf("configured archive does not extend its published native cut")
		}
		if s.HeadDay == old.head.Day {
			c.update("ready", old)
			return nil
		}
	}
	c.update("ready", &ready{snapshot: s, grid: g, head: head, layers: layersFor(s, g.ID)})
	return nil
}

type logStamp struct {
	size int64
	time time.Time
}

func watch(ctx context.Context, c *catalog, archive string, open func() (Snapshot, error), report func(error)) {
	// File facts are only a hint to re-verify, never the read authority.
	var last [3]logStamp
	var retry time.Time
	var previousError string
	checked := false
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		var stamps [3]logStamp
		for i, name := range [...]string{"aion.json", "moments.jsonl", "world.jsonl"} {
			stat, err := os.Stat(filepath.Join(archive, name))
			if err == nil {
				stamps[i] = logStamp{size: stat.Size(), time: stat.ModTime()}
			}
		}
		if !checked || stamps != last || (!retry.IsZero() && !time.Now().Before(retry)) {
			last, checked = stamps, true
			c.update("verifying", nil)
			snapshot, err := open()
			if err == nil {
				err = c.publish(snapshot)
			}
			if err != nil {
				c.update("unavailable", nil)
				// A file may be temporarily in use even after its last append;
				// another process releasing it does not change size or mtime.
				retry = time.Now().Add(5 * time.Second)
				if message := err.Error(); message != previousError {
					report(err)
					previousError = message
				}
			} else {
				retry = time.Time{}
				previousError = ""
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

var monthLengths = [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

func cutCalendar(day int) earth.Calendar {
	offset := max(0, day-1)
	within := offset%365 + 1
	calendar := earth.Calendar{Name: "365-day", Year: offset/365 + 1, DayOfYear: within}
	for month, length := range monthLengths {
		if within <= length {
			calendar.Month, calendar.DayOfMonth = month+1, within
			return calendar
		}
		within -= length
	}
	panic("invalid calendar lengths")
}
