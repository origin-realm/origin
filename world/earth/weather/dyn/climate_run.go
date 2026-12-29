package dyn

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

const (
	epochID      = "genesis-pmip4-lgm-21ka-v1"
	clockVersion = "efaf4c00"
	dryRule      = "hs94-go-dry-v2"
	hourUS       = 3600_000_000
	dayUS        = 24 * hourUS
)

// ClimateOptions selects a final model day. The checkpoint, if given, is
// written at each 15-day boundary and at the final day. Resume must refer to
// a complete checkpoint of this input and a strictly earlier model day.
type ClimateOptions struct {
	Days        int
	Checkpoint  string
	Resume      string
	Summaries   io.Writer
	HourlySeals io.Writer
}

type climateProgress struct {
	WindMax    float64     `json:"wind_max_ms"`
	SampleDays []int       `json:"sample_days"`
	WindSum    [][]float64 `json:"wind_sum"`
	ThetaSum   [][]float64 `json:"theta_sum"`
}

type climateResult struct {
	Days         int         `json:"days"`
	StepSeconds  int64       `json:"dt_seconds"`
	Steps        int         `json:"steps"`
	Epoch        string      `json:"epoch_id"`
	ClockVersion string      `json:"clock_version"`
	DryRule      string      `json:"dry_rule"`
	TimeUS       int64       `json:"t_us,string"`
	HourlySeals  int64       `json:"hourly_seals"`
	MassChecks   uint64      `json:"mass_checks"`
	MassKG       string      `json:"mass_kg"`
	MassResidual string      `json:"mass_residual_kg"`
	WindMax      float64     `json:"wind_max_ms"`
	SampleDays   []int       `json:"sample_days"`
	ZonalWind    [][]float64 `json:"zonal_wind"`
	ZonalTheta   [][]float64 `json:"zonal_theta"`
}

// RunClimate runs the 72×36×8 dry case. Daily summaries are emitted only
// after all faces of the closing step have settled inside the hourly boundary.
func RunClimate(initial io.Reader, output io.Writer, options ClimateOptions) error {
	if options.Days < 1 || options.Days > 1200 {
		return fmt.Errorf("HS94 climate: days must be in [1,1200]")
	}
	spec := climateSpec()
	c, err := newHS94(initial, spec)
	if err != nil {
		return err
	}
	inputID := arrayDigest(c.theta)
	progress := climateProgress{SampleDays: []int{}, WindSum: rows(spec), ThetaSum: rows(spec)}
	stepUS := int64(spec.dt) * 1_000_000
	stepsPerDay := int(dayUS / stepUS)
	first := 0
	if options.Resume != "" {
		first, err = c.restore(options.Resume, inputID, &progress)
		if err != nil {
			return err
		}
	}
	last := options.Days * stepsPerDay
	if first >= last {
		return fmt.Errorf("HS94 climate: requested final day must follow checkpoint day %d", first/stepsPerDay)
	}
	for step := first + 1; step <= last; step++ {
		if err := c.advance(step, nil, nil); err != nil {
			return fmt.Errorf("HS94 climate at step %d: %w", step, err)
		}
		progress.WindMax = max(progress.WindMax, c.maximumWind())
		timeUS := int64(step) * stepUS
		if c.mass.Checks()+uint64(first) != uint64(step) {
			return fmt.Errorf("HS94 climate dry mass receipt missing at step %d", step)
		}
		if timeUS%hourUS == 0 {
			c.sealedUS = timeUS
			if options.HourlySeals != nil {
				if err := c.writeSummary(options.HourlySeals, step, progress.WindMax); err != nil {
					return fmt.Errorf("write HS94 hourly seal: %w", err)
				}
			}
		}
		if step%stepsPerDay != 0 {
			continue
		}
		day := step / stepsPerDay
		if day > 200 && day%10 == 0 {
			progress.sample(c, day)
		}
		if options.Summaries != nil {
			if err := c.writeSummary(options.Summaries, step, progress.WindMax); err != nil {
				return err
			}
		}
		if options.Checkpoint != "" && (day%15 == 0 || day == options.Days) {
			if err := c.save(options.Checkpoint, inputID, step, progress); err != nil {
				return err
			}
		}
	}
	result := climateResult{
		Days: options.Days, StepSeconds: int64(spec.dt), Steps: last, Epoch: epochID,
		ClockVersion: clockVersion, DryRule: dryRule, TimeUS: c.sealedUS, HourlySeals: c.sealedUS / hourUS,
		MassChecks: uint64(first) + c.mass.Checks(), MassKG: c.mass.TotalKG(), MassResidual: "0",
		WindMax: progress.WindMax, SampleDays: progress.SampleDays,
		ZonalWind:  means(progress.WindSum, len(progress.SampleDays)),
		ZonalTheta: means(progress.ThetaSum, len(progress.SampleDays)),
	}
	return json.NewEncoder(output).Encode(result)
}

