package earth

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean"
	"github.com/origin-realm/origin/world/earth/stability"
)

type V2DiagnosticSelection struct {
	Cells       []int
	From, Until int
}

type V2Diagnostics struct {
	Verification     string                `json:"verification"`
	ParametersSHA256 string                `json:"physics_parameters_sha256"`
	Stability        stability.Report      `json:"stability"`
	Climatology      stability.Climatology `json:"climatology"`
	Samples          []V2DiagnosticSample  `json:"samples,omitempty"`
}

// V2DiagnosticSample exposes only requested points from the same native
// semantic replay, with each point bound to its receipt and physical interval.
type V2DiagnosticSample struct {
	Day, Cell            int
	StateSHA256          string
	Anchor               chronos.PrefixAnchor
	Geometry             model.Cell
	Forcing              model.Forcing
	SurfaceSWMilliWPerM2 int32
	Before, After        model.V2CellState
	Temperature          model.Temperatures
	Water                model.WaterFlux
	Flora                model.FloraFlux
	RunoffInKg           int64
}

// DiagnoseV2 recomputes the complete native history with the archived physical
// operators. A failed/incomplete climate report is distinct from a native replay
// error. No provisional observation is published or used for a world write.
func (r Runner) DiagnoseV2(selection V2DiagnosticSelection) (V2Diagnostics, error) {
	s, out, err := r.openV2()
	if err != nil {
		return V2Diagnostics{}, err
	}
	for _, cell := range selection.Cells {
		if cell < 0 || cell >= len(s.layout.Cells) {
			return V2Diagnostics{}, fmt.Errorf("earth V2 diagnostics: sample cell %d is outside the fixed grid", cell)
		}
	}
	cells := slices.Clone(selection.Cells)
	slices.Sort(cells)
	if len(slices.Compact(slices.Clone(cells))) != len(cells) {
		return V2Diagnostics{}, errors.New("earth V2 diagnostics: sample cells must be unique")
	}
	if len(cells) > 0 && (selection.From < 1 || selection.Until < selection.From) {
		return V2Diagnostics{}, errors.New("earth V2 diagnostics: samples require a positive closed day interval")
	}

	var observer *stability.Replay
	var samples []V2DiagnosticSample
	var runID string
	cover := make([]int32, len(s.layout.Cells))
	history, err := s.native(out).VerifyDiagnostics(native.ReplayDiagnostics{
		Open: func(plan native.History) error {
			if len(cells) > 0 && selection.Until > len(plan.Days) {
				return errors.New("earth V2 diagnostics: sample interval includes an uncommitted day")
			}
			runID = string(plan.RunID)
			program := buildRevision()
			p := s.parameters.Climate
			config := stability.Config{
				RunID: runID, WorldHash: string(plan.WorldHash), SourceSHA256: s.source.InputSHA256,
				ProgramRevision: program, Scenario: p.ID, InitialAnchor: plan.Cuts[0],
				SeaIceDensityKgM3: float64(s.parameters.SeaIceDensityKgM3),
				Physics: stability.Physics{
					CO2MilliPPM: p.Gases.CO2MilliPPM, CH4PPB: p.Gases.CH4MilliPPB / 1000, N2OPPB: p.Gases.N2OMilliPPB / 1000,
					EccentricityMillionths:     int32(math.Round(p.Orbit.Eccentricity * 1e6)),
					ObliquityMilliDeg:          int32(math.Round(p.Orbit.ObliquityDeg * 1000)),
					PerihelionMinus180MilliDeg: int32(math.Round((p.Orbit.SolarPerihelionDeg - 180) * 1000)),
					EquinoxDayOfYear:           int(p.Orbit.VernalEquinoxDay) + 1,
				},
				VerifyFixedGeometry: func(binding stability.FixedGeometryBinding) error {
					if binding.SourceSHA256 != s.source.InputSHA256 || binding.WorldHash != string(plan.WorldHash) || binding.ProgramRevision != program {
						return errors.New("earth V2 diagnostics: fixed evidence names a different source, program or world")
					}
					return verifyV2DiagnosticGeometry(out, s.source, binding.Grid)
				},
			}
			observer, err = stability.NewReplay(s.layout, s.initial, s.input.At, config, plan)
			return err
		},
		Day: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) error {
			result := s.daily
			for index, state := range result.State {
				cover[index] = v2MarineOpticalCover(state.Physical.Water.SeaIceKg, s.layout.Cells[index].OpenSeaM2)
			}
			// The archived operator combines some oceanic snow into the
			// floating solid stock. This optical cover is used by the actual
			// physical operator, but cannot certify independent ice thickness.
			if err := observer.ObserveV2(stability.V2Day{
				Before: s.previous, After: result.State,
				Evidence: stability.Day{
					RunID: runID, Receipt: receipt, Anchor: anchor, Trace: result.Trace,
					AirFaces: result.AirFaces, SeaFaces: result.SeaFaces, Drivers: s.drivers,
					Audit: result.Budget, SeaIceCoverPPM: cover,
				},
			}); err != nil {
				return err
			}
			if receipt.Day >= selection.From && receipt.Day <= selection.Until {
				for _, index := range cells {
					trace := result.Trace[index]
					samples = append(samples, V2DiagnosticSample{
						Day: receipt.Day, Cell: index, StateSHA256: receipt.StateSHA256, Anchor: anchor,
						Geometry: s.layout.Cells[index], Forcing: s.forcing[index], SurfaceSWMilliWPerM2: trace.Radiated.SurfaceSWMilliWPerM2,
						Before: s.previous[index], After: result.State[index], Temperature: trace.Temperature,
						Water: trace.Settled.Day.Flux, Flora: trace.Flora.Flux, RunoffInKg: trace.RunoffInKg,
					})
				}
			}
			return nil
		},
	})
	if err != nil {
		return V2Diagnostics{}, err
	}
	if err := observer.Seal(history); err != nil {
		return V2Diagnostics{}, err
	}
	report, climatology, err := observer.Result()
	if err != nil {
		return V2Diagnostics{}, err
	}
	return V2Diagnostics{Verification: "full-native-semantic-replay", ParametersSHA256: s.parameterSHA,
		Stability: report, Climatology: climatology, Samples: samples}, nil
}

