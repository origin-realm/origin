package eclipse

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"time"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

type historicalInput struct {
	Events []struct {
		Date   string `json:"date"`
		Points []struct {
			UT1 string  `json:"ut1"`
			Lat float64 `json:"lat_deg"`
			Lon float64 `json:"lon_deg"`
		} `json:"points"`
	} `json:"events"`
}

type comparisonSite struct {
	UT1      string            `json:"ut1"`
	Contacts map[string]string `json:"contacts"`
}

type historicEvent struct {
	circumstances
	Points []*pathPoint     `json:"comparison_points"`
	Local  []comparisonSite `json:"comparison_local"`
}

type historicalReport struct {
	Schema string          `json:"schema"`
	Events []historicEvent `json:"events"`
}

func taiMinusUTC(day int) int {
	switch {
	case day >= dayIndex(time.Date(2017, 1, 1, 0, 0, 0, 0, time.UTC)):
		return 37
	case day >= dayIndex(time.Date(2015, 7, 1, 0, 0, 0, 0, time.UTC)):
		return 36
	case day >= dayIndex(time.Date(2012, 7, 1, 0, 0, 0, 0, time.UTC)):
		return 35
	default:
		return 34
	}
}

func loadRotation(path string) (map[int]float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := csv.NewReader(f)
	header, err := reader.Read()
	if err != nil || len(header) != 2 || header[0] != "utc_date" || header[1] != "ut1_minus_utc_s" {
		return nil, fmt.Errorf("rotation CSV: expected utc_date,ut1_minus_utc_s")
	}
	values := make(map[int]float64)
	for {
		row, err := reader.Read()
		if err == io.EOF {
			return values, nil
		}
		if err != nil {
			return nil, err
		}
		day, err := time.Parse(time.DateOnly, row[0])
		val, numErr := strconv.ParseFloat(row[1], 64)
		if err != nil || numErr != nil || !(math.Abs(val) <= 0.9) {
			return nil, fmt.Errorf("rotation CSV: invalid row %v", row)
		}
		i := dayIndex(day)
		if _, duplicate := values[i]; duplicate {
			return nil, fmt.Errorf("rotation CSV: duplicate date %s", row[0])
		}
		values[i] = val
	}
}

// Hindcast walks every day backward from the same genesis state, detects
// central eclipses without reading the NASA reference, then samples at the
// reference coordinates and times only for evaluation.
func Hindcast(reference, eop, rehearsal string) ([]byte, error) {
	rotationByDay, err := loadRotation(eop)
	if err != nil {
		return nil, err
	}
	earliest := dayIndex(time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC))
	latest := dayIndex(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	// Days after the start of the integrator are part of the historical
	// census too, and are checked by the same forward daily stepping.
	detected := make(map[string]*eclipseDay)
	checkDay := func(day int, state orbit.State) error {
		dut1, ok := rotationByDay[day]
		next, nextOK := rotationByDay[day+1]
		if !ok || !nextOK {
			return fmt.Errorf("rotation CSV: missing %s or following day", dayDate(day).Format(time.DateOnly))
		}
		tai := taiMinusUTC(day)
		next -= float64(taiMinusUTC(day+1) - tai) // interpolate across a leap without a false slope
		d, err := findDay(day, state, rotation{TAIMinusUTC: tai, DUT1: dut1, DUT1Next: next})
		if err == nil && d != nil {
			detected[dayDate(day).Format(time.DateOnly)] = d
		}
		return err
	}
	state := orbit.Initial()
	for day := 0; day <= latest; day++ {
		if err := checkDay(day, state); err != nil {
			return nil, err
		}
		state, err = stepDay(state, 1)
		if err != nil {
			return nil, err
		}
	}
	state = orbit.Initial()
	for day := -1; day >= earliest; day-- {
		state, err = stepDay(state, -1)
		if err != nil {
			return nil, err
		}
		if err := checkDay(day, state); err != nil {
			return nil, err
		}
	}
	var ref historicalInput
	raw, err := os.ReadFile(reference)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return nil, err
	}
	var sites []Site
	if rehearsal != "" {
		raw, err := os.ReadFile(rehearsal)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &sites); err != nil {
			return nil, err
		}
	}
	out := historicalReport{Schema: "origin.solar.eclipse.history/v1"}
	for day := earliest; day <= latest; day++ {
		d := detected[dayDate(day).Format(time.DateOnly)]
		if d == nil {
			continue
		}
		var at []Site
		if dayDate(day).Format(time.DateOnly) == "2026-08-12" {
			at = sites
		}
		result := historicEvent{circumstances: d.summarize(at, false)}
		for _, e := range ref.Events {
			if e.Date != result.Date {
				continue
			}
			for _, p := range e.Points {
				u, err := time.Parse(time.RFC3339Nano, p.UT1)
				if err != nil {
					return nil, fmt.Errorf("reference path time %q: %w", p.UT1, err)
				}
				t := d.rot.fromUT1(u.Sub(dayDate(day)).Seconds() / secondsPerDay)
				if t < -0.45 || t > 1.45 {
					return nil, fmt.Errorf("reference path time %q lies outside the calculated day", p.UT1)
				}
				point, ok := d.point(t)
				if ok {
					point.UT1 = p.UT1
					result.Points = append(result.Points, &point)
				} else {
					result.Points = append(result.Points, nil)
				}
				local := d.local(Site{Lat: p.Lat, Lon: p.Lon})
				contacts := make(map[string]string)
				for key, t := range local.contacts {
					contacts[key] = timestamp(day, d.rot.ut1(t))
				}
				result.Local = append(result.Local, comparisonSite{p.UT1, contacts})
			}
		}
		out.Events = append(out.Events, result)
	}
	return formatted(out)
}

func formatted(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}