func rows(spec caseSpec) [][]float64 {
	grid := make([][]float64, spec.levels())
	for k := range grid {
		grid[k] = make([]float64, spec.ny)
	}
	return grid
}

func means(sums [][]float64, count int) [][]float64 {
	if count == 0 {
		return nil
	}
	for _, row := range sums {
		for j := range row {
			row[j] /= float64(count)
		}
	}
	return sums
}

func (p *climateProgress) sample(c *caseHS94, day int) {
	spec := c.grid.spec
	for k := range spec.layers {
		for j := 0; j < spec.ny; j++ {
			var wind, theta float64
			row := k*spec.cells() + j*spec.nx
			for i := 0; i < spec.nx; i++ {
				wind += c.u[row+i]
				theta += c.theta[row+i]
			}
			p.WindSum[k][j] += wind / float64(spec.nx)
			p.ThetaSum[k][j] += theta / float64(spec.nx)
		}
	}
	p.SampleDays = append(p.SampleDays, day)
}

func (c *caseHS94) maximumWind() float64 {
	spec := c.grid.spec
	var largest float64
	for k := range spec.layers {
		for j := 0; j < spec.ny; j++ {
			row := k*spec.cells() + j*spec.nx
			for i := 0; i < spec.nx; i++ {
				index := row + i
				north := 0.0
				if j+1 != spec.ny {
					north = c.v[index+spec.nx]
				}
				u := (c.u[index] + c.u[row+east(i, spec.nx)]) * 0.5
				v := (c.v[index] + north) * 0.5
				largest = max(largest, float64(u*u)+float64(v*v), float64(c.u[index]*c.u[index]), float64(c.v[index]*c.v[index]))
			}
		}
	}
	return nearest.Sqrt(largest)
}

func (c *caseHS94) persistentFields() [][]float64 {
	return [][]float64{c.theta, c.u, c.v, c.w, c.eta, c.momentum.previousU, c.momentum.previousV, c.thermal.previous}
}

func (c *caseHS94) writeSummary(output io.Writer, step int, maximumWind float64) error {
	state := sha256.New()
	_, _ = io.WriteString(state, dryRule+":"+epochID+":"+clockVersion+":")
	addUint64(state, uint64(step))
	addUint64(state, uint64(c.sealedUS))
	addUint64(state, math.Float64bits(maximumWind))
	for _, values := range c.persistentFields() {
		addFloats(state, values)
	}
	for _, kg := range c.mass.Stocks() {
		addUint64(state, uint64(kg))
	}
	timeUS := int64(step) * int64(c.grid.spec.dt) * 1_000_000
	_, err := fmt.Fprintf(output, "{\"step\":%d,\"epoch_id\":%q,\"clock_version\":%q,\"dry_rule\":%q,\"t_us\":%q,\"sealed_t_us\":%q,\"mass_kg\":%q,\"sha256\":\"%x\"}\n",
		step, epochID, clockVersion, dryRule, fmt.Sprint(timeUS), fmt.Sprint(c.sealedUS), c.mass.TotalKG(), state.Sum(nil))
	return err
}

func arrayDigest(values []float64) string {
	state := sha256.New()
	addFloats(state, values)
	return hex.EncodeToString(state.Sum(nil))
}

func addFloats(state hash.Hash, values []float64) {
	var block [1024]byte
	for len(values) != 0 {
		count := min(len(block)/8, len(values))
		for i, value := range values[:count] {
			binary.BigEndian.PutUint64(block[8*i:], math.Float64bits(value))
		}
		_, _ = state.Write(block[:count*8])
		values = values[count:]
	}
}

func addUint64(state hash.Hash, value uint64) {
	var data [8]byte
	binary.BigEndian.PutUint64(data[:], value)
	_, _ = state.Write(data[:])
}
