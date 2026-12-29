package earth

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
)

// ReadInfo identifies the session's complete native archive head. Only an
// attached native pace writer can extend that head; other writes do not.
type ReadInfo struct {
	AionID          string               `json:"aion_id"`
	WorldHash       spec.Hash            `json:"world_hash"`
	RunID           spec.RunID           `json:"run_id"`
	Coordinates     Coordinates          `json:"coordinates"`
	Source          Source               `json:"source"`
	HeadDay         int                  `json:"head_day"`
	HeadStateSHA256 string               `json:"head_state_sha256"`
	HeadAnchor      chronos.PrefixAnchor `json:"head_anchor"`
}

// CellFlux contains the production integrator's actual transfers for one day.
// RunoffInKg is the separately routed arrival, not a second precipitation flow.
type CellFlux struct {
	AbsorbedSW model.Energy    `json:"absorbed_sw_j"`
	OutgoingLW model.Energy    `json:"outgoing_lw_j"`
	Water      model.WaterFlux `json:"water"`
	RunoffInKg int64           `json:"runoff_in_kg"`
	Flora      model.FloraFlux `json:"flora"`
}

type CellDetail struct {
	CellRead
	Flux *CellFlux `json:"flux"`
}

// ReadSession owns one bounded simulation workspace and immutable verified
// receipts, not a journal writer or a cache of historical whole-world frames.
// Calls serialize seeks separately from short head publications. Every returned
// value is independently owned and belongs to one complete head snapshot.
type ReadSession struct {
	mu            sync.Mutex
	headMu        sync.Mutex
	sim           *simulation
	history       native.History
	info          ReadInfo
	checkpointDir string
	pacing        bool
	updates       chan struct{}
}

type readSnapshot struct {
	history native.History
	info    ReadInfo
}

// Published entries are immutable. Copying the slice headers under headMu is
// enough: publishing appends entries, never overwrites an existing cut.
func (s *ReadSession) snapshot() readSnapshot {
	s.headMu.Lock()
	defer s.headMu.Unlock()
	return readSnapshot{history: s.history, info: s.info}
}

func (r Runner) OpenReadSession() (*ReadSession, error) {
	a, err := r.open(-1, false)
	if err != nil {
		return nil, err
	}
	history, err := a.native.Verify()
	if err != nil {
		return nil, err
	}
	if len(history.Cuts) != len(history.Days)+1 {
		return nil, errors.New("earth: verified snapshot has incomplete day anchors")
	}
	last := history.Initial
	if len(history.Days) > 0 {
		last = history.Days[len(history.Days)-1]
	}
	if !reflect.DeepEqual(a.sim.receipt, last) {
		return nil, errors.New("earth: verified head differs from reconstructed state")
	}
	return &ReadSession{
		sim: a.sim, history: history, checkpointDir: filepath.Join(a.out, checkpointDirectory),
		updates: make(chan struct{}),
		info: ReadInfo{AionID: history.AionID, WorldHash: history.WorldHash, RunID: history.RunID,
			Coordinates: coordinatesFor(a.sim.input.Grid), Source: readSourceCopy(a.source), HeadDay: last.Day,
			HeadStateSHA256: last.StateSHA256, HeadAnchor: history.Head},
	}, nil
}

func readSourceCopy(source Source) Source {
	source.Inputs = slices.Clone(source.Inputs)
	for index := range source.Inputs {
		source.Inputs[index].Shape = slices.Clone(source.Inputs[index].Shape)
	}
	source.JointInputs = slices.Clone(source.JointInputs)
	for index := range source.JointInputs {
		source.JointInputs[index].Shape = slices.Clone(source.JointInputs[index].Shape)
	}
	return source
}

func (s *ReadSession) Info() ReadInfo {
	if s == nil {
		return ReadInfo{}
	}
	info := s.snapshot().info
	info.Source = readSourceCopy(info.Source)
	return info
}

func (snapshot readSnapshot) receipt(day int) (model.DayReceipt, error) {
	if day < 0 || day > snapshot.info.HeadDay {
		return model.DayReceipt{}, fmt.Errorf("earth: read day %d is outside the committed snapshot", day)
	}
	if day == 0 {
		return snapshot.history.Initial, nil
	}
	return snapshot.history.Days[day-1], nil
}

func (s *ReadSession) DayRef(day int) (string, chronos.PrefixAnchor, error) {
	if s == nil {
		return "", chronos.PrefixAnchor{}, errors.New("earth: missing read session")
	}
	snapshot := s.snapshot()
	receipt, err := snapshot.receipt(day)
	if err != nil {
		return "", chronos.PrefixAnchor{}, err
	}
	return receipt.StateSHA256, snapshot.history.Cuts[day], nil
}

func (s *ReadSession) Read(day int) (Frame, error) {
	frame, _, err := s.read(day, false)
	return frame, err
}

func (s *ReadSession) ReadWithFlux(day int) (Frame, []CellFlux, error) {
	return s.read(day, true)
}

