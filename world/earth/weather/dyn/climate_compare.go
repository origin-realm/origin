package dyn

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// ClimateComparisonInput holds one RunClimate final JSON result and optional
// ordered segments of its daily and hourly JSONL outputs. Final JSON is limited
// to 1 MiB, well above the size RunClimate writes. Each supplied cadence
// must cover the whole run, from its first record through the final day. For a
// resumed run, supply its original prefix before the resumed suffix. Readers
// are consumed but not closed.
type ClimateComparisonInput struct {
	Final  io.Reader
	Daily  []io.Reader
	Hourly []io.Reader
}

// ClimateComparison describes differences in the supplied records, not in
// states between them. Equal means there was no recorded digest or numerical
// difference at the supplied coverage; it says nothing about unrecorded state,
// byte-for-byte equality, or the origin of the files.
type ClimateComparison struct {
	Equal               bool
	Days                int
	DailyRecords        int
	HourlyRecords       int
	FirstSealDifference *ClimateSealDifference
	LeftMassKG          string
	RightMassKG         string
	LeftWindMaxMS       float64
	RightWindMaxMS      float64
	ZonalDifferences    []ClimateZonalDifference
}

// ClimateSealDifference locates the earliest differing retained seal by model
// clock, not the earliest physical divergence. Field is mass_kg or sha256.
type ClimateSealDifference struct {
	Step   int
	TimeUS int64
	Field  string
	Left   string
	Right  string
}

// ClimateZonalDifference locates a changed final sample mean. Layer and
// LatitudeRow are zero-based source grid indices. Field is zonal_wind (m/s)
// or zonal_theta (K). No longitude can be recovered from a zonal mean.
type ClimateZonalDifference struct {
	Field       string
	Layer       int
	LatitudeRow int
	Left        float64
	Right       float64
}

// CompareClimate compares successful RunClimate outputs without running the
// model. Both sides must have the same final day and supplied cadences. With
// final JSON alone, FirstSealDifference is always nil. When both cadences are
// supplied, each closing daily record must also match that run's hourly seal.
//
// This checks clocks, cadence, declared rule, statistics, and coverage. It
// cannot establish that the two runs used the same initial field or that a
// resumed segment came from a particular checkpoint: the outputs contain no
// initial-field identity or checkpoint ancestry. It also cannot prove that a
// final result and its matching seal streams came from the same run. The caller
// must track which files belong together. On malformed or noncomparable input,
// it returns no comparison.
func CompareClimate(left, right ClimateComparisonInput) (ClimateComparison, error) {
	spec := climateSpec()
	leftFinal, err := readClimateComparisonFinal(left.Final, spec)
	if err != nil {
		return ClimateComparison{}, fmt.Errorf("HS94 climate left final: %w", err)
	}
	rightFinal, err := readClimateComparisonFinal(right.Final, spec)
	if err != nil {
		return ClimateComparison{}, fmt.Errorf("HS94 climate right final: %w", err)
	}
	if leftFinal.Days != rightFinal.Days {
		return ClimateComparison{}, fmt.Errorf("HS94 climate: final days differ: %d and %d", leftFinal.Days, rightFinal.Days)
	}
	if (len(left.Daily) == 0) != (len(right.Daily) == 0) ||
		(len(left.Hourly) == 0) != (len(right.Hourly) == 0) {
		return ClimateComparison{}, fmt.Errorf("HS94 climate: both runs must supply the same seal cadences")
	}
	result := ClimateComparison{
		Days:           leftFinal.Days,
		LeftMassKG:     leftFinal.MassKG,
		RightMassKG:    rightFinal.MassKG,
		LeftWindMaxMS:  leftFinal.WindMax,
		RightWindMaxMS: rightFinal.WindMax,
	}
	if err := compareClimateSeals(left, right, leftFinal, &result); err != nil {
		return ClimateComparison{}, err
	}
	result.addZonalDifferences("zonal_wind", leftFinal.ZonalWind, rightFinal.ZonalWind)
	result.addZonalDifferences("zonal_theta", leftFinal.ZonalTheta, rightFinal.ZonalTheta)
	result.Equal = result.FirstSealDifference == nil && result.LeftMassKG == result.RightMassKG &&
		result.LeftWindMaxMS == result.RightWindMaxMS && len(result.ZonalDifferences) == 0
	return result, nil
}

