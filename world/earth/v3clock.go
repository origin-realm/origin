package earth

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"time"

	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

const v3AOperatorRevision = "inm-v3-a-d4-wet-enthalpy-preflight-1"
const v3AWholeIceAuditRevision = "inm-v3-a-d4-wet-enthalpy-whole-m2-audit-2"
const v3ALimitDays = 365_000

type v3AParameters struct {
	OperatorRevision  string             `json:"operator_revision"`
	InitialCondition  string             `json:"initial_condition"`
	TerrainRouting    string             `json:"terrain_routing"`
	BasinFillSpill    string             `json:"basin_fill_spill"`
	IcebergDrift      string             `json:"iceberg_drift"`
	IcebergMelt       string             `json:"iceberg_melt"`
	UnknownWetPhase   string             `json:"unknown_wet_phase"`
	Climate           profile.Config     `json:"climate"`
	AirDiffusivityM2S int64              `json:"air_diffusivity_m2_s"`
	LimitDays         int                `json:"limit_days"`
	Material          v3MaterialIdentity `json:"material"`
}

func v3AProfile(material v3MaterialIdentity) v3AParameters {
	return v3AParameters{OperatorRevision: v3AOperatorRevision, InitialCondition: "v2-03-d0-with-v3-marine-enthalpy-reference",
		TerrainRouting: "verified-d4-single-edge-per-day-with-unproved-water-held",
		BasinFillSpill: "inactive-retained-in-terrain-stock", IcebergDrift: "inactive-retained-in-certified-landing-node",
		IcebergMelt:     "inactive-no-heat-debit",
		UnknownWetPhase: "local-minus-1.8-C-phase-reference-by-assumption; salinity-and-hydraulic-connectivity-unverified",
		Climate:         profile.PMIP4LGM(), AirDiffusivityM2S: 1_060_000, LimitDays: v3ALimitDays, Material: material}
}

// The classifier is part of the native identity. The materials and the
// physical day operator remain exactly those of the original preflight.
func v3AWholeIceAuditProfile(material v3MaterialIdentity) v3AParameters {
	p := v3AProfile(material)
	p.OperatorRevision = v3AWholeIceAuditRevision
	return p
}

func validV3AProfile(p v3AParameters, material v3MaterialIdentity) bool {
	return p == v3AProfile(material) || p == v3AWholeIceAuditProfile(material)
}

type v3OperatorFactory func(string, v3.State) (v3.Operators, error)

type v3Clock struct {
	physical                         *v3.Physical
	boundOpening                     func(string, v3.State) (v3.BoundOpening, error)
	readFamily, readOperatorRevision string
	birthColumns                     []v3BBirthColumn
	materials                        v3Materials
	ops                              v3OperatorFactory
	parameters                       v3AParameters
	parameterSHA                     string
	preview                          func(before, after v3.State, trace *v3.Trace)
	initial, current                 v3.State
	genesis, receipt                 model.DayReceipt
	priorSHA                         string
	forcing                          []model.Forcing
	drivers                          []model.V2Drivers
}

