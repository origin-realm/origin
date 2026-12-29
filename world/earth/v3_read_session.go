package earth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// V3AReadFrame is one observation at a native cut. It contains typed physical
// state and actual transfers, never a ManagedRun, mutable model workspace, or
// candidate receipt. Keep int64 and WideJ exact when adapting it for JSON.
type V3AReadFrame struct {
	V3AAdvanceEvidence
	Schema                                                                       string
	Coordinates                                                                  Coordinates
	Calendar                                                                     Calendar
	ClockSeconds                                                                 int64
	Source                                                                       Source
	Climate                                                                      profile.Config // sealed assumptions, not a computed sun sample
	OrbitAtDayCenter                                                             *profile.SolarPosition
	OperatorRevision, UnknownWetPhase, BasinFillSpill, IcebergDrift, IcebergMelt string
	TerrainSHA256, RunoffSHA256, FixedIceGeometrySHA256                          string
	Geometry                                                                     []model.Cell
	FixedIce                                                                     []V3AReadIceSupport
	Runoff                                                                       []V3AReadRunoffStock
	Interval                                                                     *V3AReadInterval
}

type V3AReadIceSupport struct {
	ID, Cell int
	Kind     water.IceSupportKind
	AreaM2   int64
}

type V3AReadRunoffStock struct {
	ID, MeshID    int
	Surface       runoff.TerrainSurface
	OutflowProved bool
	Stock         runoff.Liquid
}

// Nil at genesis. Fluxes that share a face retain the native endpoint IDs
// and signs; there is no reconstruction from an after-state difference.
type V3AReadInterval struct {
	ArchivedForcing []model.Forcing
	AirFaces        []model.FaceTransfer
	RunoffTransfers []runoff.SpillReceipt
	HeldRunoff      []runoff.HeldLiquid
}

// The capture is private. While a native day is executing it can retain the
// latest candidate but cannot publish it. The writer calls frame only from
// its next real ACK hook; a cold observer calls it after complete Verify.
type v3AReadCapture struct {
	before, after v3.State
	trace         *v3.Trace
}

func (s *v3Clock) attachV3AReadCapture() *v3AReadCapture {
	capture := &v3AReadCapture{before: s.initial, after: s.initial}
	previous := s.preview
	s.preview = func(before, after v3.State, trace *v3.Trace) {
		if previous != nil {
			previous(before, after, trace)
		}
		capture.before, capture.after, capture.trace = before, after, trace
	}
	return capture
}

func (s *v3Clock) v3AReadFrame(capture v3AReadCapture, identity native.History, receipt model.DayReceipt, anchor chronos.PrefixAnchor, includeRunoff bool) (V3AReadFrame, error) {
	day := receipt.Day
	if day < 0 || capture.after.Day != int64(day) || identity.WorldHash == "" || identity.RunID == "" ||
		anchor.Position == 0 || anchor.PrefixRoot == "" || anchor.PayloadDigest == "" ||
		(day == 0) != (capture.trace == nil) || (day != 0 && !reflect.DeepEqual(s.receipt, receipt)) {
		return V3AReadFrame{}, errors.New("earth V3-A read: observation does not match its acknowledged day")
	}
	grid := s.materials.input.Grid
	indices := make([]int, len(grid.Cells))
	for i := range indices {
		indices[i] = i
	}
	// Reuse the native sample projector once at the requested cut. Do not
	// produce full diagnostic arrays during each day of verify/advance.
	original := s.preview
	samples, err := s.collectV3ASamples(indices)
	if err != nil {
		return V3AReadFrame{}, err
	}
	s.preview(capture.before, capture.after, capture.trace)
	s.preview = original
	receipt.Budget.Process = maps.Clone(receipt.Budget.Process)
	frame := V3AReadFrame{
		V3AAdvanceEvidence: V3AAdvanceEvidence{AionID: identity.AionID, WorldHash: identity.WorldHash, RunID: identity.RunID,
			Receipt: receipt, Anchor: anchor, V3ASamples: *samples},
		Schema:      "soliii.globe." + s.readFamily + ".read-frame/1",
		Coordinates: coordinatesFor(grid), Calendar: calendarFor(day), ClockSeconds: int64(day) * model.SecondsPerDay,
		Source: readSourceCopy(sourceIdentity(s.materials.input)), Climate: s.parameters.Climate,
		OperatorRevision: s.readOperatorRevision, UnknownWetPhase: s.parameters.UnknownWetPhase,
		BasinFillSpill: s.parameters.BasinFillSpill, IcebergDrift: s.parameters.IcebergDrift, IcebergMelt: s.parameters.IcebergMelt,
		TerrainSHA256: s.parameters.Material.TerrainSHA256, RunoffSHA256: capture.after.RunoffSHA256, FixedIceGeometrySHA256: capture.after.IceSupportsSHA256,
		Geometry: slices.Clone(grid.Cells), FixedIce: make([]V3AReadIceSupport, len(s.materials.ice.Supports)),
	}
	for i, support := range s.materials.ice.Supports {
		frame.FixedIce[i] = V3AReadIceSupport{ID: support.ID, Cell: support.Cell, Kind: support.Kind, AreaM2: support.AreaM2}
	}
	if includeRunoff {
		frame.Runoff = make([]V3AReadRunoffStock, len(capture.after.Runoff))
		for i, stock := range capture.after.Runoff {
			node := s.materials.runoff.Graph.Nodes[i]
			frame.Runoff[i] = V3AReadRunoffStock{ID: node.ID, MeshID: node.MeshID, Surface: node.Surface, OutflowProved: node.Next != nil, Stock: stock}
		}
	}
	if day != 0 {
		frame.PreviousStateSHA256 = s.priorSHA
		frame.Interval = &V3AReadInterval{ArchivedForcing: slices.Clone(s.forcing), AirFaces: slices.Clone(capture.trace.Air.Faces)}
		if includeRunoff {
			frame.Interval.RunoffTransfers = slices.Clone(capture.trace.Runoff.Transfers)
			frame.Interval.HeldRunoff = slices.Clone(capture.trace.Runoff.HeldLiquid)
		}
		position, err := s.parameters.Climate.Orbit.AtDay(float64(frame.Calendar.DayOfYear) - .5)
		if err != nil {
			return V3AReadFrame{}, err
		}
		frame.OrbitAtDayCenter = &position
	}
	return frame, nil
}

