// Package column runs isolated, fixed-pressure moist physics. Layers are indexed
// from the ground up. The package does not step or import a dynamics core.
package column

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/seshat/whole"
)

const Version = 1

// Stock holds whole-column kg and signed whole J, not area-normalized values.
type Stock struct {
	WaterKG int64
	HeatJ   whole.WideJ
}

type Layer struct {
	BottomPa, PressurePa, TopPa float64
	BottomM, HeightM, TopM      float64
	U, V                        float64
	DryKG                       int64
	Air, Rain, Snow             Stock
	ConvRain, ConvSnow          Stock
}

type Surface struct {
	Kind              string // "closed", "ocean", "land", or "ice"
	SkinK, RoughnessM float64
	Liquid, Ice       Stock
}

// State is the restart record at the end of a step. Moisture in Rain/Snow is
// still aloft; Exterior accumulates net energy paid by or to outside reservoirs.
type State struct {
	Version   int
	ElapsedS  int64
	AreaM2    float64
	Layers    []Layer
	Ground    Surface
	Exterior  Stock
	Remainder map[string]float64
	// Some fractional deliveries become payable downstream before the source
	// has received a whole kg. This is an unpaid transfer, not stored water.
	DeferredWaterKG map[string]int64 `json:",omitempty"`
}

func (s State) validate() error {
	if s.Version != Version || s.ElapsedS < 0 || !positive(s.AreaM2) || len(s.Layers) == 0 {
		return fmt.Errorf("invalid column version, time, area or geometry")
	}
	switch s.Ground.Kind {
	case "closed":
	case "ocean", "land", "ice":
		if !supportedT(s.Ground.SkinK) || !positive(s.Ground.RoughnessM) || s.Ground.RoughnessM >= s.Layers[0].HeightM {
			return fmt.Errorf("invalid surface temperature or roughness")
		}
	default:
		return fmt.Errorf("unknown surface %q", s.Ground.Kind)
	}
	if s.Exterior.WaterKG != 0 || s.Ground.Liquid.WaterKG < 0 || s.Ground.Ice.WaterKG < 0 {
		return fmt.Errorf("invalid surface or exterior water")
	}
	for i, l := range s.Layers {
		validPressure := finite(l.TopPa) && l.TopPa >= 0 && l.TopPa < l.PressurePa && l.PressurePa < l.BottomPa && finite(l.BottomPa)
		validHeight := finite(l.BottomM) && l.BottomM >= 0 && l.BottomM < l.HeightM && l.HeightM < l.TopM && finite(l.TopM)
		if !validPressure || !validHeight || l.DryKG <= 0 || !finite(l.U) || !finite(l.V) {
			return fmt.Errorf("invalid pressure, height, wind or dry mass at layer %d", i)
		}
		if i > 0 && (l.BottomPa != s.Layers[i-1].TopPa || l.BottomM != s.Layers[i-1].TopM) {
			return fmt.Errorf("non-contiguous layer %d", i)
		}
		if i == 0 && l.BottomM != 0 {
			return fmt.Errorf("heights must be measured from ground")
		}
		if l.Air.WaterKG < 0 || l.Air.WaterKG >= 1<<53 || l.DryKG >= 1<<53 || !supportedT(l.TemperatureK()) {
			return fmt.Errorf("invalid air, water or enthalpy at layer %d", i)
		}
		for _, p := range []Stock{l.Rain, l.Snow, l.ConvRain, l.ConvSnow} {
			if p.WaterKG < 0 || p.WaterKG >= 1<<53 || (p.WaterKG == 0 && p.HeatJ != (whole.WideJ{})) {
				return fmt.Errorf("empty precipitation pool has enthalpy at layer %d", i)
			}
		}
	}
	if s.Remainder == nil {
		return fmt.Errorf("missing restart remainders")
	}
	for key, fraction := range s.Remainder {
		if key == "" || !(fraction > -1 && fraction < 1) {
			return fmt.Errorf("invalid remainder %q", key)
		}
	}
	for key, kg := range s.DeferredWaterKG {
		if key == "" || kg <= 0 {
			return fmt.Errorf("invalid deferred water %q", key)
		}
	}
	return nil
}

// Checkpoint encodes a completed step, including in-flight hydrometeors and
// remainders. Unknown checkpoint versions are rejected, not upgraded silently.
func (s State) Checkpoint() ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

func OpenCheckpoint(data []byte) (State, error) {
	var s State
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return State{}, err
	}
	if d.Decode(new(json.RawMessage)) != io.EOF {
		return State{}, fmt.Errorf("extra data after column checkpoint")
	}
	if err := s.validate(); err != nil {
		return State{}, err
	}
	return s, nil
}

func (s State) clone() State {
	s.Layers = slices.Clone(s.Layers)
	s.Remainder = maps.Clone(s.Remainder)
	s.DeferredWaterKG = maps.Clone(s.DeferredWaterKG)
	return s
}

func (l Layer) TemperatureK() float64 {
	return airTemperature(float64(l.DryKG), float64(l.Air.WaterKG), joules(l.Air.HeatJ))
}

// AirStock initializes the authoritative vapor and enthalpy, in whole units.
func AirStock(dryKG, vaporKG int64, temperatureK float64) (Stock, error) {
	if dryKG <= 0 || vaporKG < 0 || !supportedT(temperatureK) {
		return Stock{}, fmt.Errorf("invalid air initialization")
	}
	j, err := roundedWide(airEnthalpy(float64(dryKG), float64(vaporKG), temperatureK))
	return Stock{WaterKG: vaporKG, HeatJ: j}, err
}

func finite(x float64) bool     { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func positive(x float64) bool   { return finite(x) && x > 0 }
func supportedT(t float64) bool { return finite(t) && 123 < t && t < 332 }

func roundedWide(x float64) (whole.WideJ, error) {
	if !finite(x) {
		return whole.WideJ{}, fmt.Errorf("non-finite joules")
	}
	if x >= -0x1p63 && x < 0x1p63 {
		return whole.WideJFromInt64(int64(math.RoundToEven(x))), nil
	}
	z, _ := new(big.Float).SetFloat64(x).Int(nil)
	return whole.WideJFromBig(z)
}

func joules(x whole.WideJ) float64 {
	if int64(x.Low)>>63 == x.High {
		return float64(int64(x.Low))
	}
	v, _ := x.BigInt().Float64()
	return v
}
