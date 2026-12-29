package earth

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"os"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// Both inputs are fixed before spin-up. The ice is not observed LGM ice:
// it is the certified-open cell mass on a named, closed control cut. The
// model temperature input is used exactly once at birth, never for scoring.
const (
	warmRule       = "origin.earth.stable-opening/1: g0 D0 January tas mK * B dry capacity, integer J via amount; stable-02 D365 open sea ice kg by cumulative area floor, equal liquid removed, both phases at 271350 mK on ice-bearing nodes only"
	warmIceName    = "opening-ice-d365.i8"
	warmProofName  = "opening-v3-c-stable.json"
	warmIceSHA     = "d1473c427c538dcb3873b97d9f985eaa62e4b2866705d3cfe37fa8a0f0e19780"
	warmAirSHA     = "6b917f7721fc6effb0740f8eb5aa89ef1724bdc61fe4ad675d083e576cfd6cd1"
	warmIceState   = "62ce64421c351c52d0d436f8f5106bb75c062b6e9a9d3aecc0d33f48d7dbb14e"
	warmIcePrefix  = "sha256:5a5a9e9b27abecb718f1a870f16711568907ebbc01e66ed591a7ec1f28e7dbb2"
	warmIceWorld   = "sha256:ba7ff642dd82f34c1004d0c668f640f5f26b776c2acd6b7bcf4a1d725ec6db6e"
	warmFreezingMK = 271350
)

type warmCell struct {
	Cell          int    `json:"cell"`
	AirMK         int32  `json:"air_mk"`
	AirDeltaJ     string `json:"delta_air_j"`
	SeaIceKg      int64  `json:"ice_kg,string"`
	LiquidDeltaKg int64  `json:"delta_liquid_kg,string"`
	WetDeltaJ     string `json:"delta_wet_enthalpy_j"`
}

type warmCertificate struct {
	Rule            string     `json:"opening_rule"`
	ColdSHA         string     `json:"base_physical_b_d0_sha256"`
	PhysicalSHA     string     `json:"new_physical_b_d0_sha256"`
	SourceSHA       string     `json:"climate_source_sha256"`
	JanuarySHA      string     `json:"opening_air_january_sha256"`
	IceSHA          string     `json:"opening_ice_sha256"`
	IceSourceWorld  string     `json:"ice_source_world"`
	IceSourcePrefix string     `json:"ice_source_d365_prefix"`
	IceSourceSHA    string     `json:"ice_source_d365_state_sha256"`
	SeaIceKg        string     `json:"delta_ice_kg"`
	LiquidKg        string     `json:"delta_liquid_kg"`
	WaterKg         string     `json:"delta_water_kg"`
	AirJ            string     `json:"delta_air_j"`
	LiquidJ         string     `json:"delta_liquid_sensible_j"`
	IceJ            string     `json:"delta_ice_sensible_j"`
	LatentJ         string     `json:"delta_latent_j"`
	TotalJ          string     `json:"delta_total_j"`
	Cells           []warmCell `json:"cells"`
}

func (p *v3StableParameters) bindWarm(proof string) {
	p.WarmRecipe, p.WarmIceSHA, p.WarmAirSHA, p.WarmProofSHA = warmRule, warmIceSHA, warmAirSHA, proof
}

func readOpeningIce(name string) ([]byte, error) {
	body, err := os.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("earth stable: read D365 ice input: %w", err)
	}
	if len(body) != 36*72*8 || v2Digest(body) != warmIceSHA {
		return nil, fmt.Errorf("earth stable: -warm-ice requires the g0 stable-02 D365 certified-open masses (2592 little-endian int64 kg, SHA256 %s)", warmIceSHA)
	}
	return body, nil
}

// Make the certificate from a new B baseline, then discard the scratch
// state. The actual archive must derive it again from its own raw packs.
func prepareWarmProof(m v3Materials, p v3StableParameters, b []v3BBirthColumn, ice []byte) ([]byte, error) {
	m, err := makeV3StableOcean(m)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(p.Atmosphere.InheritedB)
	if err != nil {
		return nil, err
	}
	c, thermal, err := compileV3BBirthCore(m, p.Atmosphere.InheritedB, v2Digest(body), b, false, false)
	if err != nil {
		return nil, err
	}
	cert, err := applyWarmD0(c, thermal, ice, p.Atmosphere.BPhysicalD0SHA256)
	if err != nil {
		return nil, err
	}
	return json.Marshal(cert)
}