// initialV3State keeps the same INM birth as 03 without inheriting any of its
// evolved or pooled stocks. Converting marine sensible heat to its 0°C
// reference is a representation change; wet liquid mass is preserved per cell.
func initialV3State(m v3Materials) (v3.State, model.Budget, error) {
	reference, err := newSimulation(m.input, 1, -1, false)
	if err != nil {
		return v3.State{}, model.Budget{}, err
	}
	state := v3.State{RunoffSHA256: m.identity.RunoffSHA256, IceSupportsSHA256: m.identity.IceGeometrySHA256,
		Dry: make([]v3.DryCell, len(reference.initial)), Runoff: make([]runoff.Liquid, len(m.runoff.Graph.Nodes)),
		Ice: make([]water.IceSupportStockV3, len(m.ice.Supports))}
	parent := make([]wetstep.ParentOpening, len(state.Dry))
	heatSum, waterSum, carbonSum := new(big.Int), new(big.Int), new(big.Int)
	for i, c := range reference.initial {
		geometry := m.input.Grid.Cells[i]
		if c.Water.SnowKg != 0 || c.Water.NonLandSnowKg != 0 || c.Water.SeaIceKg != 0 {
			return v3.State{}, model.Budget{}, fmt.Errorf("earth V3-A: cell %d has a non-birth snow or ice stock", i)
		}
		soil, err := water.InitializeDryV3(geometry.BareLandAreaM2())
		if err != nil || soil.SoilLiquidKg != c.Water.LandLiquidKg {
			return v3.State{}, model.Budget{}, fmt.Errorf("earth V3-A: opening soil water does not match the frozen predecessor at cell %d", i)
		}
		state.Dry[i] = v3.DryCell{
			Heat: v3.DryHeat{Air: c.Heat.Air, Land: c.Heat.Land, FixedIce: c.Heat.Ice}, Flora: c.Flora, VaporKg: c.Water.VaporKg, Water: soil,
		}
		h, err := model.WideJFromEnergy(c.Heat.Sea, geometry.AreaM2)
		if err != nil {
			return v3.State{}, model.Budget{}, err
		}
		parent[i] = wetstep.ParentOpening{LiquidKg: c.Water.OceanLiquidKg, AbsoluteLiquidJ: h}
		for _, dry := range []model.Energy{c.Heat.Air, c.Heat.Land, c.Heat.Ice} {
			h, err := model.WideJFromEnergy(dry, geometry.AreaM2)
			if err != nil {
				return v3.State{}, model.Budget{}, err
			}
			heatSum.Add(heatSum, h.BigInt())
		}
		heatSum.Add(heatSum, new(big.Int).Mul(big.NewInt(c.Water.VaporKg), big.NewInt(model.VaporizationJPerKg)))
		waterSum.Add(waterSum, big.NewInt(c.Water.VaporKg)).Add(waterSum, big.NewInt(soil.SoilLiquidKg))
		carbonSum.Add(carbonSum, big.NewInt(c.Flora.LiveKgC)).Add(carbonSum, big.NewInt(c.Flora.DetritusKgC))
	}
	state.Wet, err = m.wet.InitialFromParent50M(parent)
	if err != nil {
		return v3.State{}, model.Budget{}, err
	}
	for _, n := range state.Wet.Nodes {
		waterSum.Add(waterSum, big.NewInt(n.Column.LiquidKg))
		heatSum.Add(heatSum, n.Column.LiquidSensibleJ.BigInt())
	}
	for i, configured := range m.ice.Supports {
		state.Ice[i], err = water.InitializeIceSupportV3(configured)
		if err != nil {
			return v3.State{}, model.Budget{}, err
		}
	}
	if waterSum.String() != reference.first.Budget.Water.Closing || carbonSum.String() != reference.first.Budget.Flora.Closing {
		return v3.State{}, model.Budget{}, errors.New("earth V3-A: material conservation at the new birth differs from the original D0")
	}
	ledger := func(n *big.Int) model.Ledger {
		return model.Ledger{Opening: n.String(), Closing: n.String(), In: "0", Out: "0", Residual: "0"}
	}
	return state, model.Budget{Water: ledger(waterSum), Heat: ledger(heatSum), Flora: ledger(carbonSum)}, nil
}

func newV3Clock(m v3Materials, p v3AParameters, parameterSHA string, ops v3OperatorFactory) (*v3Clock, error) {
	if !validV3AProfile(p, m.identity) || ops == nil {
		return nil, errors.New("earth V3-A: need the complete frozen INM-A profile and all operators")
	}
	s, err := newV3ClockBirth(m, p, parameterSHA)
	if err != nil {
		return nil, err
	}
	s.ops = ops
	return s, nil
}

// The C clock uses B's actual D0, radiation and sources, but has its own
// coupled operators and independent full audit. It cannot step as A/B.
func newV3ClockBirth(m v3Materials, p v3AParameters, parameterSHA string) (*v3Clock, error) {
	if !validV3AProfile(p, m.identity) {
		return nil, errors.New("earth V3-A: expected frozen birth profile and source identity")
	}
	initial, budget, err := initialV3State(m)
	if err != nil {
		return nil, err
	}
	genesis := model.DayReceipt{StateSHA256: hashV3State(initial), Budget: budget}
	return &v3Clock{readFamily: "v3-a", readOperatorRevision: p.OperatorRevision, materials: m, parameters: p, parameterSHA: parameterSHA,
		initial: initial, current: initial, genesis: genesis, receipt: genesis,
		forcing: make([]model.Forcing, len(initial.Dry)), drivers: make([]model.V2Drivers, len(initial.Dry))}, nil
}

