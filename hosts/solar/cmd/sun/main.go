// Command sun runs the solar and orbital worlds without a server or network.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/hosts/solar"
	"github.com/origin-realm/origin/hosts/solar/ledger"
	"github.com/origin-realm/origin/hosts/solar/orbit"
	"github.com/origin-realm/origin/hosts/solar/star"
)

const help = `sun — ORIGIN one-dimensional Sun and Earth insolation / v2 (supports v1 ledgers)
  sun run       -out A                Evolve the Sun to 4.57 billion years; resume an existing solar ledger
  sun run       -out A -until 20      Stop at step 20 (0..100, 45.7 million years per step)
  sun verify    -out A                Replay from genesis and verify the native ledger and exported profile
  sun fork      -from A -at 20 -out B Inherit the first 20 steps and switch off CNO from the next step; B must not exist
  sun orbit     -out A                Integrate backward 21,000 years after verifying the complete solar run in A
  sun orbit     -out A -until 10      Stop or resume the orbit run (0..210, 100 years per step)
  sun verify    -out A -orbit         Verify the solar and orbit ledgers and both exports
  sun calibrate                       Refit initial helium, metals, and mixing length without changing any ledger
  sun pep       [-json]               Compare pep flux models on the embedded B23 AAG21 profile; no ledger
  sun eclipse help                    Eclipse hindcast, sealing, and independent replay
  sun help                            Show this help

New solar runs default to SF-III + AAG21. Use -model v1 or -model sf3 with run or calibrate.
Resuming, forking, and verifying use the original ledger version without changing its physics.
run and fork export A/solar.json (profiles at all recorded ages). orbit exports A/insolation.json.
Use -lat 65 -day 171.5 to set latitude in degrees and the day in the 365-day calendar
(January 1 at midnight is day 0; the March equinox is at 79.5).
Use -json for machine-readable output. Rerun run or orbit after an interruption; the two worlds have separate ledgers.
For older output directories, copy the stellar profile and daily insolation exports to the
English names above, respectively, before verifying. Leave the JSON contents and ledgers unchanged.
Verification is for the same build and platform; this is not a precise ephemeris.
For a short run, see hosts/solar/orbit/README.md. For observational sources, see hosts/solar/observations/README.md.`

type options struct {
	mode, dir, from, model string
	at, until              int
	latitude, day          float64
	orbit, json            bool
}