func warmIceByArea(support []wetstep.Support, ice []int64) ([]int64, error) {
	area, used, paid := make([]int64, len(ice)), make([]int64, len(ice)), make([]int64, len(ice))
	for _, s := range support {
		if s.Cell < 0 || s.Cell >= len(ice) || s.AreaM2 <= 0 {
			return nil, fmt.Errorf("warm birth: invalid water footprint")
		}
		if s.Class == wetstep.CertifiedOpen {
			area[s.Cell] += s.AreaM2
		}
	}
	for i, kg := range ice {
		if kg < 0 || kg > area[i]*v3StableSeaIceLimitKgM2 {
			return nil, fmt.Errorf("warm birth: D365 ice outside certified footprint or 20 m at %d", i)
		}
	}
	out := make([]int64, len(support))
	var x, y big.Int
	for i, s := range support {
		cell := s.Cell
		if s.Class != wetstep.CertifiedOpen || ice[cell] == 0 {
			continue
		}
		used[cell] += s.AreaM2
		x.Mul(x.SetInt64(ice[cell]), y.SetInt64(used[cell]))
		upto := x.Quo(&x, y.SetInt64(area[cell])).Int64()
		out[i] = upto - paid[cell]
		paid[cell] = upto
		if out[i] < 0 || out[i] > s.AreaM2*v3StableSeaIceLimitKgM2 {
			return nil, fmt.Errorf("warm birth: unsupported ice on node %d", i)
		}
	}
	if !slices.Equal(paid, ice) {
		return nil, fmt.Errorf("warm birth: not all ice reached its own cell")
	}
	return out, nil
}

