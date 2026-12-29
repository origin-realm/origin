package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/pack"
)

const (
	evidenceStep = 1
	decisionStep = 2
	equalBands   = "equal-bands"
	areaWeighted = "area"
)

type source struct {
	Label  string `json:"label"`
	SHA256 string `json:"sha256"`
}

type evidence struct {
	Rows            int    `json:"rows"`
	Cols            int    `json:"cols"`
	Month           int    `json:"month"`
	AreasSHA256     string `json:"areas_sha256"`
	ReferenceSHA256 string `json:"reference_sha256"`
	A               source `json:"candidate_a"`
	B               source `json:"candidate_b"`
	Bands           []band `json:"bands"`
}

type band struct {
	South  int32  `json:"south_millideg"`
	North  int32  `json:"north_millideg"`
	AreaM2 int64  `json:"area_m2,string"`
	ASum   string `json:"a_absolute_error_mk_m2"`
	BSum   string `json:"b_absolute_error_mk_m2"`
}

type decision struct {
	AMAE         float64 `json:"a_mae_mk_approx"`
	BMAE         float64 `json:"b_mae_mk_approx"`
	ExactBMinusA string  `json:"b_minus_a_mae_mk_exact"`
	Winner       string  `json:"winner"`
}

type studyState struct {
	Evidence  *evidence `json:"evidence,omitempty"`
	Weighting string    `json:"weighting,omitempty"`
	Decision  *decision `json:"decision,omitempty"`
}

type edit struct {
	Weighting string `json:"weighting"`
}

func researchWorld() pack.World {
	return pack.World{
		ID: "temperature-mae-study-v1", Name: "Paired temperature MAE", StepUnit: "research step", Steps: decisionStep,
		HistoryForkControls: []pack.Control{
			{Key: "weighting", Name: "Summary weighting", Type: "string", Choices: []string{equalBands, areaWeighted}},
		},
		Initial: func() ([]byte, error) { return []byte("{}"), nil },
		Advance: advance,
		Change:  changeWeight,
	}
}

func advance(step int, previous, input []byte) ([]byte, error) {
	switch step {
	case evidenceStep:
		state, err := decode[studyState](input)
		if err != nil {
			return nil, err
		}
		if state.Evidence == nil || state.Decision != nil {
			return nil, errors.New("step 1 needs measurements, not a decision")
		}
		if err := checkWeighting(state.Weighting); err != nil {
			return nil, err
		}
		if err := state.Evidence.validate(); err != nil {
			return nil, err
		}
		return input, nil
	case decisionStep:
		if !bytes.Equal(input, []byte("{}")) {
			return nil, errors.New("step 2 uses only the admitted measurements and weighting")
		}
		state, err := decode[studyState](previous)
		if err != nil {
			return nil, err
		}
		if state.Evidence == nil {
			return nil, errors.New("cannot decide without measurements")
		}
		state.Decision, err = state.Evidence.summarize(state.Weighting)
		if err != nil {
			return nil, err
		}
		return json.Marshal(state)
	default:
		return nil, fmt.Errorf("unknown research step %d", step)
	}
}

func changeWeight(at int, previous, input []byte) ([]byte, error) {
	if at != evidenceStep {
		return nil, errors.New("weighting can change only after step 1, before the decision")
	}
	request, err := decode[edit](input)
	if err != nil {
		return nil, err
	}
	if err := checkWeighting(request.Weighting); err != nil {
		return nil, err
	}
	state, err := decode[studyState](previous)
	if err != nil {
		return nil, err
	}
	if state.Evidence == nil || state.Decision != nil {
		return nil, errors.New("weighting needs measurements before a decision")
	}
	if request.Weighting == state.Weighting {
		return nil, errors.New("the branch must change the weighting")
	}
	state.Weighting = request.Weighting
	return json.Marshal(state)
}

func checkWeighting(method string) error {
	if method != equalBands && method != areaWeighted {
		return fmt.Errorf("unknown weighting %q: choose %s or %s", method, equalBands, areaWeighted)
	}
	return nil
}

