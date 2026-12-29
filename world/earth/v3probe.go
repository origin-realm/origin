package earth

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean/wetheat"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
)

// V3ASample is a native head read, not a restart state. Distinct physical
// supports remain separately named even when they share a weather cell.
type V3ASample struct {
	Cell, Node    int
	Support       wetstep.Support
	Class         string
	Before, After wetstep.NodeStock
}

type V3ADrySample struct {
	Cell          int
	BareLandM2    int64
	Before, After v3.DryCell
	Temperature   *model.Temperatures
	Flora         *model.FloraDay
	FloraDrivers  *V3AFloraDrivers
	WaterFlows    *V3WaterObservation   `json:",omitempty"`
	BirthColumn   *V3BColumnObservation `json:",omitempty"`
	FixedIce      []V3AFixedIceSample
}

type V3BColumnObservation struct {
	SurfacePressureDeciPa                int32
	DryMassWholeKg                       int64
	DryMassRemainder, DryMassDenominator int64
	DryMassKgUsed                        float64
}

type V3WaterObservation struct {
	WholeCellRequested, CellDepositionPaid   model.WaterV2Demand
	VaporAfterEvaporationKg, VaporAfterAirKg int64
	BareLand                                 *V3BareLandWater
}

type V3BareLandWater struct {
	Requested               model.WaterV2Demand
	RainKg, SnowKg          int64
	DewLiquidKg, FrostKg    int64
	DirectSoilEvaporationKg int64
	DirectSnowSublimationKg int64
}

type V3AFloraDrivers struct {
	CO2MilliPPM          int32
	SurfaceSWMilliWPerM2 int32
}

type V3AFixedIceSample struct {
	SupportID     int
	SupportAreaM2 int64
	Before, After water.IceSupportStockV3
}

type V3AVerification struct {
	native.History
	V3ASamples
}

type V3AAdvanceEvidence struct {
	AionID              string               `json:"aion_id"`
	WorldHash           spec.Hash            `json:"world_hash"`
	RunID               spec.RunID           `json:"run_id"`
	PreviousStateSHA256 string               `json:"previous_state_sha256"`
	Receipt             model.DayReceipt     `json:"receipt"`
	Anchor              chronos.PrefixAnchor `json:"cut_anchor"`
	V3ASamples
}

type V3ASamples struct {
	InputSHA256   string                   `json:"input_sha256"`
	PhysicsSHA256 string                   `json:"physics_parameters_sha256"`
	GraphSHA256   string                   `json:"wet_graph_sha256"`
	RoutesSHA256  string                   `json:"wet_route_sha256"`
	SampleDay     int64                    `json:"sample_day"`
	SampledCells  []int                    `json:"sampled_cells"`
	Wet           []V3ASample              `json:"wet_samples"`
	Dry           []V3ADrySample           `json:"dry_samples"`
	Postings      []wetstep.PostingReceipt `json:"sample_wet_postings"`
	PressureFaces []wetstep.PressureFace   `json:"sample_wet_pressure_faces"`
	HeatFaces     []wetheat.FaceData       `json:"sample_wet_heat_faces"`
}

// VerifyV3AWithSamples releases the head observations only after the engine
// independently verifies the complete archive, including every native ACK.
func (r Runner) VerifyV3AWithSamples(cells []int) (V3AVerification, error) {
	s, out, err := r.openV3A()
	if err != nil {
		return V3AVerification{}, err
	}
	return s.verifyV3WithSamples(out, cells)
}

func (s *v3Clock) verifyV3WithSamples(out string, cells []int) (V3AVerification, error) {
	samples, err := s.collectV3ASamples(cells)
	if err != nil {
		return V3AVerification{}, err
	}
	history, err := s.native(out).Verify()
	if err != nil {
		return V3AVerification{}, err
	}
	if samples.SampleDay != int64(len(history.Days)) {
		return V3AVerification{}, fmt.Errorf("earth V3-A: sample does not match the verified archive head")
	}
	return V3AVerification{History: history, V3ASamples: *samples}, nil
}

// AdvanceV3AWithSamples uses the normal single managed writer. The terminal
// projection is read from the exact acknowledged day, not a second replay.
func (r Runner) AdvanceV3AWithSamples(ctx context.Context, from, until int, cells []int) (V3AAdvanceEvidence, error) {
	return r.advanceV3AObserved(ctx, from, until, cells, V3APublicationOptions{})
}

