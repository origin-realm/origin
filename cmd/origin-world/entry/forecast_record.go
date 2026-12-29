package entry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"

	"github.com/origin-realm/origin/worldpack/pack"
)

type forecastReceipt struct {
	Plan     string      `json:"plan_digest"`
	Arm      string      `json:"arm"`
	History  string      `json:"history"`
	Parent   forecastCut `json:"parent"`
	End      forecastCut `json:"end"`
	EndValue float64     `json:"end_value"`
}

type forecastResult struct {
	Plan            string          `json:"plan_digest"`
	Selected        string          `json:"selected"`
	Change          forecastReceipt `json:"change"`
	Against         forecastReceipt `json:"against"`
	Outcome         string          `json:"outcome"`
	Probability     float64         `json:"p_change_wins"`
	Brier           float64         `json:"brier"`
	SelectedGain    float64         `json:"selected_gain"`
	OtherGain       float64         `json:"other_gain"`
	ChangeAdvantage float64         `json:"change_advantage"`
	SelectedSteps   int             `json:"selected_steps"`
	ResearchSteps   int             `json:"research_steps"`
}

func forecastDigest(raw []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func (e Engine) forecastFolder(world, name string) (string, error) {
	if !valid(name) {
		return "", bad("Invalid forecast case name")
	}
	if err := cleanPath(e.Root, world, ".forecast", name); err != nil {
		return "", err
	}
	return filepath.Join(e.Root, world, ".forecast", name), nil
}

// Exclusive files are never overwritten. A crash may leave an incomplete case,
// but it cannot produce a verified settlement or be retried as a fresh case.
func writeForecast(path string, value any) (string, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", err
	}
	if err := syncForecastDirectory(filepath.Dir(path)); err != nil {
		return "", err
	}
	return forecastDigest(raw), nil
}

