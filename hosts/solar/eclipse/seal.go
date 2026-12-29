package eclipse

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/origin-realm/origin/hosts/solar/ledger"
	"github.com/origin-realm/origin/hosts/solar/orbit"
)

const (
	seedSchema     = "origin.solar.eclipse.seed/v1"
	forecastSchema = "origin.solar.eclipse.forecast/v1"
	targetDate     = "2027-02-06"
)

type Bounds struct {
	Greatest  float64 `json:"greatest_s"`
	Local     float64 `json:"local_s"`
	Center    float64 `json:"center_km"`
	Magnitude float64 `json:"magnitude"`
	Duration  float64 `json:"duration_s"`
}

type config struct {
	Schema      string   `json:"schema"`
	Date        string   `json:"date"`
	SealTime    string   `json:"seal_time"`
	Rotation    rotation `json:"rotation"`
	Sites       []Site   `json:"sites"`
	Bounds      Bounds   `json:"bounds"`
	ErrorReport string   `json:"error_report_sha256"`
}

type seed struct {
	config
	Epoch float64     `json:"epoch_jd_tdb"`
	Orbit orbit.State `json:"initial_orbit"`
}

type dailyState struct {
	Day      int         `json:"day"`
	Orbit    orbit.State `json:"orbit"`
	Seed     *seed       `json:"seed,omitempty"`
	Forecast *forecast   `json:"forecast,omitempty"`
}

type forecast struct {
	Schema         string     `json:"schema"`
	SealTime       string     `json:"seal_time"`
	Epoch          float64    `json:"initial_epoch_jd_tdb"`
	Rotation       rotation   `json:"rotation"`
	DeltaT         float64    `json:"delta_t_s"`
	DeltaTLocalMax float64    `json:"dut1_3sigma_local_max_utc_s"`
	DeltaTUT1      float64    `json:"dut1_3sigma_greatest_ut1_s"`
	Bounds         Bounds     `json:"bounds"`
	ErrorReport    string     `json:"error_report_sha256"`
	CenterlineLand []landPass `json:"centerline_land_samples"`
	circumstances
}

func (s seed) target() (int, error) {
	if s.Schema != seedSchema || s.Date != targetDate || s.Epoch != orbit.InitialJulianDateTDB || s.Orbit != orbit.Initial() {
		return 0, fmt.Errorf("expected %s with the original solar epoch and %s target", seedSchema, targetDate)
	}
	stamp, err := time.Parse(time.RFC3339Nano, s.SealTime)
	day, _ := time.Parse(time.DateOnly, s.Date)
	if err != nil || stamp.Before(epoch) || !stamp.Before(day) {
		return 0, errors.New("seal_time must be a clock reading between model epoch and target date")
	}
	r := s.Rotation
	if r.TAIMinusUTC != 37 || math.Abs(r.DUT1) > 0.9 || math.Abs(r.DUT1Next) > 0.9 ||
		r.Sigma <= 0 || r.Sigma > 0.9 || r.Source == "" {
		return 0, errors.New("invalid IERS rotation parameters")
	}
	b := s.Bounds
	if b.Greatest <= 0 || b.Local <= 0 || b.Center <= 0 || b.Magnitude <= 0 || b.Duration <= 0 ||
		len(s.ErrorReport) != len("sha256:")+64 || !strings.HasPrefix(s.ErrorReport, "sha256:") {
		return 0, errors.New("positive historical bounds and their report fingerprint are required")
	}
	if len(s.Sites) < 3 || len(s.Sites) > 5 {
		return 0, errors.New("provide three to five sites")
	}
	ids := make(map[string]bool)
	for _, site := range s.Sites {
		if site.ID == "" || site.Name == "" || ids[site.ID] || math.Abs(site.Lat) > 90 ||
			math.Abs(site.Lon) > 180 || site.Elevation < -500 || site.Elevation > 10000 {
			return 0, fmt.Errorf("invalid or duplicate site %q", site.ID)
		}
		ids[site.ID] = true
	}
	return dayIndex(day), nil
}

func eclipseRule(s seed, day int) ledger.Rule {
	return ledger.Rule{
		Kind: ledger.EclipseKind, Steps: day + 1,
		Initial: func() ([]byte, error) {
			return json.Marshal(dailyState{Orbit: s.Orbit, Seed: &s})
		},
		Next: func(step int, previous []byte, _ bool) ([]byte, error) {
			var prev dailyState
			if err := json.Unmarshal(previous, &prev); err != nil {
				return nil, err
			}
			if prev.Day != step-1 {
				return nil, fmt.Errorf("eclipse clock: expected day %d, got %d", step-1, prev.Day)
			}
			next := dailyState{Day: step}
			var err error
			next.Orbit, err = stepDay(prev.Orbit, 1)
			if err != nil {
				return nil, err
			}
			if step == 1 {
				// The native genesis event commits to the state hash but does
				// not carry all initial bytes. Its first grant preserves the
				// seed so another process can reconstruct genesis from the journal.
				next.Seed = &s
			}
			if prev.Day == day {
				d, err := findDay(day, prev.Orbit, s.Rotation)
				if err != nil {
					return nil, err
				}
				if d == nil {
					return nil, errors.New("no central eclipse was derived from the orbit on the target date")
				}
				next.Forecast, err = buildForecast(s, d)
				if err != nil {
					return nil, fmt.Errorf("map eclipse centerline: %w", err)
				}
			}
			return json.Marshal(next)
		},
	}
}

