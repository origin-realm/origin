package nextgate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/model"
)

const CO2Recipe = "D1 actual accepted C3 inputs and fluxes; StepV2 190000 vs 284317 milli-ppm/1"
const CO2ControlsRecipe = "same D1 representative responsive and blocked ice-free cells/1"
const CO2NativeProofKey = "flora.co2_d1_proof_sha256"

// CO2Proof is part of a report carrying the run, source and physics identity.
// This one-variable perturbation is not a second day or a PI climate run.
type CO2Proof struct {
	InitialSHA256, D1SHA256, InputsSHA256                   string
	D1Anchor                                                chronos.PrefixAnchor
	BaselineMilliPPM, AlternativeMilliPPM                   int32
	Cells, Responsive, Blocked, Unresolved                  int
	ObservedAssimilationKgC, ObservedRespirationKgC         string
	DeltaAssimilationKgC, DeltaRespirationKgC, DeltaLiveKgC string
	Recipe                                                  string       `json:"recipe,omitempty"`
	ControlsRecipe                                          string       `json:"controls_recipe,omitempty"`
	Controls                                                []CO2Control `json:"controls,omitempty"`
}

type CO2Control struct {
	Cell    int              `json:"cell"`
	Witness flora.CO2Witness `json:"witness"`
}

// NativeDigest sorts all object keys and preserves integer words. The future
// ACK anchor cannot be part of the receipt that the ACK itself will identify.
func (p CO2Proof) NativeDigest() (string, error) {
	wire, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	decoder := json.NewDecoder(bytes.NewReader(wire))
	decoder.UseNumber()
	var body map[string]any
	if err := decoder.Decode(&body); err != nil {
		return "", err
	}
	delete(body, "D1Anchor")
	canonical, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func (o *Observer) observeCO2(day Day) error {
	const key = "physiological-CO2-witness"
	if day.Receipt.Day != 1 {
		if len(day.CO2) != 0 {
			return fmt.Errorf("next gate: D1 CO2 witness presented on D%d", day.Receipt.Day)
		}
		return nil
	}
	if o.plan.Capabilities[key] != CO2Recipe || len(day.CO2) == 0 {
		o.missing("capability."+key, "no D1 same-trace C3 comparison; a recipe name alone is not evidence")
		return nil
	}
	withControls := o.plan.Capabilities["physiological-CO2-controls"] == CO2ControlsRecipe
	proof, err := BuildCO2Proof(o.plan.Initial, o.plan.Grid, day, withControls)
	if err != nil {
		return err
	}
	if withControls {
		digest, err := proof.NativeDigest()
		if err != nil || day.Receipt.Budget.Process[CO2NativeProofKey] != digest {
			return fmt.Errorf("next gate: D1 CO2 proof differs from the native receipt")
		}
		if proof.Blocked == 0 {
			o.missing("capability.physiological-CO2-controls", "no D1 blocked ice-free control with zero response")
		}
	}
	if proof.Responsive == 0 {
		o.missing("capability."+key, "no actual D1 C3 positive assimilation response")
	}
	o.co2 = &proof
	return nil
}

// BuildCO2Proof binds the comparison to D1 actual inputs, stocks and carbon
// fluxes. The writer and the ACK observer independently construct this value.
func BuildCO2Proof(initial model.DayReceipt, grid model.Grid, day Day, withControls bool) (CO2Proof, error) {
	if day.Receipt.Day != 1 {
		return CO2Proof{}, fmt.Errorf("next gate: CO2 proof is only built for D1")
	}
	p := day.Process
	n := len(grid.Cells)
	if p == nil || n == 0 || len(day.CO2) != n || len(p.Assimilation) != n || len(p.Turnover) != n || len(p.AutotrophicRespiration) != n || len(p.DetritusRespiration) != n {
		return CO2Proof{}, fmt.Errorf("next gate: D1 CO2 comparison lacks per-cell sources")
	}
	b, err := json.Marshal(day.CO2)
	if err != nil {
		return CO2Proof{}, err
	}
	sum := sha256.Sum256(b)
	proof := CO2Proof{InitialSHA256: initial.StateSHA256, D1SHA256: day.Receipt.StateSHA256, D1Anchor: day.Anchor,
		InputsSHA256: hex.EncodeToString(sum[:]), Cells: n, BaselineMilliPPM: 190000, AlternativeMilliPPM: 284317}
	if withControls {
		proof.Recipe, proof.ControlsRecipe = CO2Recipe, CO2ControlsRecipe
	}
	var opened, closed, a, r, da, dr, dl big.Int
	match := func(v View, id string, i int, want int64) bool {
		values := v.Values[id]
		return len(values) == n && (v.Known[id] == nil || len(v.Known[id]) == n && v.Known[id][i]) &&
			rawInteger(values[i]).Cmp(big.NewInt(want)) == 0
	}
	for i, x := range day.CO2 {
		y, f := x.Observed.State, x.Observed.Flux
		if x.Cell != grid.Cells[i] || x.CO2MilliPPM != proof.BaselineMilliPPM || x.Water.LandCapacityKg != x.Cell.BareLandAreaM2()*150 ||
			!match(day.Before, "flora/live", i, x.Before.LiveKgC) || !match(day.Before, "flora/detritus", i, x.Before.DetritusKgC) ||
			!match(day.After, "flora/live", i, y.LiveKgC) || !match(day.After, "flora/detritus", i, y.DetritusKgC) ||
			!match(day.After, "dry/soil", i, x.Water.State.LandLiquidKg) || !match(day.After, "dry/snow", i, x.Water.State.SnowKg) ||
			!match(day.After, "temperature/land", i, int64(x.Temperature.LandMK)) ||
			f.AssimilationKgC != p.Assimilation[i] || f.TurnoverKgC != p.Turnover[i] || f.AutotrophicRespirationKgC != p.AutotrophicRespiration[i] || f.DetritusRespirationKgC != p.DetritusRespiration[i] {
			return CO2Proof{}, fmt.Errorf("next gate: D1 CO2 cell %d differs from the bound grid, day, stocks or fluxes", i)
		}
		w, err := flora.CompareV2CO2(x, proof.AlternativeMilliPPM)
		if err != nil {
			return CO2Proof{}, fmt.Errorf("next gate: D1 CO2 cell %d: %w", i, err)
		}
		switch w.Case {
		case flora.CO2Responsive:
			proof.Responsive++
			if withControls && proof.Responsive == 1 {
				proof.Controls = append(proof.Controls, CO2Control{Cell: i, Witness: w})
			}
		case flora.CO2Unresolved:
			proof.Unresolved++
		case flora.CO2NoBareLand:
		default:
			proof.Blocked++
			if withControls && proof.Blocked == 1 {
				proof.Controls = append(proof.Controls, CO2Control{Cell: i, Witness: w})
			}
		}
		d := w.Delta
		if d.TurnoverKgC != 0 || d.DetritusKgC != 0 || d.DetritusRespirationKgC != 0 ||
			d.AutotrophicRespirationKgC != d.RespirationKgC || d.LiveKgC != d.AssimilationKgC-d.RespirationKgC {
			return CO2Proof{}, fmt.Errorf("next gate: D1 CO2 cell %d counterfactual does not close", i)
		}
		opened.Add(&opened, big.NewInt(x.Before.LiveKgC)).Add(&opened, big.NewInt(x.Before.DetritusKgC))
		closed.Add(&closed, big.NewInt(y.LiveKgC)).Add(&closed, big.NewInt(y.DetritusKgC))
		a.Add(&a, big.NewInt(f.AssimilationKgC))
		r.Add(&r, big.NewInt(f.RespirationKgC))
		da.Add(&da, big.NewInt(d.AssimilationKgC))
		dr.Add(&dr, big.NewInt(d.RespirationKgC))
		dl.Add(&dl, big.NewInt(d.LiveKgC))
	}
	ledger := day.Receipt.Budget.Flora
	net := new(big.Int).Sub(&a, &r)
	in, out := "0", "0"
	if net.Sign() < 0 {
		out = new(big.Int).Neg(net).String()
	} else {
		in = net.String()
	}
	if opened.String() != initial.Budget.Flora.Closing || ledger.Opening != opened.String() || ledger.Closing != closed.String() ||
		ledger.In != in || ledger.Out != out || ledger.Residual != "0" || new(big.Int).Add(&opened, net).Cmp(&closed) != 0 ||
		day.Receipt.Budget.Process["flora.assimilation_kg_c"] != a.String() || day.Receipt.Budget.Process["flora.respiration_kg_c"] != r.String() {
		return CO2Proof{}, fmt.Errorf("next gate: D1 plant totals differ from native opening, closing or gross carbon")
	}
	proof.ObservedAssimilationKgC, proof.ObservedRespirationKgC = a.String(), r.String()
	proof.DeltaAssimilationKgC, proof.DeltaRespirationKgC, proof.DeltaLiveKgC = da.String(), dr.String(), dl.String()
	return proof, nil
}