func parse(args []string) (options, error) {
	var o options
	if len(args) == 0 {
		return o, flag.ErrHelp
	}
	o.mode = args[0]
	fs := flag.NewFlagSet("sun "+o.mode, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch o.mode {
	case "help", "-h", "--help":
		return o, flag.ErrHelp
	case "fork":
		fs.StringVar(&o.from, "from", "", "parent ledger directory")
		fs.IntVar(&o.at, "at", -1, "last step to inherit")
		fallthrough
	case "run":
		fs.IntVar(&o.until, "until", star.Steps, "last step of solar evolution")
	case "orbit":
		fs.IntVar(&o.until, "until", orbit.Steps, "last step of backward integration")
		fs.Float64Var(&o.latitude, "lat", 65, "latitude in degrees")
		fs.Float64Var(&o.day, "day", 171.5, "day in the 365-day calendar")
	case "verify":
		fs.BoolVar(&o.orbit, "orbit", false, "also verify the orbit ledger and insolation export")
	case "calibrate", "pep":
	default:
		return o, fmt.Errorf("unknown command %q; run sun help for examples", o.mode)
	}
	if o.mode == "calibrate" || o.mode == "run" {
		fs.StringVar(&o.model, "model", "", "sf3 or v1; defaults to the ledger version when resuming")
	}
	needsLedger := o.mode != "calibrate" && o.mode != "pep"
	if needsLedger {
		fs.StringVar(&o.dir, "out", "", "ledger directory")
	}
	fs.BoolVar(&o.json, "json", false, "machine-readable output")
	if err := fs.Parse(args[1:]); err != nil {
		return o, err
	}
	if fs.NArg() != 0 {
		if o.mode == "pep" {
			return o, fmt.Errorf("unexpected argument %q; use sun pep [-json]", fs.Arg(0))
		}
		return o, fmt.Errorf("unexpected argument %q; use -out for the directory", fs.Arg(0))
	}
	if o.model != "" && o.model != "sf3" && o.model != "v1" {
		return o, fmt.Errorf("unknown solar rule %q; use -model sf3 or -model v1", o.model)
	}
	if needsLedger && o.dir == "" {
		return o, errors.New("missing -out; for example, sun run -out A")
	}
	if o.mode == "fork" && (o.from == "" || o.at < 0 || o.at >= o.until) {
		return o, errors.New("fork requires -from with a parent ledger directory, -at with a cut step (0 <= step < final step), and -out with a new directory")
	}
	if o.mode == "orbit" && (!(o.latitude >= -90 && o.latitude <= 90) || !(o.day >= 0 && o.day < 365)) {
		return o, errors.New("latitude (-lat) must be in [-90,90] and day (-day) must be in [0,365)")
	}
	return o, nil
}

func execute(o options, w io.Writer) error {
	if o.mode == "pep" {
		return printPepComparison(w, o.json)
	}
	if o.mode == "calibrate" {
		fit, schema := star.CalibrateSF3, "origin.solar.calibration/v2"
		if o.model == "v1" {
			fit, schema = star.Calibrate, "origin.solar.calibration/v1"
		}
		trials, err := fit()
		if err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(w).Encode(struct {
				Schema string       `json:"schema"`
				Trials []star.Trial `json:"trials"`
			}{schema, trials})
		}
		for _, v := range trials {
			fmt.Fprintf(w, "Y0=%.12g Z0=%.12g alpha=%.12g  relative errors L=%+.6g R=%+.6g Z/X=%+.6g\n", v.Y, v.Z, v.Alpha, v.RelativeL, v.RelativeR, v.RelativeZX)
		}
		return nil
	}
	source := o.dir
	if o.mode == "fork" {
		source = o.from
	}
	kind, err := ledger.Kind(source)
	if err != nil {
		return fmt.Errorf("checking cut.json and its version in %q: %w", source, err)
	}
	rule := solar.SolarV2()
	if kind == "solar" || kind == "" && o.model == "v1" {
		rule = solar.SolarV1()
	}
	if (kind != "" && kind != rule.Kind) || o.model == "sf3" && rule.Kind == "solar" || o.model == "v1" && rule.Kind != "solar" {
		return fmt.Errorf("ledger type in %q is %q, which does not match the request; omit -model to resume or use a new directory to change the physics", source, kind)
	}
	var h ledger.History
	switch o.mode {
	case "run":
		h, err = ledger.Run(o.dir, rule, o.until)
	case "fork":
		h, err = ledger.Fork(o.from, o.dir, rule, o.at, o.until)
	default:
		h, err = ledger.Verify(o.dir, rule)
	}
	if err != nil {
		return fmt.Errorf("solar ledger %q: %w; check the directory and version, resume with run -out, or fork into a new directory", o.dir, err)
	}
	sun, err := solar.SolarReport(h)
	if err != nil {
		return err
	}
	path := filepath.Join(o.dir, "solar.json")
	if o.mode == "verify" || o.mode == "orbit" {
		if err = checkFile(path, &sun); err != nil {
			return fmt.Errorf("%w; regenerate the export with run -out %q -until %d", err, o.dir, sun.Step)
		}
	} else if err = publish(path, &sun); err != nil {
		return err
	}
	if o.mode == "orbit" || o.orbit {
		if sun.Step != star.Steps {
			return fmt.Errorf("solar evolution is at step %d/%d; finish it first with run -out %q", sun.Step, star.Steps, o.dir)
		}
		dir := filepath.Join(o.dir, "orbit")
		path = filepath.Join(o.dir, "insolation.json")
		if o.mode == "orbit" {
			h, err = ledger.Run(dir, solar.OrbitV1(), o.until)
		} else {
			var saved solar.Light
			b, e := os.ReadFile(path)
			if e != nil {
				return fmt.Errorf("%w; generate the insolation export first with orbit -out %q", e, o.dir)
			}
			if e = json.Unmarshal(b, &saved); e != nil {
				return fmt.Errorf("invalid insolation parameters: %w; regenerate the export with orbit", e)
			}
			o.latitude, o.day = saved.Latitude, saved.Day
			h, err = ledger.Verify(dir, solar.OrbitV1())
		}
		if err != nil {
			return fmt.Errorf("orbit ledger %q: %w; check its progress and version, or resume with orbit -out", dir, err)
		}
		light, e := solar.Insolation(sun, h, o.latitude, o.day)
		if e != nil {
			return e
		}
		if o.mode == "verify" {
			err = checkFile(path, &light)
		} else {
			err = publish(path, &light)
		}
		if err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(w).Encode(light)
		}
		fmt.Fprintf(w, "Orbit %.0f years before start  e=%.10g  obliquity=%.8f°  perihelion longitude=%.8f°\n", light.Epoch.YearsBeforeStart, light.Epoch.Eccentricity, light.Epoch.ObliquityDeg, light.Epoch.PerihelionDeg)
		fmt.Fprintf(w, "Sun %.10g W; latitude %g°, day %g: daily mean at the top of the atmosphere %.6f W/m²\n", light.Luminosity, o.latitude, o.day, light.Flux)
		printReport(w, light.Report, o.mode == "verify", path)
		return nil
	}
	if o.json {
		return json.NewEncoder(w).Encode(sun)
	}
	v := sun.Frames[sun.Step]
	fmt.Fprintf(w, "Sun %.1f Myr  L=%.10g W  R=%.10g m  Teff=%.2f K  Xc=%.6f  CNO=%.5g%%\n", v.Age, v.Luminosity, v.Radius, v.Temperature, v.Layers[0].X, 100*v.FractionCN)
	printReport(w, sun.Report, o.mode == "verify", path)
	if sun.SF3 != nil {
		fmt.Fprintf(w, "SF-III AAG21: %d radii; see sf3 in solar.json for profile comparisons and cumulative neutrino profiles.\n", len(sun.SF3.Radius))
		for _, inv := range sun.SF3.Inversions {
			fmt.Fprintf(w, "BiSON-13 %s relative RMS across %d points: this model %.4f%%, B23 %.4f%%.\n", inv.Name, len(inv.Radius), 100*inv.RMS, 100*inv.RMSB23)
		}
	}
	return nil
}

