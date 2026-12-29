package solar

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/origin-realm/origin/hosts/solar/ledger"
	"github.com/origin-realm/origin/hosts/solar/observations"
	"github.com/origin-realm/origin/hosts/solar/orbit"
	"github.com/origin-realm/origin/hosts/solar/star"
)

type Row struct {
	Name        string  `json:"name"`
	Unit        string  `json:"unit"`
	Model       float64 `json:"model"`
	Reference   float64 `json:"reference"`
	Difference  float64 `json:"model_minus_reference"`
	Source      string  `json:"source"`
	Calibration bool    `json:"calibration"`
}

type Report struct {
	Schema string `json:"schema"`
	Step   int    `json:"step"`
	Root   string `json:"origin_root"`
	ForkAt int    `json:"cno_off_after"`
	Parent string `json:"parent_root,omitempty"`
	Rows   []Row  `json:"comparison"`
}

func (r *Report) add(name, unit string, model, reference float64, source string, fit bool) {
	d := model - reference
	if name == "perihelion" {
		d = math.Remainder(d, 360)
	}
	r.Rows = append(r.Rows, Row{name, unit, model, reference, d, source, fit})
}

type Sun struct {
	SF3 *Benchmark `json:"sf3,omitempty"`
	Report
	Initial star.Config     `json:"initial"`
	Frames  []star.Snapshot `json:"frames"`
}

func SolarReport(h ledger.History) (Sun, error) {
	out := Sun{Report: Report{Schema: "origin.solar/v1", Step: len(h.States) - 1, Root: h.Digest, ForkAt: h.ForkAt, Parent: h.ForkDigest}, Initial: star.Calibrated()}
	if out.Step < 0 {
		return Sun{}, fmt.Errorf("no solar genesis; run the Sun first")
	}
	var s star.State
	for _, b := range h.States {
		s = star.State{}
		if err := json.Unmarshal(b, &s); err != nil {
			return Sun{}, err
		}
		out.Frames = append(out.Frames, s.Snapshot())
	}
	if s.SF3 {
		out.Schema = "origin.solar/v2"
		out.Initial = star.CalibratedSF3()
	}
	if out.Step != star.Steps {
		return out, nil
	}
	v := out.Frames[out.Step]
	top := v.Layers[len(v.Layers)-1]
	fitted := out.ForkAt < 0
	out.add("luminosity", "W", v.Luminosity, star.NominalLuminosityW, "IAU B3 nominal", fitted)
	out.add("radius", "m", v.Radius, star.NominalRadiusM, "IAU B3 nominal", fitted)
	out.add("surface Z/X", "ratio", top.Z/top.X, star.PhotosphericZX, "AAG21 Table 4", fitted)
	out.add("CZ base", "r/R", v.Base, .713, "helioseismology", false)
	out.add("surface Y", "fraction", top.Y, .2485, "helioseismology", false)
	out.add("pp", "cm^-2 s^-1", v.PP, observations.PP, "Borexino", false)
	out.add("Be7", "cm^-2 s^-1", v.Be, observations.Be7, "Borexino", false)
	out.add("B8", "cm^-2 s^-1", v.Boron, observations.B8, "SNO", false)
	for _, p := range observations.Sound {
		out.add(fmt.Sprintf("c(%.7g R)", p.Radius), "m/s", v.SoundAt(p.Radius), p.Speed, "MDI inversion", false)
	}
	if s.SF3 {
		if err := out.compareSF3(&s); err != nil {
			return Sun{}, err
		}
	}
	return out, nil
}

type Light struct {
	Report
	SolarRoot  string       `json:"solar_root"`
	Epoch      orbit.Result `json:"orbit"`
	Luminosity float64      `json:"luminosity_W"`
	Latitude   float64      `json:"latitude_deg"`
	Day        float64      `json:"day_0_based"`
	Flux       float64      `json:"daily_mean_TOA_W_m2"`
}

// Insolation joins two verified cuts. The orbital solution is independent
// of the calibration; luminosity is interpolated to its lookback time.
func Insolation(sun Sun, h ledger.History, latitude, day float64) (Light, error) {
	if sun.Step != star.Steps || len(sun.Frames) != star.Steps+1 || len(h.States) == 0 {
		return Light{}, fmt.Errorf("need a complete Sun and an orbit cut; finish sun run first")
	}
	var s orbit.State
	if err := json.Unmarshal(h.States[len(h.States)-1], &s); err != nil {
		return Light{}, err
	}
	a, b := sun.Frames[star.Steps-1], sun.Frames[star.Steps]
	r := orbit.Elements(s)
	l := b.Luminosity + (a.Luminosity-b.Luminosity)*r.YearsBeforeStart/(1e6*(b.Age-a.Age))
	flux := orbit.Daily(r, l, latitude, day)
	if math.IsNaN(flux) || math.IsInf(flux, 0) || !(day >= 0 && day < 365) {
		return Light{}, fmt.Errorf("use latitude -90..90 and day 0..<365")
	}
	out := Light{Report: Report{Schema: "origin.solar.light/v1", Step: s.Step, Root: h.Digest, ForkAt: sun.ForkAt, Parent: sun.Parent},
		SolarRoot: sun.Root, Epoch: r, Luminosity: l, Latitude: latitude, Day: day, Flux: flux}
	if sun.Schema == "origin.solar/v2" {
		out.Schema = "origin.solar.light/v2"
	}
	for _, v := range orbit.Compare(s) {
		out.add(v.Name, v.Unit, v.Model, v.Reference, v.Source, false)
	}
	return out, nil
}