func (s *ReadSession) read(day int, withFlux bool) (Frame, []CellFlux, error) {
	if s == nil {
		return Frame{}, nil, errors.New("earth: missing read session")
	}
	snapshot := s.snapshot()
	if _, err := snapshot.receipt(day); err != nil {
		return Frame{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.seek(day, snapshot); err != nil {
		return Frame{}, nil, err
	}
	cells, err := s.sim.capture(day)
	if err != nil {
		return Frame{}, nil, err
	}
	frame := s.frame(day, cells, snapshot)
	if !withFlux || day == 0 {
		return frame, nil, nil
	}
	incoming := make([]int64, len(s.sim.current))
	for index, cell := range s.sim.input.Grid.Cells {
		flow := s.sim.daily[index].Water.Flux.RunoffKg
		if flow == 0 {
			continue
		}
		if cell.RunoffTo < 0 || cell.RunoffTo >= len(incoming) || flow < 0 || incoming[cell.RunoffTo] > math.MaxInt64-flow {
			return Frame{}, nil, errors.New("earth: invalid routed flux in verified day")
		}
		incoming[cell.RunoffTo] += flow
	}
	flux := make([]CellFlux, len(incoming))
	for index := range flux {
		flux[index] = s.flux(index, incoming[index])
	}
	return frame, flux, nil
}

func (s *ReadSession) frame(day int, cells []CellRead, snapshot readSnapshot) Frame {
	receipt, _ := snapshot.receipt(day)
	return Frame{Schema: "soliii.globe.read.v1", Day: day, Calendar: calendarFor(day), ClockSeconds: int64(day) * model.SecondsPerDay,
		Coordinates: snapshot.info.Coordinates, Source: readSourceCopy(snapshot.info.Source), StateSHA256: receipt.StateSHA256,
		CutAnchor: snapshot.history.Cuts[day], VerifiedArchiveHead: snapshot.history.Head, Cells: cells}
}

func (s *ReadSession) flux(index int, incoming int64) CellFlux {
	daily := s.sim.daily[index]
	return CellFlux{AbsorbedSW: daily.Heat.AbsorbedSW, OutgoingLW: daily.Heat.OutgoingLW, Water: daily.Water.Flux, RunoffInKg: incoming, Flora: daily.Flora.Flux}
}

func (s *ReadSession) CellAt(day, row, col int) (CellDetail, error) {
	if s == nil {
		return CellDetail{}, errors.New("earth: missing read session")
	}
	snapshot := s.snapshot()
	if _, err := snapshot.receipt(day); err != nil {
		return CellDetail{}, err
	}
	grid := snapshot.info.Coordinates
	if row < 0 || row >= grid.Rows || col < 0 || col >= grid.Cols {
		return CellDetail{}, fmt.Errorf("earth: cell (%d,%d) is outside the snapshot grid", row, col)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.seek(day, snapshot); err != nil {
		return CellDetail{}, err
	}
	index := row*grid.Cols + col
	cell, err := s.sim.captureOne(day, index)
	if err != nil {
		return CellDetail{}, err
	}
	result := CellDetail{CellRead: cell}
	if day == 0 {
		return result, nil
	}
	var incoming int64
	for from, source := range s.sim.input.Grid.Cells {
		if source.RunoffTo == index {
			flow := s.sim.daily[from].Water.Flux.RunoffKg
			if flow < 0 || incoming > math.MaxInt64-flow {
				return CellDetail{}, errors.New("earth: routed cell arrival overflow")
			}
			incoming += flow
		}
	}
	flux := s.flux(index, incoming)
	result.Flux = &flux
	return result, nil
}

// A day's diagnostics require its production transition. A checkpoint at the
// requested day is therefore never used to invent that day's transfers.
func (s *ReadSession) seek(day int, snapshot readSnapshot) error {
	if day == s.sim.receipt.Day {
		return nil
	}
	base := s.sim.receipt.Day
	if base > day {
		copy(s.sim.current, s.sim.initial)
		s.sim.receipt = snapshot.history.Initial
		s.sim.priorHash = ""
		base = 0
	}
	if day == 0 {
		return nil
	}
	candidates := s.checkpointsBefore(day, base, snapshot.info.HeadDay)
	for _, candidate := range candidates {
		expected, _ := snapshot.receipt(candidate)
		states, err := checkpoint.Read(s.checkpointDir, candidate, snapshot.info.Source.InputSHA256, expected.StateSHA256, len(s.sim.current))
		if err != nil {
			continue
		} // Optional cache failure grants no authority.
		copy(s.sim.current, states)
		s.sim.receipt = expected
		s.sim.priorHash = ""
		base = candidate
		break
	}
	for next := base + 1; next <= day; next++ {
		expected, _ := snapshot.receipt(next)
		actual, err := s.sim.step(s.sim.receipt, next)
		if err != nil {
			copy(s.sim.current, s.sim.initial)
			s.sim.receipt = snapshot.history.Initial
			s.sim.priorHash = ""
			return err
		}
		if !reflect.DeepEqual(actual, expected) {
			// A failed seek is not a reusable partially trusted state.
			copy(s.sim.current, s.sim.initial)
			s.sim.receipt = snapshot.history.Initial
			s.sim.priorHash = ""
			return fmt.Errorf("earth: seeking day %d diverged from its complete native receipt", next)
		}
	}
	return nil
}

func (s *ReadSession) checkpointsBefore(day, after, headDay int) []int {
	directory, err := os.Open(s.checkpointDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return nil
	} // The directory itself is optional.
	defer directory.Close()
	var days []int
	for {
		entries, readErr := directory.ReadDir(128)
		for _, entry := range entries {
			name := entry.Name()
			if len(name) != 17 || !strings.HasPrefix(name, "day-") || !strings.HasSuffix(name, ".bin") {
				continue
			}
			candidate, err := strconv.Atoi(name[4:13])
			if err != nil || candidate <= after || candidate >= day || candidate > headDay || name != fmt.Sprintf("day-%09d.bin", candidate) {
				continue
			}
			days = append(days, candidate)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil
		}
	}
	slices.Sort(days)
	slices.Reverse(days)
	return days
}
