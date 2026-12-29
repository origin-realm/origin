package earth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/v2"
)

// v2Parameters is an authored rule document, separate from source data.
// Preindustrial and LGM data use the same operators and coefficients; they
// carry distinct, explicitly selected climate configurations and sources.
type v2Parameters struct {
	OperatorRevision    string         `json:"operator_revision"`
	Climate             profile.Config `json:"climate"`
	AirDiffusivityM2S   int64          `json:"air_diffusivity_m2_s"`
	SeaDiffusivityM2S   int64          `json:"sea_diffusivity_m2_s"`
	IceDischargeDays    int            `json:"ice_discharge_days"`
	SeaIceDensityKgM3   int32          `json:"sea_ice_density_kg_m3"`
	CalvingRoutesSHA256 string         `json:"calving_routes_sha256"`
}

// v2CommittedDay is borrowed for the duration of an ACK callback. It is
// deliberately not stored as another per-day authoritative world file.
type v2CommittedDay struct {
	Receipt model.DayReceipt
	Anchor  chronos.PrefixAnchor
	Before  []model.V2CellState
	Day     v2.DayResult
	Forcing []model.Forcing
	Drivers []model.V2Drivers
}

type v2Observers struct {
	Opened    func(native.History) error
	Committed func(v2CommittedDay) error
}
type v2Clock struct {
	layout       model.Grid
	input        *ocean.Inputs
	parameters   v2Parameters
	options      v2.Options
	source       Source
	parameterSHA string
	cacheSHA     string
	initial      []model.V2CellState
	genesis      model.DayReceipt
	current      []model.V2CellState
	previous     []model.V2CellState
	receipt      model.DayReceipt
	priorSHA     string
	daily        v2.DayResult
	forcing      []model.Forcing
	drivers      []model.V2Drivers
}

func newV2Clock(input *ocean.Inputs, params v2Parameters, options v2.Options) (*v2Clock, error) {
	if params.OperatorRevision != activeV2OperatorRevision {
		return nil, errors.New("earth V2: archive selects a different physical operator revision")
	}
	if err := params.Climate.Validate(); err != nil {
		return nil, err
	}
	if input == nil || input.Grid.Rows != 36 || input.Grid.Cols != 72 || input.JointMaskSHA256 == "" {
		return nil, errors.New("earth V2: require a complete five-degree grid with real joint geometry")
	}
	if params.AirDiffusivityM2S <= 0 || params.SeaDiffusivityM2S <= 0 || params.IceDischargeDays <= 0 || params.SeaIceDensityKgM3 <= 0 {
		return nil, errors.New("earth V2: require pinned transport and cryosphere parameters")
	}
	rawRoutes, err := hex.DecodeString(params.CalvingRoutesSHA256)
	if err != nil || len(rawRoutes) != sha256.Size || hex.EncodeToString(rawRoutes) != params.CalvingRoutesSHA256 {
		return nil, errors.New("earth V2: require a canonical digest for the physical calving routes")
	}
	if options.Surface == nil || options.RouteSolids == nil {
		return nil, errors.New("earth V2: require the paid surface transfer and physical solid-water receiver")
	}
	options.RequireSurface = true
	paramsBytes, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	s := &v2Clock{
		layout: input.Grid, input: input, parameters: params, options: options, source: sourceIdentity(input),
		parameterSHA: v2Digest(paramsBytes),
		forcing:      make([]model.Forcing, len(input.Grid.Cells)), drivers: make([]model.V2Drivers, len(input.Grid.Cells)),
	}
	s.cacheSHA = v2Digest([]byte(s.source.InputSHA256 + "\n" + s.parameterSHA))
	// The two laws start with the same physical inventories. V2 additionally
	// initializes its new, separate dynamic cryosphere stocks to zero.
	initial, err := newSimulation(input, 1, -1, false)
	if err != nil {
		return nil, err
	}
	s.initial = make([]model.V2CellState, len(initial.initial))
	for index, physical := range initial.initial {
		s.initial[index].Physical = physical
	}
	s.genesis = initial.first
	s.genesis.StateSHA256, err = checkpoint.HashV2(s.initial)
	if err != nil {
		return nil, err
	}
	s.receipt, s.current = s.genesis, s.initial
	return s, nil
}

