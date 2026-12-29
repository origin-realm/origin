package earth

import (
	"fmt"
	"math"
	"math/bits"
	"runtime"
	"strconv"
	"sync"

	"github.com/origin-realm/origin/world/earth/checkpoint"
	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/grid"
	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/water"
)

var monthDays = [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

type Calendar struct {
	Name       string `json:"name"`
	Year       int    `json:"year"`
	Month      int    `json:"month"`
	DayOfMonth int    `json:"day_of_month"`
	DayOfYear  int    `json:"day_of_year"`
}

// calendarFor describes the interval just committed, not UNIX or historical
// wall time. The initial cut is January 1 before its first day has elapsed.
func calendarFor(day int) Calendar {
	offset := max(0, day-1)
	doy := offset % 365
	calendar := Calendar{Name: "365-day", Year: offset/365 + 1, DayOfYear: doy + 1}
	within := doy
	for month, length := range monthDays {
		if within < length {
			calendar.Month = month + 1
			calendar.DayOfMonth = within + 1
			return calendar
		}
		within -= length
	}
	panic("invalid 365-day calendar")
}

type simulation struct {
	input      *ocean.Inputs
	initial    []model.CellState
	current    []model.CellState
	next       []model.CellState
	daily      []model.CellDay
	forcing    []model.Forcing
	workers    int
	receipt    model.DayReceipt
	first      model.DayReceipt
	priorHash  string
	seedHalfKg int64
	bands      *grid.Bands
	modelAir   []int32
	reference  []int32
	captureDay int
	captured   []CellRead
}

func newSimulation(input *ocean.Inputs, workers, captureDay int, compareBands bool) (*simulation, error) {
	count := len(input.Grid.Cells)
	if count == 0 || workers < 0 {
		return nil, fmt.Errorf("earth: invalid grid or worker count %d", workers)
	}
	if workers == 0 {
		workers = min(runtime.GOMAXPROCS(0), 8)
	}
	s := &simulation{
		input: input, workers: min(workers, count), captureDay: captureDay,
		initial: make([]model.CellState, count), current: make([]model.CellState, count),
		next: make([]model.CellState, count), daily: make([]model.CellDay, count),
		forcing: make([]model.Forcing, count),
	}
	for index, cell := range input.Grid.Cells {
		forcing := input.At(index, 0)
		h, err := heat.Initialize(cell, forcing)
		if err != nil {
			return nil, fmt.Errorf("earth: initial heat at cell %d: %w", index, err)
		}
		w, err := water.Initialize(cell, forcing)
		if err != nil {
			return nil, fmt.Errorf("earth: initial water at cell %d: %w", index, err)
		}
		f, carry, err := flora.InitializeWithSeedRemainder(cell, forcing, s.seedHalfKg)
		if err != nil {
			return nil, fmt.Errorf("earth: initial flora at cell %d: %w", index, err)
		}
		s.seedHalfKg = carry
		s.initial[index] = model.CellState{Heat: h, Water: w, Flora: f}
		s.daily[index] = model.CellDay{
			Heat: model.HeatDay{State: h}, Water: model.WaterDay{State: w}, Flora: model.FloraDay{State: f},
		}
	}
	var err error
	s.first.StateSHA256, err = checkpoint.Hash(s.initial)
	if err != nil {
		return nil, err
	}
	s.first.Budget, err = grid.Audit(input.Grid, s.initial, s.initial, s.daily, s.forcing)
	if err != nil {
		return nil, fmt.Errorf("earth: validate genesis stocks: %w", err)
	}
	recordRemainders(s.first.Budget.Process, s.initial)
	copy(s.current, s.initial)
	s.receipt = s.first
	if compareBands {
		s.bands, err = grid.NewBands(input.Grid)
		if err != nil {
			return nil, err
		}
		s.modelAir = make([]int32, count)
		s.reference = make([]int32, count)
	}
	if captureDay == 0 {
		s.captured, err = s.capture(0)
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

// step is used for both execution and semantic replay of the native law. A
// transient memo avoids recomputing an identical invocation, never decides
// which cut is authoritative, and cannot change the value the law returns.
func (s *simulation) step(prior model.DayReceipt, day int) (model.DayReceipt, error) {
	if day == s.receipt.Day && prior.Day == day-1 && prior.StateSHA256 == s.priorHash {
		return s.receipt, nil
	}
	if prior.Day == 0 && prior.StateSHA256 == s.first.StateSHA256 && s.receipt.Day != 0 {
		copy(s.current, s.initial)
		s.receipt = s.first
		s.priorHash = ""
		if s.bands != nil {
			bands, err := grid.NewBands(s.input.Grid)
			if err != nil {
				return model.DayReceipt{}, err
			}
			s.bands = bands
		}
	}
	if prior.Day != s.receipt.Day || prior.StateSHA256 != s.receipt.StateSHA256 || day != prior.Day+1 {
		return model.DayReceipt{}, fmt.Errorf("earth: native predecessor at day %d does not match day %d", prior.Day, s.receipt.Day)
	}
	date := calendarFor(day)
	month := date.Month - 1
	err := s.visitCells(func(index int) error {
		cell := s.input.Grid.Cells[index]
		forcing := s.input.At(index, month)
		s.forcing[index] = forcing
		h, err := heat.Step(cell, date.DayOfYear-1, forcing, s.current[index].Heat, coverage(cell, s.current[index].Water))
		if err != nil {
			return fmt.Errorf("heat: %w", err)
		}
		w, err := water.Step(cell, forcing, h.Temp, s.current[index].Water, h.Bounds)
		if err != nil {
			return fmt.Errorf("water: %w", err)
		}
		adjusted, err := applyLatent(h.State, w.Latent, cell.AreaM2)
		if err != nil {
			return fmt.Errorf("water-to-heat transfer: %w", err)
		}
		h.Temp, err = heat.Temperatures(cell, adjusted)
		if err != nil {
			return fmt.Errorf("post-transfer temperature: %w", err)
		}
		f, err := flora.Step(cell, h.Temp, h.SurfaceSWMilliWPerM2, w, s.current[index].Flora)
		if err != nil {
			return fmt.Errorf("plant: %w", err)
		}
		s.next[index] = model.CellState{Heat: adjusted, Water: w.State, Flora: f.State}
		s.daily[index] = model.CellDay{Heat: h, Water: w, Flora: f}
		if s.bands != nil {
			s.modelAir[index] = h.Temp.AirMK
			s.reference[index] = forcing.TASMk
		}
		return nil
	})
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth: day %d: %w", day, err)
	}
	for index, cell := range s.input.Grid.Cells {
		flow := s.daily[index].Water.Flux.RunoffKg
		if flow == 0 {
			continue
		}
		target := cell.RunoffTo
		if flow < 0 || target < 0 || target >= len(s.next) || s.input.Grid.Cells[target].OceanAreaM2() <= 0 {
			return model.DayReceipt{}, fmt.Errorf("earth: invalid runoff at cell %d toward %d", index, target)
		}
		sea := &s.next[target].Water.OceanLiquidKg
		if *sea < 0 || flow > math.MaxInt64-*sea {
			return model.DayReceipt{}, fmt.Errorf("earth: day %d runoff overflows sea cell %d", day, target)
		}
		*sea += flow
	}
	budget, err := grid.Audit(s.input.Grid, s.current, s.next, s.daily, s.forcing)
	if err != nil {
		return model.DayReceipt{}, fmt.Errorf("earth: day %d: %w", day, err)
	}
	if budget.Water.Residual != "0" || budget.Heat.Residual != "0" || budget.Flora.Residual != "0" {
		return model.DayReceipt{}, fmt.Errorf("earth: day %d did not close the water, heat and plant ledgers", day)
	}
	recordRemainders(budget.Process, s.next)
	hash, err := checkpoint.Hash(s.next)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if s.bands != nil {
		if err := s.bands.Add(month, s.modelAir, s.reference); err != nil {
			return model.DayReceipt{}, err
		}
	}
	s.current, s.next = s.next, s.current
	s.priorHash = prior.StateSHA256
	s.receipt = model.DayReceipt{Day: day, StateSHA256: hash, Budget: budget}
	if day == s.captureDay {
		s.captured, err = s.capture(day)
		if err != nil {
			return model.DayReceipt{}, err
		}
	}
	return s.receipt, nil
}

// Parallel workers only touch their own disjoint cells. Transfers and the
// independent audit reduce after the barrier in fixed row-major order.
func (s *simulation) visitCells(step func(index int) error) error {
	count := len(s.current)
	errs := make([]error, s.workers)
	var group sync.WaitGroup
	for worker := 0; worker < s.workers; worker++ {
		lo, hi := count*worker/s.workers, count*(worker+1)/s.workers
		group.Add(1)
		go func(worker, lo, hi int) {
			defer group.Done()
			for index := lo; index < hi; index++ {
				if err := step(index); err != nil {
					errs[worker] = fmt.Errorf("cell %d: %w", index, err)
					return
				}
			}
		}(worker, lo, hi)
	}
	group.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func applyLatent(sensible, latent model.HeatState, area int64) (model.HeatState, error) {
	before := [...]model.Energy{sensible.Air, sensible.Land, sensible.Ice, sensible.Sea}
	exchange := [...]model.Energy{latent.Air, latent.Land, latent.Ice, latent.Sea}
	var after [len(before)]model.Energy
	for i, heat := range before {
		adjusted, err := model.AddEnergy(heat, exchange[i], area)
		if err != nil {
			return model.HeatState{}, err
		}
		after[i] = adjusted
	}
	return model.HeatState{Air: after[0], Land: after[1], Ice: after[2], Sea: after[3]}, nil
}

func coverage(cell model.Cell, stored model.WaterState) model.HeatCover {
	const snowFullKgPerM2 = 100
	const iceFullKgPerM2 = 900
	openWaterArea := cell.OceanAreaM2()
	if cell.JointKnown {
		openWaterArea = cell.OpenSeaM2
	}
	snow := coverPPM(stored.SnowKg, cell.LandAreaM2()*snowFullKgPerM2)
	return model.HeatCover{
		LandSnowPPM:    snow,
		IceSnowPPM:     snow,
		NonLandSnowPPM: coverPPM(stored.NonLandSnowKg, cell.NonLandIceM2*snowFullKgPerM2),
		SeaIcePPM:      coverPPM(stored.SeaIceKg, openWaterArea*iceFullKgPerM2),
	}
}

func coverPPM(mass, full int64) int32 {
	if mass <= 0 || full <= 0 {
		return 0
	}
	if mass >= full {
		return model.PartsPerMillion
	}
	high, low := bits.Mul64(uint64(mass), uint64(model.PartsPerMillion))
	ppm, _ := bits.Div64(high, low, uint64(full))
	return int32(ppm)
}

func recordRemainders(process map[string]string, cells []model.CellState) {
	var rain, snow, evap int64
	for _, cell := range cells {
		rain += cell.Water.PrecipRem
		snow += cell.Water.SnowfallRem
		evap += cell.Water.EvapRem
	}
	process["water.rain_remainder_1e9th_kg"] = strconv.FormatInt(rain, 10)
	process["water.snow_remainder_1e9th_kg"] = strconv.FormatInt(snow, 10)
	process["water.evap_remainder_1e9th_kg"] = strconv.FormatInt(evap, 10)
}