func syncForecastDirectory(path string) error {
	// Windows has no directory fsync (as with timeline's publication path).
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func readForecastFile(path string, out any) (string, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return "", errors.New("forecast: expected a small ordinary case file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if err := object(raw); err != nil {
		return "", err
	}
	if err := strict(raw, out); err != nil {
		return "", err
	}
	return forecastDigest(raw), nil
}

func (e Engine) forecastReceipt(w pack.World, p forecastPlan, pin, arm string, fresh bool) (forecastReceipt, error) {
	name, operation := p.option(arm)
	if err := cleanPath(e.Root, w.ID, name); err != nil {
		return forecastReceipt{}, err
	}
	h, err := e.session(w).Verify(filepath.Join(e.Root, w.ID, name))
	if err != nil {
		return forecastReceipt{}, err
	}
	head := len(h.States) - 1
	if h.ForkAt != p.Goal.At || h.ForkDigest != p.SourceCut.Digest ||
		head < p.Goal.To || (fresh && head != p.Goal.To) {
		return forecastReceipt{}, errors.New("forecast: native branch did not inherit and complete the planned window")
	}

	forked, steps := false, 0
	var end forecastCut
	for _, event := range h.Events {
		if event.Position <= p.SourceCut.Position {
			continue
		}
		if !forked {
			if event.Kind != "fork" || event.Parent != p.Source || event.Step != p.Goal.At ||
				event.Digest != p.SourceCut.Digest || !bytes.Equal(event.Payload, operation) {
				return forecastReceipt{}, errors.New("forecast: native fork does not match the candidate")
			}
			forked = true
			continue
		}
		if event.Step > p.Goal.To {
			break
		}
		steps++
		if event.Kind != "step" || event.Step != p.Goal.At+steps ||
			!bytes.Equal(event.Payload, []byte("{}")) {
			return forecastReceipt{}, errors.New("forecast: native window contains an unexpected action")
		}
		end = forecastCut{event.Position, event.Digest}
	}
	if !forked || steps != p.Goal.To-p.Goal.At || end.Digest == "" {
		return forecastReceipt{}, errors.New("forecast: missing native end anchor")
	}
	value, err := forecastMetric(w, h.States[p.Goal.To], p.Goal.Metric)
	if err != nil {
		return forecastReceipt{}, err
	}
	return forecastReceipt{pin, arm, name, p.SourceCut, end, value}, nil
}

func (e Engine) forecastSettlement(w pack.World, dir string, p forecastPlan, pin string) (forecastResult, error) {
	if err := cleanPath(e.Root, w.ID, p.Source); err != nil {
		return forecastResult{}, err
	}
	h, err := e.session(w).Verify(filepath.Join(e.Root, w.ID, p.Source))
	if err != nil {
		return forecastResult{}, err
	}
	if p.Goal.At >= len(h.States) || forecastDigest(h.States[p.Goal.At]) != p.SourceState {
		return forecastResult{}, errors.New("forecast: source no longer has the recorded state")
	}
	position, digest, scope, _ := answerAnchor(h, p.Goal.At)
	if position != p.SourceCut.Position || (scope == "position" && digest != p.SourceCut.Digest) {
		return forecastResult{}, errors.New("forecast: source no longer has the recorded cut")
	}
	// When a source is later extended, a fork at the original step still
	// proves that exact prefix via native ancestry verification on both arms.
	before, err := forecastMetric(w, h.States[p.Goal.At], p.Goal.Metric)
	if err != nil || before != p.Before {
		return forecastResult{}, errors.New("forecast: source metric differs from the plan")
	}

	result := forecastResult{Plan: pin, Selected: p.Selected, Probability: p.Probability}
	for _, receipt := range []*forecastReceipt{&result.Change, &result.Against} {
		arm := forecastChange
		if receipt == &result.Against {
			arm = forecastAgainst
		}
		if _, err := readForecastFile(filepath.Join(dir, arm+".json"), receipt); err != nil {
			return forecastResult{}, err
		}
		expected, err := e.forecastReceipt(w, p, pin, arm, false)
		if err != nil {
			return forecastResult{}, err
		}
		if *receipt != expected {
			return forecastResult{}, errors.New("forecast: receipt disagrees with case or native cut")
		}
	}
	if result.Change.End == result.Against.End {
		return forecastResult{}, errors.New("forecast: both arms claim the same native end anchor")
	}
	sign := 1.0
	if p.Goal.Direction == "min" {
		sign = -1
	}
	changeGain := sign * (result.Change.EndValue - p.Before)
	againstGain := sign * (result.Against.EndValue - p.Before)
	result.ChangeAdvantage = sign * (result.Change.EndValue - result.Against.EndValue)
	if finite(changeGain) == nil || finite(againstGain) == nil || finite(result.ChangeAdvantage) == nil {
		return forecastResult{}, errors.New("forecast: non-finite gain")
	}
	result.SelectedGain, result.OtherGain = changeGain, againstGain
	if p.Selected == forecastAgainst {
		result.SelectedGain, result.OtherGain = againstGain, changeGain
	}
	result.Outcome = forecastTie
	observation := 0.0
	switch {
	case result.ChangeAdvantage > 0:
		result.Outcome, observation = forecastChange, 1
	case result.ChangeAdvantage < 0:
		result.Outcome = forecastAgainst
	}
	result.Brier = (p.Probability - observation) * (p.Probability - observation)
	result.SelectedSteps = p.Goal.To - p.Goal.At
	result.ResearchSteps = result.SelectedSteps
	return result, nil
}

func (e Engine) readForecast(w pack.World, name string) (forecastPlan, forecastResult, error) {
	var p forecastPlan
	var recorded forecastResult
	dir, err := e.forecastFolder(w.ID, name)
	if err != nil {
		return p, recorded, err
	}
	pin, err := readForecastFile(filepath.Join(dir, "prediction.json"), &p)
	if err != nil {
		return p, recorded, err
	}
	if !p.valid(w, name) {
		return p, recorded, errors.New("forecast: plan is not valid for this case")
	}
	if _, err := readForecastFile(filepath.Join(dir, "settlement.json"), &recorded); err != nil {
		return p, recorded, err
	}
	found, err := e.forecastSettlement(w, dir, p, pin)
	if err != nil {
		return p, recorded, err
	}
	if !reflect.DeepEqual(recorded, found) {
		return p, found, errors.New("forecast: settlement does not match the native receipts")
	}
	return p, found, nil
}