func applyWarmD0(c *v3Clock, thermal *heat.V3BThermal, ice []byte, oldSHA string) (warmCertificate, error) {
	var empty warmCertificate
	m := c.materials
	g := m.input.Grid
	n := len(g.Cells)
	if n != 2592 || len(ice) != 8*n || v2Digest(ice) != warmIceSHA || c.receipt.Day != 0 {
		return empty, fmt.Errorf("warm birth: no bound D0 or different ice input")
	}
	if err := checkV3StableBirthMatchesB(c.initial, oldSHA); err != nil {
		return empty, err
	}
	result := warmCertificate{Rule: warmRule, ColdSHA: oldSHA, SourceSHA: m.identity.InputSHA256, JanuarySHA: warmAirSHA, IceSHA: warmIceSHA,
		IceSourceWorld: warmIceWorld, IceSourceSHA: warmIceState, IceSourcePrefix: warmIcePrefix, Cells: make([]warmCell, n)}
	tas, kg, wetDelta := make([]byte, 0, n*4), make([]int64, n), make([]big.Int, n)
	var airJ, liquidJ, iceJ, latentJ, totalJ, iceKg, liquidKg big.Int
	after := c.initial
	after.Dry = slices.Clone(after.Dry)
	for i, cell := range g.Cells {
		mk := m.input.At(i, 0).TASMk
		tas = binary.LittleEndian.AppendUint32(tas, uint32(mk))
		kg[i] = int64(binary.LittleEndian.Uint64(ice[8*i:]))
		old, err := model.WideJFromEnergy(after.Dry[i].Heat.Air, cell.AreaM2)
		if err != nil {
			return empty, err
		}
		e, err := thermal.JanuaryBirthAir(cell, mk)
		if err != nil {
			return empty, err
		}
		fresh, err := model.WideJFromEnergy(e, cell.AreaM2)
		if err != nil {
			return empty, err
		}
		delta := new(big.Int).Sub(fresh.BigInt(), old.BigInt())
		airJ.Add(&airJ, delta)
		after.Dry[i].Heat.Air = e
		result.Cells[i] = warmCell{Cell: i, AirMK: mk, SeaIceKg: kg[i], LiquidDeltaKg: -kg[i], AirDeltaJ: delta.String()}
	}
	if v2Digest(tas) != warmAirSHA {
		return empty, fmt.Errorf("warm birth: January tas on the actual grid differs from the locked mK source")
	}
	support := m.topology.Nodes()
	frozen, err := warmIceByArea(support, kg)
	if err != nil {
		return empty, err
	}
	stocks := slices.Clone(after.Wet.Nodes)
	for i, k := range frozen {
		if k == 0 {
			continue
		}
		cell := support[i].Cell
		col := &stocks[i].Column
		if col.IceKg != 0 || col.LiquidKg <= k || col.IceSensibleJ != (model.WideJ{}) {
			return empty, fmt.Errorf("warm birth: invalid opening reservoir %d", i)
		}
		prev := col.LiquidSensibleJ.BigInt()
		col.LiquidKg -= k
		col.IceKg = k
		col.LiquidSensibleJ, err = freesurface.SensibleAtTemperature(col.LiquidKg, warmFreezingMK)
		if err != nil {
			return empty, err
		}
		col.IceSensibleJ, err = dynamicsea.IceSensibleAtMK(k, warmFreezingMK)
		if err != nil {
			return empty, err
		}
		if _, err := dynamicsea.Diagnose(*col); err != nil {
			return empty, err
		}
		loss := new(big.Int).Sub(col.LiquidSensibleJ.BigInt(), prev)
		latent := new(big.Int).Mul(big.NewInt(-model.FusionJPerKg), big.NewInt(k))
		wetDelta[cell].Add(&wetDelta[cell], loss).Add(&wetDelta[cell], latent).Add(&wetDelta[cell], col.IceSensibleJ.BigInt())
		liquidJ.Add(&liquidJ, loss)
		iceJ.Add(&iceJ, col.IceSensibleJ.BigInt())
		latentJ.Add(&latentJ, latent)
		iceKg.Add(&iceKg, big.NewInt(k))
		liquidKg.Add(&liquidKg, big.NewInt(col.LiquidKg-c.initial.Wet.Nodes[i].Column.LiquidKg))
	}
	after.Wet, err = m.wet.InitialState(stocks)
	if err != nil {
		return empty, err
	}
	if !slices.Equal(after.Wet.PressureRemainderKg, c.initial.Wet.PressureRemainderKg) || iceKg.Sign() <= 0 ||
		new(big.Int).Add(&iceKg, &liquidKg).Sign() != 0 {
		return empty, fmt.Errorf("warm birth: changed a carry or added water")
	}
	for i := range wetDelta {
		result.Cells[i].WetDeltaJ = wetDelta[i].String()
	}
	totalJ.Add(&airJ, &liquidJ).Add(&totalJ, &iceJ).Add(&totalJ, &latentJ)
	result.SeaIceKg, result.LiquidKg, result.WaterKg = iceKg.String(), liquidKg.String(), "0"
	result.AirJ, result.LiquidJ, result.IceJ, result.LatentJ, result.TotalJ = airJ.String(), liquidJ.String(), iceJ.String(), latentJ.String(), totalJ.String()
	projected := after
	projected.Wet.Scheme = wetstep.StateScheme
	result.PhysicalSHA = hashV3State(projected)
	if result.PhysicalSHA == oldSHA {
		return empty, fmt.Errorf("warm birth: did not produce a different opening")
	}
	budget := c.genesis.Budget
	heat0, ok := new(big.Int).SetString(budget.Heat.Closing, 10)
	if !ok || budget.Heat.Opening != budget.Heat.Closing {
		return empty, fmt.Errorf("warm birth: no exact base heat")
	}
	h := heat0.Add(heat0, &totalJ).String()
	budget.Heat = model.Ledger{Opening: h, Closing: h, In: "0", Out: "0", Residual: "0"}
	budget.Process = maps.Clone(budget.Process)
	for key, value := range map[string]string{"water_kg": result.WaterKg, "ice_kg": result.SeaIceKg, "liquid_kg": result.LiquidKg, "air_j": result.AirJ, "liquid_sensible_j": result.LiquidJ, "ice_sensible_j": result.IceJ, "latent_j": result.LatentJ, "total_j": result.TotalJ} {
		budget.Process["opening.warm_minus_cold_"+key] = value
	}
	c.initial, c.current = after, after
	c.genesis = model.DayReceipt{StateSHA256: hashV3State(after), Budget: budget}
	c.receipt = c.genesis
	return result, nil
}