func v2Digest(data []byte) string {
	value := sha256.Sum256(data)
	return hex.EncodeToString(value[:])
}

func (s *v2Clock) step(prior model.DayReceipt, day int) (model.DayReceipt, error) {
	if day == s.receipt.Day && prior.Day == day-1 && prior.StateSHA256 == s.priorSHA {
		return s.receipt, nil
	}
	if prior.Day == 0 && prior.StateSHA256 == s.genesis.StateSHA256 && s.receipt.Day != 0 {
		s.receipt, s.current = s.genesis, s.initial
		s.priorSHA = ""
	}
	if prior.Day != s.receipt.Day || prior.StateSHA256 != s.receipt.StateSHA256 || day != prior.Day+1 {
		return model.DayReceipt{}, fmt.Errorf("earth V2: wrong native predecessor for day %d", day)
	}
	date := calendarFor(day)
	for index := range s.layout.Cells {
		s.forcing[index] = s.input.At(index, date.Month-1)
		s.drivers[index] = model.V2Drivers{DayOfYear: date.DayOfYear, CO2MilliPPM: s.parameters.Climate.Gases.CO2MilliPPM}
	}
	result, err := v2.ComputeDetailed(s.layout, s.current, s.forcing, s.drivers, s.options)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth V2: compute day %d: %w", day, err)
	}
	for index, trace := range result.Trace {
		air := trace.Temperature.AirMK
		if air < 173_150 || air > 338_150 {
			return model.DayReceipt{}, fmt.Errorf("earth V2: day %d cell %d air %d mK exceeds the fixed physical bound", day, index, air)
		}
	}
	digest, err := checkpoint.HashV2(result.State)
	if err != nil {
		return model.DayReceipt{}, err
	}
	s.previous, s.current, s.daily = s.current, result.State, result
	s.priorSHA = prior.StateSHA256
	s.receipt = model.DayReceipt{Day: day, StateSHA256: digest, Budget: result.Budget}
	return s.receipt, nil
}

func (s *v2Clock) native(out string) native.Runner {
	return native.Runner{
		Out: out, ManifestSHA256: s.source.InputSHA256, Limit: maxRunDays, Initial: s.genesis, Step: s.step,
		PhysicsV2: &native.PhysicsV2{ParametersSHA256: s.parameterSHA},
	}
}

// advance uses the same managed ACK path as the local paced host. Its tiny
// timer is only a host scheduling point, never a physical input or clock.
func (s *v2Clock) advance(ctx context.Context, out string, from, until int, observers v2Observers) (model.DayReceipt, error) {
	return s.native(out).Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{
		Opened: observers.Opened,
		Committed: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
			if receipt.Day != s.receipt.Day || receipt.StateSHA256 != s.receipt.StateSHA256 {
				return errors.New("earth V2: candidate day does not match the acknowledged cut")
			}
			if observers.Committed != nil {
				if err := observers.Committed(v2CommittedDay{receipt, anchor, s.previous, s.daily, s.forcing, s.drivers}); err != nil {
					return err
				}
			}
			date := calendarFor(receipt.Day)
			if receipt.Day != until && date.DayOfMonth != monthDays[date.Month-1] {
				return nil
			}
			digest, err := checkpoint.WriteV2(filepath.Join(out, checkpointDirectory), receipt.Day, s.cacheSHA, s.current)
			if err != nil {
				return err
			}
			if digest != receipt.StateSHA256 {
				return errors.New("earth V2: archived checkpoint differs from the acknowledged day")
			}
			return nil
		},
	})
}