func printReport(w io.Writer, r solar.Report, verified bool, path string) {
	if len(r.Rows) > 0 {
		fmt.Fprintln(w, "Quantity          Unit                   Model        Reference    Model − ref.   Source (*calibration)")
		for _, row := range r.Rows {
			mark := " "
			if row.Calibration {
				mark = "*"
			}
			fmt.Fprintf(w, "%-17s %-11s %16.10g %16.10g %+16.7g   %s%s\n", row.Name, row.Unit, row.Model, row.Reference, row.Difference, mark, row.Source)
		}
	}
	if r.ForkAt >= 0 {
		fmt.Fprintf(w, "CNO off after step=%d parent=%s\n", r.ForkAt, r.Parent)
	}
	action := "recorded"
	if verified {
		action = "verified"
	}
	fmt.Fprintf(w, "%s step=%d root=%s %s\n", action, r.Step, r.Root, path)
}

func run(args []string, w, stderr io.Writer) int {
	if len(args) != 0 && args[0] == "eclipse" {
		return runEclipse(args[1:], w, stderr)
	}
	o, e := parse(args)
	if errors.Is(e, flag.ErrHelp) {
		fmt.Fprintln(w, help)
		return 0
	}
	if e == nil {
		e = execute(o, w)
	}
	if e != nil {
		if o.json {
			_ = json.NewEncoder(stderr).Encode(map[string]string{"schema": "origin.solar.error/v1", "error": e.Error(), "help": "sun help"})
		} else {
			fmt.Fprintf(stderr, "sun: %v (run sun help for commands)\n", e)
		}
		return 1
	}
	return 0
}
func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
