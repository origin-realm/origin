package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"

	"github.com/origin-realm/origin/hosts/solar/orbit"
	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/nous/resident/dlc"
)

type planetCheck struct {
	Body     string  `json:"body"`
	Degrees  float64 `json:"degrees"`
	LimitDeg float64 `json:"limit_deg"`
}

func replayCheck(ledger history) ([]planetCheck, error) {
	advanced, err := orbit.Advance(ledger.BeforeLast)
	if err != nil {
		return nil, err
	}
	var checks []planetCheck
	for i, delta := range planetDifferences(advanced, ledger.Last) {
		limit := 0.005
		if i == 0 {
			limit = 0.02
		}
		checks = append(checks, planetCheck{bodies[i+1], delta, limit})
	}
	return checks, nil
}

func run() error {
	path := flag.String("history", "", "read-only orbit history.jsonl")
	archiveDir := flag.String("archive", "", "output directory for dlc.Archive")
	starsPath := flag.String("stars", "", "star rows from stars.py")
	starInfo := flag.String("star-info", "", "star metadata from stars.py")
	jplPath := flag.String("jpl", "", "offline DE441 comparison from horizons.py")
	verify := flag.Bool("verify", false, "open and verify existing archive objects instead of putting them")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		return errors.New("use sky -history history.jsonl [-jpl reference] or add -archive dir -stars rows -star-info meta -jpl reference")
	}
	if *archiveDir == "" && (*starsPath != "" || *starInfo != "" || *verify) ||
		*archiveDir != "" && (*starsPath == "" || *starInfo == "" || *jplPath == "") {
		return errors.New("archive mode requires archive, stars, star-info and jpl")
	}
	ledger, err := readHistory(*path)
	if err != nil {
		return err
	}
	checks, err := replayCheck(ledger)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	report := map[string]any{"history_sha256": ledger.SHA256, "replay_209_to_210": checks}
	if *archiveDir == "" && *jplPath != "" {
		// Read-only input for the verifier, which judges the measured values.
		jpl, err := compareJPL(ledger, *jplPath)
		if err != nil {
			return fmt.Errorf("JPL cache: %w", err)
		}
		report["jpl_step_100"] = jpl
		return enc.Encode(report)
	}
	gate := enforce("step 209 to 210", checks)
	if *archiveDir == "" || gate != nil {
		return errors.Join(enc.Encode(report), gate)
	}
	series, err := buildPlanets(ledger.Last)
	if err != nil {
		return err
	}
	jpl, err := compareJPL(ledger, *jplPath)
	if err != nil {
		return err
	}
	starRows, err := os.ReadFile(*starsPath)
	if err != nil {
		return err
	}
	starMetadata, err := os.ReadFile(*starInfo)
	if err != nil {
		return err
	}
	var stars struct {
		Rows     int
		RowBytes int     `json:"row_bytes"`
		JD       float64 `json:"jd_tt"`
		SHA256   string  `json:"data_sha256"`
	}
	if err := json.Unmarshal(starMetadata, &stars); err != nil {
		return err
	}
	if stars.JD != zeroJD || stars.Rows < 1 || stars.Rows > 9110 || stars.RowBytes != 24 ||
		len(starRows) != stars.Rows*stars.RowBytes || stars.SHA256 != fmt.Sprintf("%x", sha256.Sum256(starRows)) {
		return errors.New("star rows do not match their zero-epoch metadata")
	}
	if !*verify {
		if err := os.MkdirAll(*archiveDir, 0755); err != nil {
			return err
		}
	}
	archive, err := dlc.OpenArchive(*archiveDir, 1<<20)
	if err != nil {
		return err
	}
	planetDigest, err := archiveObject(archive, series.Data, *verify)
	if err != nil {
		return fmt.Errorf("planets: %w", err)
	}
	starDigest, err := archiveObject(archive, starRows, *verify)
	if err != nil {
		return fmt.Errorf("stars: %w", err)
	}
	const earthClockLongitude = 279.049842
	report["planets"] = map[string]any{
		"sha256": planetDigest, "bytes": len(series.Data), "row_bytes": rowBytes,
		"rows": lastDay + 1, "first_day": 0, "last_day": lastDay, "zero_jd_tt": zeroJD,
		"anchor_step": lastStep, "anchor_jd_tdb": step210JD, "days_back": backDays, "step_days": 0.5,
		"frame":           "fixed mean ecliptic and equinox J2000; solar system barycenter",
		"epoch_alignment": "map the TT zero JD to the same numeric TDB JD for integration (no relativistic conversion)",
		"integrator": map[string]any{
			"method": "yoshida-8-newtonian-composition", "coarse_step_days": 1, "fine_step_days": 0.5,
			"internal_composition": "S6(a*h), S6((1-2*a)*h), S6(a*h); a=1/(2-2^(1/7))",
			"drifts_per_step":      21, "force_evaluations_per_step": 24,
		},
		"encoding": "little-endian float64, day-major, then body",
		"bodies":   bodies, "columns": [...]string{"x_au", "y_au", "z_au", "vx_au_per_day", "vy_au_per_day", "vz_au_per_day"},
		"moon": "included in gravity, position not exported",
	}
	report["stars"] = map[string]any{"sha256": starDigest, "bytes": len(starRows), "layout": json.RawMessage(starMetadata)}
	report["day_vs_half_day_zero"] = series.AtZero
	report["day_vs_half_day_max"] = series.Convergence
	report["day_vs_half_day_daily_degrees"] = series.Daily
	report["day_vs_half_day_worst_days"] = series.WorstDays
	report["jpl_step_100"] = jpl
	report["solar_longitudes_deg"] = map[string]float64{
		"earth_clock": earthClockLongitude, "layout_trial": 277.737, "layout_trial_gap_rounded": 1.313,
		"integrated_geometric": series.SunLongitude,
		"integrated_gap":       math.Abs(math.Remainder(earthClockLongitude-series.SunLongitude, 360)),
	}
	report["four_planet_heliocentric_spread_deg"] = map[string]float64{"day_0": series.SpreadDayZero, "day_10": series.SpreadDayTen}
	return errors.Join(enc.Encode(report), enforce("day versus half-day", series.Convergence), enforce("JPL", jpl))
}

func enforce(label string, checks []planetCheck) error {
	var failures []error
	for _, c := range checks {
		if !(c.Degrees >= 0 && c.Degrees <= c.LimitDeg) {
			failures = append(failures, fmt.Errorf("%s: %s %.9g° exceeds %g°", label, c.Body, c.Degrees, c.LimitDeg))
		}
	}
	return errors.Join(failures...)
}

func archiveObject(archive *dlc.Archive, data []byte, verify bool) (bridge.Digest, error) {
	digest := bridge.Digest(fmt.Sprintf("sha256:%x", sha256.Sum256(data)))
	if !verify {
		return digest, archive.Put(context.Background(), digest, bytes.NewReader(data))
	}
	f, err := archive.Open(context.Background(), digest)
	if err != nil {
		return "", err
	}
	return digest, f.Close()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