// V3APublicationOptions observes an already authorized native writer. An
// observer failure never turns a true ACK into an uncommitted day.
type V3APublicationOptions struct {
	Directory, Revision string
	Published           func(V3AReadPublication)
	Committed           func(model.DayReceipt, chronos.PrefixAnchor)
}

func (r Runner) AdvanceV3APublished(ctx context.Context, from, until int, cells []int, options V3APublicationOptions) (V3AAdvanceEvidence, error) {
	if options.Directory == "" {
		return V3AAdvanceEvidence{}, fmt.Errorf("earth V3-A: an independent publication directory is required")
	}
	return r.advanceV3AObserved(ctx, from, until, cells, options)
}

func (r Runner) advanceV3AObserved(ctx context.Context, from, until int, cells []int, options V3APublicationOptions) (V3AAdvanceEvidence, error) {
	s, out, err := r.openV3A()
	if err != nil {
		return V3AAdvanceEvidence{}, err
	}
	return s.advanceV3Observed(ctx, out, from, until, cells, options)
}

func (s *v3Clock) advanceV3Observed(ctx context.Context, out string, from, until int, cells []int, options V3APublicationOptions) (V3AAdvanceEvidence, error) {
	var samples *V3ASamples
	var err error
	if len(cells) != 0 {
		samples, err = s.collectV3ASamples(cells)
		if err != nil {
			return V3AAdvanceEvidence{}, err
		}
	}
	var publisher native.PaceHooks
	if options.Directory != "" {
		directory, err := filepath.Abs(options.Directory)
		if err != nil {
			return V3AAdvanceEvidence{}, err
		}
		if rel, e := filepath.Rel(out, directory); e == nil && filepath.IsLocal(rel) {
			return V3AAdvanceEvidence{}, fmt.Errorf("earth V3-A: publication cannot write inside its native archive")
		}
		hooks, detach, err := s.v3AReadPublisher(from, until, directory, options.Revision, options.Published)
		if err != nil {
			return V3AAdvanceEvidence{}, err
		}
		defer detach()
		publisher = hooks
	}
	var evidence V3AAdvanceEvidence
	receipt, err := s.native(out).Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{
		Opened: func(history native.History) error {
			evidence.AionID, evidence.WorldHash, evidence.RunID = history.AionID, history.WorldHash, history.RunID
			if publisher.Opened != nil {
				return publisher.Opened(history)
			}
			return nil
		},
		Committed: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
			if s.receipt.StateSHA256 != receipt.StateSHA256 || (samples != nil && samples.SampleDay != int64(receipt.Day)) {
				return fmt.Errorf("earth V3-A: observation does not match the native acknowledgment on day %d", receipt.Day)
			}
			evidence.Anchor, evidence.PreviousStateSHA256 = anchor, s.priorSHA
			if options.Committed != nil {
				options.Committed(receipt, anchor)
			}
			if publisher.Committed != nil {
				return publisher.Committed(receipt, anchor)
			}
			return nil
		},
	})
	if err != nil {
		return V3AAdvanceEvidence{}, err
	}
	evidence.Receipt = receipt
	if samples != nil {
		evidence.V3ASamples = *samples
	}
	return evidence, nil
}

