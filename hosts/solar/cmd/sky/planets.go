package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

const (
	zeroJD    = -5236809.5
	lastDay   = 730
	step210JD = orbit.InitialJulianDateTDB - lastStep*36525
	backDays  = int(step210JD - zeroJD)
	rowBytes  = len(bodies) * 6 * 8
)

type planetSeries struct {
	Data          []byte
	AtZero        []planetCheck
	Convergence   []planetCheck
	Daily         [][planetCount]float64
	WorstDays     map[string]int
	SunLongitude  float64
	SpreadDayZero float64
	SpreadDayTen  float64
}

func buildPlanets(initial orbit.State) (planetSeries, error) {
	coarse, fine := initial, initial
	for day := 1; day <= backDays; day++ {
		var err error
		coarse, fine, err = walkDay(coarse, fine, -1)
		if err != nil {
			return planetSeries{}, fmt.Errorf("%d days back from step 210: %w", day, err)
		}
	}
	result := planetSeries{
		WorstDays: make(map[string]int, planetCount), Daily: make([][planetCount]float64, 0, lastDay+1),
		SunLongitude: orbit.SunLongitudeOfDate(fine), SpreadDayZero: spread(fine),
	}
	for i, delta := range planetDifferences(coarse, fine) {
		result.AtZero = append(result.AtZero, planetCheck{bodies[i+1], delta, 0.005})
		result.WorstDays[bodies[i+1]] = 0
	}
	result.Convergence = append([]planetCheck(nil), result.AtZero...)
	data := bytes.NewBuffer(make([]byte, 0, (lastDay+1)*rowBytes))
	for day := 0; day <= lastDay; day++ {
		differences := planetDifferences(coarse, fine)
		result.Daily = append(result.Daily, differences)
		for i, delta := range differences {
			if delta > result.Convergence[i].Degrees {
				result.Convergence[i].Degrees = delta
				result.WorstDays[bodies[i+1]] = day
			}
		}
		var row [len(bodies)][6]float64
		for i := range row {
			x, v := fine.Positions[i], fine.Velocities[i]
			row[i] = [6]float64{x[0], x[1], x[2], v[0], v[1], v[2]}
		}
		if err := binary.Write(data, binary.LittleEndian, row); err != nil {
			return planetSeries{}, err
		}
		if day == 10 {
			result.SpreadDayTen = spread(fine)
		}
		if day < lastDay {
			var err error
			coarse, fine, err = walkDay(coarse, fine, 1)
			if err != nil {
				return planetSeries{}, fmt.Errorf("day %d: %w", day+1, err)
			}
		}
	}
	result.Data = data.Bytes()
	return result, nil
}

func walkDay(coarse, fine orbit.State, direction float64) (orbit.State, orbit.State, error) {
	coarse, err := orbit.IntegrateEphemerisStep(coarse, direction)
	if err != nil {
		return coarse, fine, err
	}
	for range 2 {
		fine, err = orbit.IntegrateEphemerisStep(fine, direction/2)
		if err != nil {
			return coarse, fine, err
		}
	}
	return coarse, fine, nil
}

// The shortest enclosing arc, not the maximum deviation from a mean.
func spread(s orbit.State) float64 {
	var longitudes [4]float64
	for i, body := range [...]int{1, 2, 5, 6} {
		d := sub(s.Positions[body], s.Positions[0])
		longitudes[i] = math.Atan2(d[1], d[0])
	}
	// One of the four directions must be at the start of the shortest arc.
	width := 2 * math.Pi
	for _, start := range longitudes {
		var furthest float64
		for _, end := range longitudes {
			furthest = math.Max(furthest, math.Mod(end-start+2*math.Pi, 2*math.Pi))
		}
		width = math.Min(width, furthest)
	}
	return width * 180 / math.Pi
}