func (r *ClimateComparison) addZonalDifferences(field string, left, right [][]float64) {
	for layer, row := range left {
		for latitude, value := range row {
			other := right[layer][latitude]
			if value != other {
				r.ZonalDifferences = append(r.ZonalDifferences, ClimateZonalDifference{
					Field: field, Layer: layer, LatitudeRow: latitude, Left: value, Right: other,
				})
			}
		}
	}
}

const maxClimateComparisonFinalBytes = 1 << 20

func readClimateComparisonFinal(input io.Reader, spec caseSpec) (climateResult, error) {
	if input == nil {
		return climateResult{}, fmt.Errorf("missing final JSON input")
	}
	// Leave one extra byte to distinguish true EOF from a clipped result.
	limited := &io.LimitedReader{R: input, N: maxClimateComparisonFinalBytes + 1}
	var final climateResult
	var timeUS string
	var sampleDays []*int
	var wind, theta [][]*float64
	err := decodeClimateComparisonObject(limited, map[string]any{
		"days":             &final.Days,
		"dt_seconds":       &final.StepSeconds,
		"steps":            &final.Steps,
		"epoch_id":         &final.Epoch,
		"clock_version":    &final.ClockVersion,
		"dry_rule":         &final.DryRule,
		"t_us":             &timeUS,
		"hourly_seals":     &final.HourlySeals,
		"mass_checks":      &final.MassChecks,
		"mass_kg":          &final.MassKG,
		"mass_residual_kg": &final.MassResidual,
		"wind_max_ms":      &final.WindMax,
		"sample_days":      &sampleDays,
		"zonal_wind":       &wind,
		"zonal_theta":      &theta,
	})
	if limited.N == 0 {
		return climateResult{}, fmt.Errorf("final JSON exceeds %d bytes", maxClimateComparisonFinalBytes)
	}
	if err != nil {
		return climateResult{}, err
	}
	if final.Epoch != epochID || final.ClockVersion != clockVersion || final.DryRule != dryRule {
		return climateResult{}, fmt.Errorf("unexpected epoch_id, clock_version, or dry_rule for RunClimate")
	}
	if final.Days < 1 || final.Days > 1200 {
		return climateResult{}, fmt.Errorf("days must be in [1,1200]")
	}
	final.TimeUS = int64(final.Days) * dayUS
	finalStep := int(final.TimeUS / (int64(spec.dt) * 1_000_000))
	if final.StepSeconds != int64(spec.dt) || final.Steps != finalStep ||
		timeUS != strconv.FormatInt(final.TimeUS, 10) || final.HourlySeals != final.TimeUS/hourUS ||
		final.MassChecks != uint64(finalStep) {
		return climateResult{}, fmt.Errorf("time or step counters do not match day %d", final.Days)
	}
	if !validClimateComparisonMass(final.MassKG) || final.MassResidual != "0" || final.WindMax < 0 {
		return climateResult{}, fmt.Errorf("invalid mass, mass residual, or maximum wind")
	}
	if len(sampleDays) != max(0, final.Days/10-20) {
		return climateResult{}, fmt.Errorf("sample_days does not cover the expected schedule through day %d", final.Days)
	}
	for index, sampled := range sampleDays {
		if sampled == nil || *sampled != 210+index*10 {
			return climateResult{}, fmt.Errorf("sample_days[%d] must be %d", index, 210+index*10)
		}
		final.SampleDays = append(final.SampleDays, *sampled)
	}
	final.ZonalWind, err = readClimateComparisonGrid(wind, len(sampleDays), spec, "zonal_wind")
	if err != nil {
		return climateResult{}, err
	}
	final.ZonalTheta, err = readClimateComparisonGrid(theta, len(sampleDays), spec, "zonal_theta")
	if err != nil {
		return climateResult{}, err
	}
	return final, nil
}