func (s *v3Clock) collectV3ASamples(cells []int) (*V3ASamples, error) {
	cells = slices.Clone(cells)
	slices.Sort(cells)
	support := s.materials.topology.Nodes()
	nodes := make([]int, 0, len(cells))
	selected := make([]bool, len(support))
	for i, cell := range cells {
		if cell < 0 || cell >= len(s.initial.Dry) || i > 0 && cells[i-1] == cell {
			return nil, fmt.Errorf("earth V3-A: invalid or duplicate sample cell %d", cell)
		}
		for _, node := range s.materials.topology.NodesForCell(cell) {
			nodes = append(nodes, node)
			selected[node] = true
		}
	}
	v := &V3ASamples{InputSHA256: s.parameters.Material.InputSHA256, PhysicsSHA256: s.parameterSHA, GraphSHA256: s.initial.Wet.GraphSHA256,
		RoutesSHA256: s.initial.Wet.RouteSHA256, SampledCells: cells, Wet: make([]V3ASample, 0, len(nodes))}
	iceByCell := make(map[int][]int, len(cells))
	for index, part := range s.materials.ice.Supports {
		if _, wanted := slices.BinarySearch(cells, part.Cell); wanted {
			iceByCell[part.Cell] = append(iceByCell[part.Cell], index)
		}
	}
	s.preview = func(before, after v3.State, trace *v3.Trace) {
		v.SampleDay = after.Day
		v.Wet = v.Wet[:0]
		v.Dry = v.Dry[:0]
		for _, cell := range cells {
			dry := V3ADrySample{Cell: cell, BareLandM2: s.materials.input.Grid.Cells[cell].BareLandAreaM2(),
				Before: before.Dry[cell], After: after.Dry[cell]}
			if len(s.birthColumns) != 0 {
				col := s.birthColumns[cell]
				dry.BirthColumn = &V3BColumnObservation{SurfacePressureDeciPa: col.PressureDeciPa,
					DryMassWholeKg: col.DryMassWholeKg, DryMassRemainder: int64(col.DryMassRemainder),
					DryMassDenominator: v3BDryMassDenominator, DryMassKgUsed: col.DryMassKg()}
			}
			if trace != nil {
				temperature, flora := trace.FinalTemperature[cell], trace.FinalDry.Flora[cell]
				dry.Temperature, dry.Flora = &temperature, &flora
				dry.FloraDrivers = &V3AFloraDrivers{
					CO2MilliPPM:          s.drivers[cell].CO2MilliPPM,
					SurfaceSWMilliWPerM2: trace.Prepared.Surface[cell].Dry.SurfaceSWMilliW,
				}
				if s.readFamily == "v3-b" {
					dry.WaterFlows = &V3WaterObservation{
						WholeCellRequested:      trace.Prepared.Requests[cell].Requested,
						CellDepositionPaid:      trace.FinalDry.Condensation[cell].Paid,
						VaporAfterEvaporationKg: trace.Prepared.Dry[cell].VaporKg,
						VaporAfterAirKg:         trace.Air.VaporKg[cell],
					}
					if dry.BareLandM2 > 0 {
						deposit := trace.FinalDry.BareDeposits[cell]
						evap := trace.Prepared.DryEvap[cell]
						dry.WaterFlows.BareLand = &V3BareLandWater{
							Requested: trace.Prepared.BareDemand[cell],
							RainKg:    deposit.RainKg, SnowKg: deposit.Snowfall.Kg,
							DewLiquidKg: deposit.DewLiquidKg, FrostKg: deposit.Frost.Kg,
							DirectSoilEvaporationKg: evap.LiquidEvaporatedKg, DirectSnowSublimationKg: evap.SnowSublimated.Kg,
						}
					}
				}
			}
			for _, index := range iceByCell[cell] {
				part := s.materials.ice.Supports[index]
				dry.FixedIce = append(dry.FixedIce, V3AFixedIceSample{SupportID: part.ID, SupportAreaM2: part.AreaM2,
					Before: before.Ice[index], After: after.Ice[index]})
			}
			v.Dry = append(v.Dry, dry)
		}
		v.Postings = v.Postings[:0]
		v.PressureFaces = v.PressureFaces[:0]
		v.HeatFaces = v.HeatFaces[:0]
		for _, node := range nodes {
			part := support[node]
			class := "unknown_closed"
			switch part.Class {
			case wetstep.CertifiedOpen:
				class = "certified_open"
			case wetstep.UnderFixedShelf:
				class = "under_fixed_shelf"
			}
			v.Wet = append(v.Wet, V3ASample{Cell: part.Cell, Node: node, Support: part, Class: class,
				Before: before.Wet.Nodes[node], After: after.Wet.Nodes[node]})
		}
		if trace == nil {
			return
		}
		for _, receipt := range trace.Wet.Postings {
			if receipt.Node >= 0 && receipt.Node < len(selected) && selected[receipt.Node] {
				v.Postings = append(v.Postings, receipt)
			}
		}
		for _, face := range trace.Wet.PressureFaces {
			if selected[face.From] || selected[face.To] {
				v.PressureFaces = append(v.PressureFaces, face)
			}
		}
		for _, face := range trace.Wet.HeatFaces {
			if selected[face.From] || selected[face.To] {
				v.HeatFaces = append(v.HeatFaces, face)
			}
		}
	}
	s.preview(s.initial, s.initial, nil)
	return v, nil
}