func buildForecast(s seed, d *eclipseDay) (*forecast, error) {
	base := d.summarize(s.Sites, true)
	land, err := labelLand(base.CentralPath)
	if err != nil {
		return nil, err
	}
	delta := 3 * s.Rotation.Sigma
	maxShift := 0.0
	for _, sign := range []float64{-1, 1} {
		trial := *d
		trial.rot.DUT1 += sign * delta
		trial.rot.DUT1Next += sign * delta
		for i, site := range s.Sites {
			times := trial.local(site)
			for key, t := range times.contacts {
				stamp, ok := base.Sites[i].Contacts[key]
				if !ok {
					continue
				}
				ref, _ := time.Parse(time.RFC3339Nano, stamp)
				shift := math.Abs(trial.rot.utc(t)*secondsPerDay - ref.Sub(dayDate(d.day)).Seconds())
				maxShift = math.Max(shift, maxShift)
			}
		}
	}
	return &forecast{Schema: forecastSchema, SealTime: s.SealTime, Epoch: s.Epoch, Rotation: s.Rotation,
		DeltaT:         s.Rotation.ttUTC() - s.Rotation.dut1(d.greatest),
		DeltaTLocalMax: math.Ceil(maxShift*1000) / 1000, DeltaTUT1: delta,
		Bounds: s.Bounds, ErrorReport: s.ErrorReport, CenterlineLand: land, circumstances: base}, nil
}

// ReadBootstrap is only a seed discovery step, never an acceptance check.
// Verify verifies the seed against the genesis commitment and replays all laws.
func readBootstrap(dir string) (seed, error) {
	var s seed
	f, err := os.Open(filepath.Join(dir, "history.jsonl"))
	if err != nil {
		return s, err
	}
	defer f.Close()
	reader := bufio.NewScanner(f)
	reader.Buffer(make([]byte, 8192), 1<<20)
	for i := 0; i < 5; i++ {
		if !reader.Scan() {
			if reader.Err() != nil {
				return s, reader.Err()
			}
			return s, errors.New("ledger is missing the first day; resume the original seal")
		}
	}
	var entry struct {
		Aion struct {
			Event struct {
				Payload struct {
					Writes map[string]json.RawMessage
				}
			}
		}
	}
	var state string
	var first dailyState
	if json.Unmarshal(reader.Bytes(), &entry) != nil ||
		json.Unmarshal(entry.Aion.Event.Payload.Writes["entities.model.state"], &state) != nil ||
		json.Unmarshal([]byte(state), &first) != nil || first.Day != 1 || first.Seed == nil {
		return s, errors.New("ledger does not contain a v1 eclipse bootstrap grant")
	}
	return *first.Seed, nil
}

func readConfig(path string) (seed, error) {
	var c config
	raw, err := os.ReadFile(path)
	if err != nil {
		return seed{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return seed{}, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return seed{}, errors.New("configuration must contain exactly one JSON object")
	}
	return seed{config: c, Epoch: orbit.InitialJulianDateTDB, Orbit: orbit.Initial()}, nil
}

// Seal runs the daily ORIGIN law to the target date. The last grant records
// the prediction, not just a state from which a separate tool could predict.
func Seal(dir, configPath string) ([]byte, error) {
	s, err := readConfig(configPath)
	if err != nil {
		return nil, err
	}
	day, err := s.target()
	if err != nil {
		return nil, err
	}
	h, err := ledger.Run(dir, eclipseRule(s, day), day+1)
	if err != nil {
		return nil, err
	}
	return exportForecast(h, day)
}

// Replay consumes only the ledger and the executable implementation of its
// versioned law. It does not read the run configuration or reference tables.
func Replay(dir string) ([]byte, error) {
	s, err := readBootstrap(dir)
	if err != nil {
		return nil, err
	}
	day, err := s.target()
	if err != nil {
		return nil, err
	}
	h, err := ledger.Verify(dir, eclipseRule(s, day))
	if err != nil {
		return nil, err
	}
	return exportForecast(h, day)
}

func exportForecast(h ledger.History, day int) ([]byte, error) {
	if len(h.States) != day+2 {
		return nil, errors.New("ledger has not reached the forecast grant; resume the original seal")
	}
	var last dailyState
	err := json.Unmarshal(h.States[day+1], &last)
	if err != nil || last.Forecast == nil {
		return nil, errors.New("ledger is missing the forecast in the final grant")
	}
	return formatted(last.Forecast)
}

// Fingerprint hashes both logical ledger files by name and exact bytes.
// owner.lock is a mutex, not part of the ledger contents.
func Fingerprint(dir string) ([]byte, error) {
	if _, err := Replay(dir); err != nil {
		return nil, err
	}
	const manifestHeader = "origin.solar.eclipse.ledger-fingerprint/v1\n"
	manifest := manifestHeader
	for _, name := range []string{"history.jsonl", "cut.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		manifest += fmt.Sprintf("sha256:%x  %s\n", sha256.Sum256(raw), name)
	}
	return []byte(fmt.Sprintf("sha256:%x  ledger\n%s", sha256.Sum256([]byte(manifest)), manifest)), nil
}
