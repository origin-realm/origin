package dyn

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

type climateCheckpoint struct {
	Version      int             `json:"version"`
	Rule         string          `json:"rule"`
	Epoch        string          `json:"epoch_id"`
	ClockVersion string          `json:"clock_version"`
	Input        string          `json:"initial_sha256"`
	TimeUS       int64           `json:"t_us,string"`
	Steps        int             `json:"steps"`
	Fields       [][]float64     `json:"fields"`
	Mass         []int64         `json:"dry_mass_kg"`
	Progress     climateProgress `json:"statistics"`
}

func (c *caseHS94) save(path, inputID string, step int, progress climateProgress) error {
	if c.sealedUS != int64(step)*int64(c.grid.spec.dt)*1_000_000 {
		return fmt.Errorf("HS94 checkpoint: step %d does not end at a sealed hour", step)
	}
	checkpoint := climateCheckpoint{
		Version: 1, Rule: dryRule, Epoch: epochID, ClockVersion: clockVersion, Input: inputID,
		TimeUS: c.sealedUS, Steps: step, Fields: c.persistentFields(), Mass: c.mass.Stocks(), Progress: progress,
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".hs94-checkpoint-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err := json.NewEncoder(temp).Encode(checkpoint); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func (c *caseHS94) restore(path, inputID string, progress *climateProgress) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	const maxSize = 32 << 20
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() > maxSize {
		return 0, fmt.Errorf("HS94 checkpoint: file exceeds %d bytes", maxSize)
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var checkpoint climateCheckpoint
	if err := decoder.Decode(&checkpoint); err != nil {
		return 0, fmt.Errorf("HS94 checkpoint: %w", err)
	}
	var extra json.RawMessage
	if decoder.Decode(&extra) != io.EOF {
		return 0, fmt.Errorf("HS94 checkpoint: unexpected trailing data")
	}
	if checkpoint.Version != 1 || checkpoint.Rule != dryRule || checkpoint.Epoch != epochID ||
		checkpoint.ClockVersion != clockVersion || checkpoint.Input != inputID {
		return 0, fmt.Errorf("HS94 checkpoint: expected version 1, rule %s, clock %s and the original initial field", dryRule, clockVersion)
	}
	spec := c.grid.spec
	stepUS := int64(spec.dt) * 1_000_000
	if checkpoint.TimeUS <= 0 || checkpoint.TimeUS > 1200*dayUS || checkpoint.TimeUS%dayUS != 0 ||
		int(checkpoint.TimeUS/stepUS) != checkpoint.Steps {
		return 0, fmt.Errorf("HS94 checkpoint: step %d does not match a complete model day at %d microseconds", checkpoint.Steps, checkpoint.TimeUS)
	}
	fields := c.persistentFields()
	if len(checkpoint.Fields) != len(fields) {
		return 0, fmt.Errorf("HS94 checkpoint: missing integrator history")
	}
	for i, saved := range checkpoint.Fields {
		if len(saved) != len(fields[i]) || !finite(saved) {
			return 0, fmt.Errorf("HS94 checkpoint: invalid field %d", i)
		}
	}
	if !checkpoint.Progress.valid(spec, int(checkpoint.TimeUS/dayUS)) {
		return 0, fmt.Errorf("HS94 checkpoint: invalid climate statistics")
	}
	if err := c.mass.Restore(checkpoint.Mass); err != nil {
		return 0, fmt.Errorf("HS94 checkpoint: %w", err)
	}
	for i, saved := range checkpoint.Fields {
		copy(fields[i], saved)
	}
	c.sealedUS = checkpoint.TimeUS
	*progress = checkpoint.Progress
	return checkpoint.Steps, nil
}

func (p climateProgress) valid(spec caseSpec, day int) bool {
	if p.WindMax < 0 || math.IsNaN(p.WindMax) || math.IsInf(p.WindMax, 0) ||
		len(p.SampleDays) != max(0, day/10-20) {
		return false
	}
	for index, sampled := range p.SampleDays {
		if sampled != 210+index*10 {
			return false
		}
	}
	for _, grid := range [][][]float64{p.WindSum, p.ThetaSum} {
		if len(grid) != spec.levels() {
			return false
		}
		for _, row := range grid {
			if len(row) != spec.ny || !finite(row) {
				return false
			}
			if len(p.SampleDays) == 0 {
				for _, sum := range row {
					if sum != 0 {
						return false
					}
				}
			}
		}
	}
	return true
}

func finite(values []float64) bool {
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return false
		}
	}
	return true
}
