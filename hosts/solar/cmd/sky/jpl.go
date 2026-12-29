package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

func compareJPL(ledger history, path string) ([]planetCheck, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var reference struct {
		Source  string
		JD      float64 `json:"jd_tdb"`
		Center  string
		Frame   string
		Vectors map[string]struct {
			ID  int
			Row string
			XYZ []float64 `json:"xyz_au"`
		}
	}
	if err := json.Unmarshal(data, &reference); err != nil {
		return nil, err
	}
	if reference.JD != orbit.InitialJulianDateTDB-jplStep*36525 || reference.Frame != "J2000 ecliptic" ||
		reference.Center != "solar system barycenter" || reference.Source != "NASA/JPL Solar System Dynamics, Horizons DE441" ||
		len(reference.Vectors) != len(bodies) {
		return nil, fmt.Errorf("wrong Horizons source, epoch, coordinate frame or body count")
	}
	ids := [...]int{10, 199, 299, 399, 4, 5, 6, 7, 8}
	var model orbit.State
	for i, name := range bodies {
		v := reference.Vectors[name]
		fields := strings.Split(v.Row, ",")
		if v.ID != ids[i] || len(v.XYZ) != 3 || len(fields) < 5 {
			return nil, fmt.Errorf("missing or mismatched Horizons vector for %s", name)
		}
		for j, expected := range []float64{reference.JD, v.XYZ[0], v.XYZ[1], v.XYZ[2]} {
			index := j
			if j > 0 {
				index++ // skip formatted calendar date in the original row
			}
			value, err := strconv.ParseFloat(strings.TrimSpace(fields[index]), 64)
			if err != nil || value != expected {
				return nil, fmt.Errorf("inconsistent Horizons response row for %s", name)
			}
		}
		model.Positions[i] = orbit.Vec(v.XYZ)
		if i > 0 && model.Positions[i] == model.Positions[0] {
			return nil, fmt.Errorf("zero Horizons heliocentric vector for %s", name)
		}
	}
	var checks []planetCheck
	for i, delta := range planetDifferences(ledger.JPL, model) {
		checks = append(checks, planetCheck{bodies[i+1], delta, 1})
	}
	return checks, nil
}