func readClimateComparisonGrid(grid [][]*float64, samples int, spec caseSpec, field string) ([][]float64, error) {
	if samples == 0 && grid == nil {
		return nil, nil
	}
	if samples == 0 {
		return nil, fmt.Errorf("%s must be null before the first sample", field)
	}
	if len(grid) != spec.levels() {
		return nil, fmt.Errorf("%s must contain %d layers", field, spec.levels())
	}
	result := rows(spec)
	for layer, row := range grid {
		if len(row) != spec.ny {
			return nil, fmt.Errorf("%s layer %d must contain %d latitude rows", field, layer, spec.ny)
		}
		for latitude, value := range row {
			if value == nil {
				return nil, fmt.Errorf("%s layer %d latitude row %d is null", field, layer, latitude)
			}
			result[layer][latitude] = *value
		}
	}
	return result, nil
}

func decodeClimateComparisonObject(input io.Reader, fields map[string]any) error {
	decoder := json.NewDecoder(input)
	opening, err := decoder.Token()
	if err != nil {
		return err
	}
	if opening != json.Delim('{') {
		return fmt.Errorf("expected a JSON object")
	}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		field := token.(string) // Object keys are always strings.
		target, exists := fields[field]
		if !exists {
			return fmt.Errorf("unexpected or duplicate field %q", field)
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		if bytes.Equal(value, []byte("null")) {
			switch field {
			case "sample_days", "zonal_wind", "zonal_theta":
				// Accepted only before sampling, as checked by the final reader.
			default:
				return fmt.Errorf("%s must not be null", field)
			}
		}
		if err := json.Unmarshal(value, target); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		delete(fields, field)
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if len(fields) != 0 {
		return fmt.Errorf("missing required fields")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("unexpected data after JSON object")
	}
	return nil
}

func validClimateComparisonMass(value string) bool {
	if len(value) == 0 || value[0] < '1' || value[0] > '9' {
		return false
	}
	for i := 1; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

type climateComparisonSeal struct {
	massKG string
	digest string
}

type climateComparisonStream struct {
	label    string
	segments []io.Reader
	segment  int
	line     int
	scanner  *bufio.Scanner
}

func (s *climateComparisonStream) scan() (bool, error) {
	for s.scanner != nil || s.segment < len(s.segments) {
		if s.scanner == nil {
			reader := s.segments[s.segment]
			s.segment++
			s.line = 0
			if reader == nil {
				return false, fmt.Errorf("HS94 climate %s segment %d: missing reader", s.label, s.segment)
			}
			s.scanner = bufio.NewScanner(reader)
		}
		if s.scanner.Scan() {
			s.line++
			return true, nil
		}
		if err := s.scanner.Err(); err != nil {
			return false, fmt.Errorf("HS94 climate %s segment %d: %w", s.label, s.segment, err)
		}
		if s.line == 0 {
			return false, fmt.Errorf("HS94 climate %s segment %d: empty segment", s.label, s.segment)
		}
		s.scanner = nil
	}
	return false, nil
}

func (s *climateComparisonStream) read(step int, timeUS int64, mass string) (climateComparisonSeal, error) {
	ok, err := s.scan()
	if err != nil {
		return climateComparisonSeal{}, err
	}
	if !ok {
		return climateComparisonSeal{}, fmt.Errorf("HS94 climate %s: missing record at step %d", s.label, step)
	}
	result, err := readClimateComparisonSeal(s.scanner.Bytes(), step, timeUS, mass)
	if err != nil {
		return climateComparisonSeal{}, fmt.Errorf("HS94 climate %s segment %d line %d: %w", s.label, s.segment, s.line, err)
	}
	return result, nil
}

func (s *climateComparisonStream) finish() error {
	ok, err := s.scan()
	if err != nil {
		return err
	}
	if ok {
		return fmt.Errorf("HS94 climate %s segment %d line %d: record past final day", s.label, s.segment, s.line)
	}
	return nil
}

func readClimateComparisonSeal(line []byte, step int, timeUS int64, mass string) (climateComparisonSeal, error) {
	var seal climateComparisonSeal
	var recordStep int
	var epoch, clock, rule, actualTime, sealedTime string
	err := decodeClimateComparisonObject(bytes.NewReader(line), map[string]any{
		"step":          &recordStep,
		"epoch_id":      &epoch,
		"clock_version": &clock,
		"dry_rule":      &rule,
		"t_us":          &actualTime,
		"sealed_t_us":   &sealedTime,
		"mass_kg":       &seal.massKG,
		"sha256":        &seal.digest,
	})
	if err != nil {
		return climateComparisonSeal{}, err
	}
	if epoch != epochID || clock != clockVersion || rule != dryRule {
		return climateComparisonSeal{}, fmt.Errorf("unexpected epoch_id, clock_version, or dry_rule")
	}
	wantTime := strconv.FormatInt(timeUS, 10)
	if recordStep != step || actualTime != wantTime || sealedTime != wantTime {
		return climateComparisonSeal{}, fmt.Errorf("expected step %d with t_us and sealed_t_us %s", step, wantTime)
	}
	if seal.massKG != mass {
		return climateComparisonSeal{}, fmt.Errorf("mass_kg differs from that run's final mass at step %d", step)
	}
	if len(seal.digest) != 64 {
		return climateComparisonSeal{}, fmt.Errorf("sha256 must contain 64 lowercase hexadecimal digits")
	}
	for _, digit := range seal.digest {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return climateComparisonSeal{}, fmt.Errorf("sha256 must contain 64 lowercase hexadecimal digits")
		}
	}
	return seal, nil
}

func compareClimateSeals(left, right ClimateComparisonInput, final climateResult, result *ClimateComparison) error {
	leftDaily := climateComparisonStream{label: "left daily", segments: left.Daily}
	rightDaily := climateComparisonStream{label: "right daily", segments: right.Daily}
	leftHourly := climateComparisonStream{label: "left hourly", segments: left.Hourly}
	rightHourly := climateComparisonStream{label: "right hourly", segments: right.Hourly}
	hasDaily, hasHourly := len(left.Daily) != 0, len(left.Hourly) != 0
	if !hasDaily && !hasHourly {
		return nil
	}
	strideUS := int64(dayUS)
	if hasHourly {
		strideUS = hourUS
	}
	stepUS := final.StepSeconds * 1_000_000
	for timeUS := strideUS; timeUS <= final.TimeUS; timeUS += strideUS {
		step := int(timeUS / stepUS)
		var leftSeal, rightSeal climateComparisonSeal
		if hasHourly {
			var err error
			leftSeal, err = leftHourly.read(step, timeUS, result.LeftMassKG)
			if err != nil {
				return err
			}
			rightSeal, err = rightHourly.read(step, timeUS, result.RightMassKG)
			if err != nil {
				return err
			}
			result.HourlyRecords++
		}
		if hasDaily && timeUS%dayUS == 0 {
			leftClose, err := leftDaily.read(step, timeUS, result.LeftMassKG)
			if err != nil {
				return err
			}
			rightClose, err := rightDaily.read(step, timeUS, result.RightMassKG)
			if err != nil {
				return err
			}
			if hasHourly && leftClose != leftSeal {
				return fmt.Errorf("HS94 climate left: daily record disagrees with same-clock hourly seal at step %d", step)
			}
			if hasHourly && rightClose != rightSeal {
				return fmt.Errorf("HS94 climate right: daily record disagrees with same-clock hourly seal at step %d", step)
			}
			leftSeal, rightSeal = leftClose, rightClose
			result.DailyRecords++
		}
		if result.FirstSealDifference == nil && leftSeal != rightSeal {
			diff := &ClimateSealDifference{Step: step, TimeUS: timeUS, Field: "sha256", Left: leftSeal.digest, Right: rightSeal.digest}
			if leftSeal.massKG != rightSeal.massKG {
				diff.Field, diff.Left, diff.Right = "mass_kg", leftSeal.massKG, rightSeal.massKG
			}
			result.FirstSealDifference = diff
		}
	}
	for _, stream := range []*climateComparisonStream{&leftDaily, &rightDaily, &leftHourly, &rightHourly} {
		if err := stream.finish(); err != nil {
			return err
		}
	}
	return nil
}