func v2MarineOpticalCover(stock, open int64) int32 {
	full := open * 900 // The pinned 03 optical full-cover mass, not an ice thickness limit.
	switch {
	case full <= 0 || stock <= 0:
		return 0
	case stock >= full:
		return model.PartsPerMillion
	default:
		hi, lo := bits.Mul64(uint64(stock), uint64(model.PartsPerMillion))
		ppm, _ := bits.Div64(hi, lo, uint64(full))
		return int32(ppm)
	}
}

func buildRevision() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, setting := range info.Settings {
		if setting.Key == "vcs.revision" {
			return setting.Value
		}
	}
	return ""
}

// Decode the authored masks directly rather than using the solver's geometry
// fields as their own evidence. The original manifest digest is already bound
// to the source identity used by the native law and verified on every replay.
func verifyV2DiagnosticGeometry(out string, source Source, layout model.Grid) error {
	mask := filepath.Join(out, maskDirectory)
	data, err := os.ReadFile(filepath.Join(mask, ocean.JointMaskManifestFile))
	if err != nil {
		return err
	}
	if v2Digest(data) != source.JointMaskSHA256 || layout.Rows != 36 || layout.Cols != 72 || len(layout.Cells) != 2592 {
		return errors.New("earth V2 diagnostics: wrong joint geometry identity or extent")
	}
	var manifest struct {
		Files map[string]struct {
			Shape               []int
			Dtype, Unit, SHA256 string
		}
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	for index, name := range []string{"five_land_ice.i8", "five_land_no_ice.i8", "five_nonland_ice.i8", "five_nonland_no_ice.i8"} {
		entry := manifest.Files[name]
		values, err := os.ReadFile(filepath.Join(mask, name))
		if err != nil {
			return err
		}
		if !slices.Equal(entry.Shape, []int{36, 72}) || entry.Dtype != "<i8" || entry.Unit != "m2/cell" ||
			len(values) != 8*len(layout.Cells) || v2Digest(values) != entry.SHA256 {
			return fmt.Errorf("earth V2 diagnostics: joint geometry evidence differs for %s", name)
		}
		for cell, g := range layout.Cells {
			actual := [4]int64{g.LandIceM2, g.LandNoIceM2, g.NonLandIceM2, g.OpenSeaM2}
			if !g.JointKnown || int64(binary.LittleEndian.Uint64(values[cell*8:])) != actual[index] {
				return fmt.Errorf("earth V2 diagnostics: fixed source %s differs at cell %d", name, cell)
			}
		}
	}
	return nil
}