// V3AReadSession owns an independently verified closed native history. It
// is a reader, not an alternative to the native writer or O2 resume pins.
type V3AReadSession struct {
	mu      sync.Mutex
	clock   *v3Clock
	history native.History
	capture *v3AReadCapture
}

func (r Runner) OpenV3AReadSession() (*V3AReadSession, error) {
	clock, out, err := r.openV3A()
	if err != nil {
		return nil, err
	}
	capture := clock.attachV3AReadCapture()
	history, err := clock.native(out).Verify()
	if err != nil {
		return nil, err
	}
	if len(history.Cuts) != len(history.Days)+1 || capture.after.Day != int64(len(history.Days)) || history.Head != history.Cuts[len(history.Days)] {
		return nil, errors.New("earth V3-A read: native history does not bind the observed head")
	}
	return &V3AReadSession{clock: clock, history: history, capture: capture}, nil
}

func (s *V3AReadSession) HeadDay() int { return len(s.history.Days) }

func (s *V3AReadSession) DayRef(day int) (string, chronos.PrefixAnchor, error) {
	if day < 0 || day > s.HeadDay() {
		return "", chronos.PrefixAnchor{}, fmt.Errorf("earth V3-A read: day %d is not committed in this snapshot", day)
	}
	return s.receipt(day).StateSHA256, s.history.Cuts[day], nil
}

func (s *V3AReadSession) receipt(day int) model.DayReceipt {
	if day == 0 {
		return s.history.Initial
	}
	return s.history.Days[day-1]
}

// Read reconstructs only in private state and checks each complete native
// receipt. Until the native V3 seek material is integrated, a backward seek
// may re-run from D0; no V2 checkpoint or visualization cache stands in.
func (s *V3AReadSession) Read(ctx context.Context, day int) (V3AReadFrame, error) {
	if _, _, err := s.DayRef(day); err != nil {
		return V3AReadFrame{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return V3AReadFrame{}, err
	}
	if day == 0 {
		birth := v3AReadCapture{before: s.clock.initial, after: s.clock.initial}
		return s.frame(ctx, day, birth)
	}
	if s.clock.receipt.Day > day {
		s.reset()
	}
	for next := s.clock.receipt.Day + 1; next <= day; next++ {
		if err := ctx.Err(); err != nil {
			return V3AReadFrame{}, err
		}
		receipt, err := s.clock.step(s.clock.receipt, next)
		if err != nil {
			s.reset()
			return V3AReadFrame{}, fmt.Errorf("earth V3-A read: private replay of day %d failed: %w", next, err)
		}
		if !reflect.DeepEqual(receipt, s.receipt(next)) {
			s.reset()
			return V3AReadFrame{}, fmt.Errorf("earth V3-A read: private replay differs from native day %d", next)
		}
	}
	if err := ctx.Err(); err != nil {
		return V3AReadFrame{}, err
	}
	return s.frame(ctx, day, *s.capture)
}

func (s *V3AReadSession) frame(ctx context.Context, day int, capture v3AReadCapture) (V3AReadFrame, error) {
	frame, err := s.clock.v3AReadFrame(capture, s.history, s.receipt(day), s.history.Cuts[day], true)
	if err != nil {
		return V3AReadFrame{}, err
	}
	if err := ctx.Err(); err != nil {
		return V3AReadFrame{}, err
	}
	return frame, nil
}

func (s *V3AReadSession) reset() {
	s.clock.current, s.clock.receipt, s.clock.priorSHA = s.clock.initial, s.clock.genesis, ""
	*s.capture = v3AReadCapture{before: s.clock.initial, after: s.clock.initial}
}