func (s *v3Clock) step(previous model.DayReceipt, day int) (model.DayReceipt, error) {
	if s.ops == nil && s.boundOpening == nil {
		return model.DayReceipt{}, errors.New("earth V3: birth-only binding has no daily operators")
	}
	if day == s.receipt.Day && previous.Day == day-1 && previous.StateSHA256 == s.priorSHA {
		return s.receipt, nil
	}
	opening, openingReceipt := s.current, s.receipt
	if previous.Day == 0 && previous.StateSHA256 == s.genesis.StateSHA256 {
		opening, openingReceipt = s.initial, s.genesis
	}
	if previous.Day != openingReceipt.Day || previous.StateSHA256 != openingReceipt.StateSHA256 || day != previous.Day+1 {
		return model.DayReceipt{}, fmt.Errorf("earth V3-A: wrong native predecessor for day %d", day)
	}
	s.loadDayForcing(day)
	cut := v3OpeningCut(s.parameterSHA, previous)
	result, err := s.computeCore(cut, day, opening, s.forcing, s.drivers)
	if err != nil {
		return model.DayReceipt{}, err
	}
	if s.preview != nil {
		s.preview(opening, result.State, &result.Trace)
	}
	s.current, s.priorSHA = result.State, previous.StateSHA256
	s.receipt = model.DayReceipt{Day: day, StateSHA256: hashV3State(result.State), Budget: result.Budget}
	return s.receipt, nil
}

func (s *v3Clock) loadDayForcing(day int) {
	date := calendarFor(day)
	for index := range s.forcing {
		s.forcing[index] = s.materials.input.At(index, date.Month-1)
		s.drivers[index] = model.V2Drivers{DayOfYear: date.DayOfYear, CO2MilliPPM: s.parameters.Climate.Gases.CO2MilliPPM}
	}
}

func v3OpeningCut(parameterSHA string, previous model.DayReceipt) string {
	// This identifies the one physical candidate's opening receipt. It is
	// neither a public ACK nor a second clock; the native action is required.
	return v2Digest([]byte("origin.earth.v3-opening/1\n" + parameterSHA + "\n" + strconv.Itoa(previous.Day) + "\n" + previous.StateSHA256))
}

// computeCore returns the audited core result without accepting it on a clock.
func (s *v3Clock) computeCore(cut string, day int, opening v3.State, forcing []model.Forcing, drivers []model.V2Drivers) (v3.DayResult, error) {
	var (
		result  v3.DayResult
		wetArea func(int) int64
		err     error
	)
	if s.boundOpening != nil {
		bound, bindErr := s.boundOpening(cut, opening)
		if bindErr != nil {
			return v3.DayResult{}, fmt.Errorf("earth V3-A: opening operator state: %w", bindErr)
		}
		result, err = bound.Compute(forcing, drivers)
		wetArea = bound.WetAreaM2
	} else {
		ops, bindErr := s.ops(cut, opening)
		if bindErr != nil {
			return v3.DayResult{}, fmt.Errorf("earth V3-A: opening operator state: %w", bindErr)
		}
		result, err = v3.ComputeDetailed(s.materials.input.Grid, opening, forcing, drivers, ops)
		wetArea = func(node int) int64 { return ops.WetSupports[node].AreaM2 }
	}
	if err != nil {
		return v3.DayResult{}, fmt.Errorf("earth V3-A: day %d failed before ACK: %w", day, err)
	}
	for cell, temp := range result.Trace.FinalTemperature {
		if temp.AirMK < 173_150 || temp.AirMK > 338_150 {
			return v3.DayResult{}, fmt.Errorf("earth V3-A: day %d cell %d air %d mK exceeds the fixed physical bound", day, cell, temp.AirMK)
		}
	}
	for node, stock := range result.State.Wet.Nodes {
		// When ice only partially covers the node its thickness is 900/917 m
		// under the model's footprint rule. Above that, full support area is
		// the actual ice-covered area. Floating snow and icebergs are excluded.
		if stock.Column.IceKg > 20*917*wetArea(node) {
			return v3.DayResult{}, fmt.Errorf("earth V3-A: day %d wet node %d exceeds the 20 m sea-ice thickness bound", day, node)
		}
	}
	return result, nil
}

func (s *v3Clock) native(out string) native.Runner {
	return native.Runner{Out: out, ManifestSHA256: s.parameters.Material.InputSHA256,
		Limit: s.parameters.LimitDays, Initial: s.genesis, Step: s.step,
		PhysicsV3: &native.PhysicsV3{ParametersSHA256: s.parameterSHA}}
}

func (s *v3Clock) advance(ctx context.Context, out string, from, until int) (model.DayReceipt, error) {
	return s.native(out).Pace(ctx, from, until, time.Nanosecond, native.PaceHooks{})
}
