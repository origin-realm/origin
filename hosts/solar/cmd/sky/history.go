package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

const (
	beforeLastStep = 209
	lastStep       = 210
	jplStep        = 100
	planetCount    = 8
)

var bodies = [...]string{"sun", "mercury", "venus", "earth", "mars", "jupiter", "saturn", "uranus", "neptune"}

type history struct {
	BeforeLast orbit.State
	Last       orbit.State
	JPL        orbit.State
	SHA256     string
}

func readHistory(path string) (history, error) {
	f, err := os.Open(path)
	if err != nil {
		return history{}, err
	}
	defer f.Close()
	hash := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(f, hash))
	scanner.Buffer(nil, 1<<20)
	var result history
	wanted := map[int]*orbit.State{beforeLastStep: &result.BeforeLast, lastStep: &result.Last, jplStep: &result.JPL}
	for line := 1; scanner.Scan(); line++ {
		var row struct {
			Aion struct {
				Event struct {
					Payload struct {
						Writes map[string]json.RawMessage
					}
				}
			}
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			return history{}, fmt.Errorf("history line %d: %w", line, err)
		}
		raw, ok := row.Aion.Event.Payload.Writes["entities.model.state"]
		if !ok {
			continue
		}
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return history{}, fmt.Errorf("history state at line %d: %w", line, err)
		}
		var state struct {
			Step       *int
			Positions  [][]float64
			Velocities [][]float64
			Spin       []float64
		}
		if err := json.Unmarshal([]byte(encoded), &state); err != nil {
			return history{}, fmt.Errorf("history state at line %d: %w", line, err)
		}
		if state.Step == nil {
			return history{}, fmt.Errorf("history state at line %d has no step", line)
		}
		target, ok := wanted[*state.Step]
		if !ok {
			continue
		}
		if target.Step != 0 || len(state.Positions) != len(target.Positions) ||
			len(state.Velocities) != len(target.Velocities) || len(state.Spin) != len(target.Spin) {
			return history{}, fmt.Errorf("history line %d: duplicated or malformed step %d", line, *state.Step)
		}
		*target = orbit.State{Step: *state.Step, Spin: orbit.Vec(state.Spin)}
		for i := range target.Positions {
			if len(state.Positions[i]) != 3 || len(state.Velocities[i]) != 3 {
				return history{}, fmt.Errorf("history line %d: expected Cartesian vectors", line)
			}
			target.Positions[i] = orbit.Vec(state.Positions[i])
			target.Velocities[i] = orbit.Vec(state.Velocities[i])
		}
		if _, err := orbit.IntegrateDay(*target, 0, 1); err != nil {
			return history{}, fmt.Errorf("history line %d: %w", line, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return history{}, err
	}
	for step, target := range wanted {
		if target.Step != step {
			return history{}, fmt.Errorf("history missing step %d", step)
		}
	}
	result.SHA256 = hex.EncodeToString(hash.Sum(nil))
	return result, nil
}

func sub(a, b orbit.Vec) orbit.Vec {
	return orbit.Vec{a[0] - b[0], a[1] - b[1], a[2] - b[2]}
}

func dot(a, b orbit.Vec) float64 { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }

func cross(a, b orbit.Vec) orbit.Vec {
	return orbit.Vec{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

func separation(a, b orbit.Vec) float64 {
	c := cross(a, b)
	return math.Atan2(math.Sqrt(dot(c, c)), dot(a, b)) * 180 / math.Pi
}

func planetDifferences(a, b orbit.State) (out [planetCount]float64) {
	for i := range out {
		out[i] = separation(sub(a.Positions[i+1], a.Positions[0]), sub(b.Positions[i+1], b.Positions[0]))
	}
	return out
}