func (e evidence) checkSetup() error {
	if e.Rows <= 0 || e.Rows%bandCount != 0 || e.Cols <= 0 {
		return fmt.Errorf("grid %dx%d needs positive dimensions and rows divisible by %d", e.Rows, e.Cols, bandCount)
	}
	if e.Month < 1 || e.Month > 12 {
		return fmt.Errorf("month %d is outside 1..12", e.Month)
	}
	for _, label := range []string{e.A.Label, e.B.Label} {
		if strings.TrimSpace(label) == "" || len(label) > 128 || !utf8.ValidString(label) {
			return errors.New("candidate labels must be nonblank UTF-8 (at most 128 bytes)")
		}
	}
	if e.A.Label == e.B.Label {
		return errors.New("candidate labels must differ")
	}
	return nil
}

func (e evidence) validate() error {
	if err := e.checkSetup(); err != nil {
		return err
	}
	for _, digest := range []string{e.AreasSHA256, e.ReferenceSHA256, e.A.SHA256, e.B.SHA256} {
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != 32 {
			return errors.New("each CSV must have a SHA-256 fingerprint")
		}
	}
	if len(e.Bands) != bandCount {
		return fmt.Errorf("need %d bands, got %d", bandCount, len(e.Bands))
	}
	for i, box := range e.Bands {
		south := int32(-90000 + i*5000)
		if box.South != south || box.North != south+5000 || box.AreaM2 <= 0 {
			return fmt.Errorf("invalid bounds or area for band %d", i+1)
		}
		if _, err := box.sums(); err != nil {
			return err
		}
	}
	return nil
}

func (b band) sums() ([2]*big.Int, error) {
	var result [2]*big.Int
	limit := new(big.Int).Mul(big.NewInt(b.AreaM2), big.NewInt(math.MaxInt32))
	for i, text := range []string{b.ASum, b.BSum} {
		value, ok := new(big.Int).SetString(text, 10)
		if !ok || value.Sign() < 0 || value.Cmp(limit) > 0 || value.String() != text {
			return result, fmt.Errorf("band starting at %d millidegrees has an invalid absolute error sum", b.South)
		}
		result[i] = value
	}
	return result, nil
}

func (e evidence) summarize(method string) (*decision, error) {
	if err := checkWeighting(method); err != nil {
		return nil, err
	}
	var weighted [2]big.Rat
	var totalArea big.Int
	one := big.NewInt(1)
	for _, box := range e.Bands {
		sums, err := box.sums()
		if err != nil {
			return nil, err
		}
		area := big.NewInt(box.AreaM2)
		totalArea.Add(&totalArea, area)
		divisor := one
		if method == equalBands {
			divisor = area
		}
		for i, sum := range sums {
			weighted[i].Add(&weighted[i], new(big.Rat).SetFrac(sum, divisor))
		}
	}
	divisor := big.NewRat(bandCount, 1)
	if method == areaWeighted {
		divisor.SetInt(&totalArea)
	}
	for i := range weighted {
		weighted[i].Quo(&weighted[i], divisor)
	}
	delta := new(big.Rat).Sub(&weighted[1], &weighted[0])
	winner := "tie"
	switch delta.Sign() {
	case 1:
		winner = "a"
	case -1:
		winner = "b"
	}
	a, _ := weighted[0].Float64()
	b, _ := weighted[1].Float64()
	return &decision{AMAE: a, BMAE: b, ExactBMinusA: delta.RatString(), Winner: winner}, nil
}

// The writer emits one canonical encoding for this private state schema.
// Refuse unknown fields, duplicate keys and dropped values on replay.
func decode[T any](raw []byte) (T, error) {
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return value, err
	}
	if !bytes.Equal(raw, canonical) {
		return value, errors.New("not canonical for this research law; unknown, missing or repeated fields")
	}
	return value, nil
}
