package earth

import (
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	nextgate "github.com/origin-realm/origin/world/earth/stability/next"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// D4 is the actual first-year physical store, not a waiting/default Global
// store. Every stock follows Graph.Nodes' original order and certified member
// area. A terminal is a diagnostic subset of this SAME Runoff[] inventory.
type v3StableStateMapper struct {
	grid                                              model.Grid
	columns                                           []cloudc.BColumn
	wet                                               []wetstep.Support
	ice                                               []water.IceSupport
	terrainIDs                                        []uint64
	terrainCell                                       []int
	pressureFaces                                     int
	graphSHA, routeSHA, runoffSHA, iceSHA, columnsSHA string
	fields                                            []nextgate.Field
	carries                                           []nextgate.CarrySpec
	meta                                              []nextgate.MetaSpec
	classArea                                         map[string][]int64
	groundArea, shelfArea, terrainArea                []int64
	airBindings                                       []nextgate.AirBinding
	temperatures                                      func(v3.State) ([]model.Temperatures, error)
}

func newV3StableStateMapper(grid model.Grid, columns []cloudc.BColumn, wet []wetstep.Support, ice []water.IceSupport,
	terrain runoff.RunoffBinding, birth cloudfallout.State, pressureFaces int, temperatures func(v3.State) ([]model.Temperatures, error)) (*v3StableStateMapper, error) {
	n := len(grid.Cells)
	if n == 0 || len(columns) != n || len(birth.Core.Dry) != n || len(wet) != len(birth.Core.Wet.Nodes) || len(ice) != len(birth.Core.Ice) || len(terrain.Graph.Nodes) != len(birth.Core.Runoff) || pressureFaces < 0 || len(birth.Core.Wet.PressureRemainderKg) != pressureFaces || temperatures == nil {
		return nil, fmt.Errorf("C-stable mapper: actual D4/column/wet/fixed/temperature shape missing")
	}
	if birth.Core.Wet.Scheme != wetstep.SimpleStateScheme || terrain.SourceSHA256 == "" || birth.Core.RunoffSHA256 != terrain.SourceSHA256 || birth.Identity.PostAdjustment.ColumnsSHA256 != cloudc.ColumnsSHA256(columns) {
		return nil, fmt.Errorf("C-stable mapper: different actual Simple/D4/column identity")
	}
	m := &v3StableStateMapper{grid: grid, columns: append([]cloudc.BColumn(nil), columns...), wet: append([]wetstep.Support(nil), wet...), ice: append([]water.IceSupport(nil), ice...), terrainIDs: make([]uint64, len(terrain.Graph.Nodes)), pressureFaces: pressureFaces, graphSHA: birth.Core.Wet.GraphSHA256, routeSHA: birth.Core.Wet.RouteSHA256, runoffSHA: birth.Core.RunoffSHA256, iceSHA: birth.Core.IceSupportsSHA256, columnsSHA: birth.Identity.PostAdjustment.ColumnsSHA256, classArea: map[string][]int64{}, groundArea: make([]int64, n), shelfArea: make([]int64, n), terrainArea: make([]int64, n), terrainCell: make([]int, len(terrain.Graph.Nodes)), temperatures: temperatures}
	m.grid.Cells = append([]model.Cell(nil), grid.Cells...)
	for i, c := range columns {
		if c.Geometry.AreaM2 != grid.Cells[i].AreaM2 {
			return nil, fmt.Errorf("C-stable mapper: actual column area changed")
		}
		m.airBindings = append(m.airBindings, nextgate.AirBinding{AreaM2: c.Geometry.AreaM2, DryMassBits: math.Float64bits(c.DryMassKg), CpBits: math.Float64bits(cloud.V3BDryAirCpJPerKgK), CapacityJm2KBits: math.Float64bits(c.Geometry.SensibleCapacityJm2K), SourceSHA256: m.columnsSHA})
	}
	for _, support := range wet {
		if support.Cell < 0 || support.Cell >= n || support.AreaM2 <= 0 || support.Class < wetstep.CertifiedOpen || support.Class > wetstep.UnderFixedShelf {
			return nil, fmt.Errorf("C-stable mapper: unbound actual wet support")
		}
		class := v3StableWetClass(support.Class)
		if m.classArea[class] == nil {
			m.classArea[class] = make([]int64, n)
		}
		m.classArea[class][support.Cell] += support.AreaM2
	}
	for i, support := range ice {
		if support.Cell < 0 || support.Cell >= n || support.AreaM2 <= 0 || birth.Core.Ice[i].SupportID != support.ID {
			return nil, fmt.Errorf("C-stable mapper: original fixed support order/area missing")
		}
		switch support.Kind {
		case water.GroundedIceSupport:
			m.groundArea[support.Cell] += support.AreaM2
		case water.ShelfIceSupport:
			m.shelfArea[support.Cell] += support.AreaM2
		default:
			return nil, fmt.Errorf("C-stable mapper: unknown fixed support class")
		}
	}
	for i, node := range terrain.Graph.Nodes {
		if node.ID < 0 || len(node.Members) == 0 {
			return nil, fmt.Errorf("C-stable mapper: original D4 node has no proven members")
		}
		cell := node.Members[0].CellID
		if cell < 0 || cell >= n {
			return nil, fmt.Errorf("C-stable mapper: D4 member has no original parent")
		}
		for _, member := range node.Members {
			if member.CellID != cell || member.AreaM2 <= 0 {
				return nil, fmt.Errorf("C-stable mapper: cross-parent or unknown-area D4 pool needs a true allocation; no invented split")
			}
			m.terrainArea[cell] += member.AreaM2
		}
		m.terrainCell[i] = cell
		m.terrainIDs[i] = uint64(node.ID)
	}
	for cell, g := range grid.Cells {
		if m.groundArea[cell] != g.LandAreaM2()-g.BareLandAreaM2() || m.shelfArea[cell] != g.NonLandIceM2 {
			return nil, fmt.Errorf("C-stable mapper: fixed ground/shelf source partition differs at %d", cell)
		}
		var totalWet int64
		for _, area := range m.classArea {
			totalWet += area[cell]
		}
		if totalWet != g.OceanAreaM2() {
			return nil, fmt.Errorf("C-stable mapper: actual wet class partition differs at %d", cell)
		}
		if m.terrainArea[cell] > g.AreaM2 {
			return nil, fmt.Errorf("C-stable mapper: D4 source members overlap at %d", cell)
		}
	}
	if err := m.buildCatalog(); err != nil {
		return nil, err
	}
	return m, nil
}

func v3StableWetClass(c wetstep.SupportClass) string { return "wet-class/" + strconv.Itoa(int(c)) }
func v3StableWetID(class, role string) string        { return class + "/" + role }

func (m *v3StableStateMapper) field(id, role string, kind nextgate.Kind, area []int64, class string, cold bool) {
	latent := int64(0)
	if kind == nextgate.Water {
		switch role {
		case "vapor":
			latent = model.VaporizationJPerKg
		case "cloud-ice", "bare-snow", "grounded-snow", "shelf-snow", "grounded-smb", "shelf-smb", "pure-salt-ice", "supported-floating-snow", "detached-floating-snow", "iceberg":
			latent = -model.FusionJPerKg
		}
	}
	m.fields = append(m.fields, nextgate.Field{ID: id, Role: role, Owner: id, Source: "actual C-stable native owner: " + id, Kind: kind, AreaM2: append([]int64(nil), area...), SupportClass: class, LatentJPerKg: latent, Cold: cold, Available: true})
	if kind == nextgate.Heat {
		partner := ""
		switch role {
		case "bare-snow-cold":
			partner = "dry/snow"
		case "grounded-snow-cold", "shelf-snow-cold", "grounded-smb-cold", "shelf-smb-cold":
			partner = id[:len(id)-len("-cold")]
		case "wet-liquid-sensible":
			partner = v3StableWetID(class, "wet-liquid")
		case "pure-salt-ice-cold", "supported-floating-snow-cold", "detached-floating-snow-cold", "iceberg-cold":
			partner = id[:len(id)-len("-cold")]
		case "retained-liquid-sensible":
			partner = "terrain/liquid"
		}
		m.fields[len(m.fields)-1].MassPartner = partner
	}
}

func (m *v3StableStateMapper) buildCatalog() error {
	n := len(m.grid.Cells)
	whole, bare, fixed := make([]int64, n), make([]int64, n), make([]int64, n)
	for i, c := range m.grid.Cells {
		whole[i], bare[i], fixed[i] = c.AreaM2, c.BareLandAreaM2(), c.IceSurfaceAreaM2()
	}
	for _, f := range []struct {
		id, role string
		kind     nextgate.Kind
		area     []int64
		cold     bool
	}{
		{"dry/air-H", "air-sensible", nextgate.Heat, whole, false}, {"dry/land-H", "land-sensible", nextgate.Heat, bare, false}, {"dry/fixed-H", "fixed-ice-sensible", nextgate.Heat, fixed, false},
		{"dry/vapor", "vapor", nextgate.Water, whole, false}, {"cloud/liquid", "cloud-liquid", nextgate.Water, whole, false}, {"cloud/ice", "cloud-ice", nextgate.Water, whole, false},
		{"dry/soil", "soil-liquid", nextgate.Water, bare, false}, {"dry/snow", "bare-snow", nextgate.Water, bare, false}, {"dry/snow-cold", "bare-snow-cold", nextgate.Heat, bare, true},
		{"flora/live", "live-carbon", nextgate.Carbon, bare, false}, {"flora/detritus", "detritus-carbon", nextgate.Carbon, bare, false},
	} {
		m.field(f.id, f.role, f.kind, f.area, "", f.cold)
	}
	for _, kind := range []string{"grounded", "shelf"} {
		area := m.groundArea
		if kind == "shelf" {
			area = m.shelfArea
		}
		for _, phase := range []string{"snow", "smb"} {
			role := kind + "-" + phase
			m.field("fixed/"+role, role, nextgate.Water, area, "", false)
			m.field("fixed/"+role+"-cold", role+"-cold", nextgate.Heat, area, "", true)
		}
	}
	for _, class := range []string{"wet-class/1", "wet-class/2", "wet-class/3"} {
		area := m.classArea[class]
		if area == nil {
			continue
		}
		for _, role := range []string{"wet-liquid", "pure-salt-ice", "supported-floating-snow", "detached-floating-snow", "iceberg"} {
			m.field(v3StableWetID(class, role), role, nextgate.Water, area, class, false)
			heatRole := role + "-cold"
			cold := true
			if role == "wet-liquid" {
				heatRole = "wet-liquid-sensible"
				cold = false
			}
			m.field(v3StableWetID(class, heatRole), heatRole, nextgate.Heat, area, class, cold)
		}
		f := nextgate.Field{ID: class + "/liquid-mixed-proxy", Role: "mixed-layer-temperature-proxy", Source: "actual dynamicsea.Diagnose(Column).LiquidMK, fixed supported area; no liquid is unknown", Kind: nextgate.Temperature, AreaM2: append([]int64(nil), area...), SupportClass: class, Available: true, Scale: make([]*big.Rat, n)}
		for i, a := range area {
			f.Scale[i] = big.NewRat(1, 1000*max(1, a))
		}
		m.fields = append(m.fields, f)
	}
	m.field("terrain/liquid", "retained-liquid", nextgate.Water, m.terrainArea, "terrain-d4", false)
	m.field("terrain/sensible", "retained-liquid-sensible", nextgate.Heat, m.terrainArea, "terrain-d4", false)
	air, err := nextgate.FinalAirField("temperature/air", "dry/air-H", m.airBindings)
	if err != nil {
		return err
	}
	m.fields = append(m.fields, air)
	for _, f := range []struct {
		id, role string
		area     []int64
	}{{"temperature/land", "land-temperature", bare}, {"temperature/fixed", "fixed-ice-temperature", fixed}} {
		m.fields = append(m.fields, nextgate.Field{ID: f.id, Role: f.role, Source: "actual post-C FinalTemperature", Kind: nextgate.Temperature, AreaM2: append([]int64(nil), f.area...), Available: true})
	}
	m.carries = []nextgate.CarrySpec{{ID: "dry/rain-rem", Source: "Water.Carry.PrecipRem", Kind: nextgate.UnsignedRate, Count: n, Available: true}, {ID: "dry/snow-rem", Source: "Water.Carry.SnowfallRem", Kind: nextgate.UnsignedRate, Count: n, Available: true}, {ID: "dry/evap-rem", Source: "Water.Carry.EvapRem", Kind: nextgate.SignedRate, Count: n, Available: true}, {ID: "cloud/liquid-plan", Source: "State.Carry.Liquid", Kind: nextgate.DyadicPlan, Count: n, Available: true}, {ID: "cloud/ice-plan", Source: "State.Carry.Ice", Kind: nextgate.DyadicPlan, Count: n, Available: true}, {ID: "wet/pressure-rem", Source: "native face PressureRemainderKg IEEE words", Kind: nextgate.BoundFace, Count: m.pressureFaces, Available: true}, {ID: "fixed/smb-rem", Source: "Ice[].SMBRem", Kind: nextgate.BoundedInteger, Denominator: water.SMBRelaxationDays, Count: len(m.ice), Available: true}}
	m.meta = []nextgate.MetaSpec{{ID: "core/day", Source: "Core.Day", Count: 1}, {ID: "wet/simple-six", Source: "native Simple six hash words; physical echo/meta only", Count: 6 * len(m.wet)}, {ID: "fixed/identity-day-membership", Source: "SupportID/Day/OpeningSnowKg/PersistentSnowKg", Count: 4 * len(m.ice)}, {ID: "terrain/node-ids", Source: "Graph.Nodes original native order", Count: len(m.terrainIDs)}}
	return nil
}

func (m *v3StableStateMapper) Plan(base nextgate.Plan) nextgate.Plan {
	base.Grid = m.grid
	base.Fields = append([]nextgate.Field(nil), m.fields...)
	base.Carries = append([]nextgate.CarrySpec(nil), m.carries...)
	base.Metadata = append([]nextgate.MetaSpec(nil), m.meta...)
	base.AirColumns = append([]nextgate.AirBinding(nil), m.airBindings...)
	base.TerrainMode = "d4-source-graph"
	base.RetentionAreaByClass = map[string][]int64{"terrain-d4": append([]int64(nil), m.terrainArea...)}
	base.WetNodes = map[string]nextgate.NodeSupport{}
	base.OpenSeaAreaM2 = make([]int64, len(m.grid.Cells))
	for i, s := range m.wet {
		base.WetNodes[strconv.Itoa(i)] = nextgate.NodeSupport{Cell: s.Cell, AreaM2: s.AreaM2, SourceClass: v3StableWetClass(s.Class)}
		if s.Class == wetstep.CertifiedOpen {
			base.OpenSeaAreaM2[s.Cell] += s.AreaM2
		}
	}
	return base
}

func (m *v3StableStateMapper) Project(state cloudfallout.State, final []model.Temperatures) (nextgate.View, error) {
	n := len(m.grid.Cells)
	if len(state.Core.Dry) != n || len(state.Clouds) != n || len(state.Carry) != n || len(final) != n || len(state.Core.Wet.Nodes) != len(m.wet) || len(state.Core.Ice) != len(m.ice) || len(state.Core.Runoff) != len(m.terrainIDs) || len(state.Core.Wet.PressureRemainderKg) != m.pressureFaces || state.Core.Wet.Scheme != wetstep.SimpleStateScheme || state.Core.Wet.GraphSHA256 != m.graphSHA || state.Core.Wet.RouteSHA256 != m.routeSHA || state.Core.RunoffSHA256 != m.runoffSHA || state.Core.IceSupportsSHA256 != m.iceSHA || state.Identity.PostAdjustment.ColumnsSHA256 != m.columnsSHA {
		return nextgate.View{}, fmt.Errorf("C-stable mapper: complete actual native shape/scheme/material identity differs")
	}
	v := nextgate.View{Values: map[string][]model.WideJ{}, Known: map[string][]bool{}, Carries: map[string][]nextgate.Carry{}, Meta: map[string][]uint64{}}
	for _, f := range m.fields {
		if f.Alias == "" {
			v.Values[f.ID] = make([]model.WideJ, n)
		}
		if f.Role == "mixed-layer-temperature-proxy" {
			v.Known[f.ID] = make([]bool, n)
			for i, a := range f.AreaM2 {
				v.Known[f.ID][i] = a > 0
			}
		}
	}
	for _, c := range m.carries {
		v.Carries[c.ID] = make([]nextgate.Carry, c.Count)
	}
	for _, spec := range m.meta {
		v.Meta[spec.ID] = make([]uint64, spec.Count)
	}
	v.Meta["core/day"][0] = uint64(state.Core.Day)
	put := func(id string, cell int, w model.WideJ) error {
		sum, err := model.AddWideJ(v.Values[id][cell], w)
		if err != nil {
			return err
		}
		v.Values[id][cell] = sum
		return nil
	}
	kg := func(id string, cell int, amount int64) error {
		if amount < 0 {
			return fmt.Errorf("C-stable mapper: negative actual stock %s", id)
		}
		return put(id, cell, model.WideJ{Low: uint64(amount)})
	}
	for i, d := range state.Core.Dry {
		for _, x := range []struct {
			id string
			e  model.Energy
		}{{"dry/air-H", d.Heat.Air}, {"dry/land-H", d.Heat.Land}, {"dry/fixed-H", d.Heat.FixedIce}} {
			j, err := nextgate.WholeEnergy(x.e, m.grid.Cells[i].AreaM2)
			if err != nil {
				return nextgate.View{}, err
			}
			if err := put(x.id, i, j); err != nil {
				return nextgate.View{}, err
			}
		}
		for _, x := range []struct {
			id     string
			amount int64
		}{{"dry/vapor", d.VaporKg}, {"dry/soil", d.Water.SoilLiquidKg}, {"dry/snow", d.Water.Snow.Kg}, {"cloud/liquid", state.Clouds[i].LiquidKg}, {"cloud/ice", state.Clouds[i].IceKg}, {"flora/live", d.Flora.LiveKgC}, {"flora/detritus", d.Flora.DetritusKgC}} {
			if err := kg(x.id, i, x.amount); err != nil {
				return nextgate.View{}, err
			}
		}
		if err := put("dry/snow-cold", i, d.Water.Snow.ColdJ); err != nil {
			return nextgate.View{}, err
		}
		v.Values["temperature/land"][i] = v3StableSignedWord(int64(final[i].LandMK))
		v.Values["temperature/fixed"][i] = v3StableSignedWord(int64(final[i].IceMK))
		v.Carries["dry/rain-rem"][i].Integer = d.Water.Carry.PrecipRem
		v.Carries["dry/snow-rem"][i].Integer = d.Water.Carry.SnowfallRem
		v.Carries["dry/evap-rem"][i].Integer = d.Water.Carry.EvapRem
		carry := state.Carry[i]
		if err := cloudfallout.ValidateCarry(carry); err != nil {
			return nextgate.View{}, err
		}
		if state.Clouds[i].LiquidKg == 0 && carry.Liquid != (cloud.DyadicFractionV3{}) || state.Clouds[i].IceKg == 0 && carry.Ice != (cloud.DyadicFractionV3{}) {
			return nextgate.View{}, fmt.Errorf("C-stable mapper: carry without actual cloud phase")
		}
		v.Carries["cloud/liquid-plan"][i] = nextgate.Carry{NumeratorHex: carry.Liquid.NumeratorHex, Shift: carry.Liquid.Shift}
		v.Carries["cloud/ice-plan"][i] = nextgate.Carry{NumeratorHex: carry.Ice.NumeratorHex, Shift: carry.Ice.Shift}
	}
	for i, s := range state.Core.Wet.Nodes {
		support := m.wet[i]
		class, cell := v3StableWetClass(support.Class), support.Cell
		for _, x := range []struct {
			role   string
			amount int64
		}{{"wet-liquid", s.Column.LiquidKg}, {"pure-salt-ice", s.Column.IceKg}, {"supported-floating-snow", s.FloatingSnowKg}, {"detached-floating-snow", s.DetachedSnowKg}, {"iceberg", s.IcebergKg}} {
			if err := kg(v3StableWetID(class, x.role), cell, x.amount); err != nil {
				return nextgate.View{}, err
			}
		}
		for _, x := range []struct {
			role string
			j    model.WideJ
		}{{"wet-liquid-sensible", s.Column.LiquidSensibleJ}, {"pure-salt-ice-cold", s.Column.IceSensibleJ}, {"supported-floating-snow-cold", s.FloatingSnowSensibleJ}, {"detached-floating-snow-cold", s.DetachedSnowSensibleJ}, {"iceberg-cold", s.IcebergSensibleJ}} {
			if err := put(v3StableWetID(class, x.role), cell, x.j); err != nil {
				return nextgate.View{}, err
			}
		}
		words := v.Meta["wet/simple-six"][6*i : 6*i+6]
		copy(words, []uint64{uint64(s.DetachedSnowKg), uint64(s.DetachedSnowSensibleJ.High), s.DetachedSnowSensibleJ.Low, uint64(s.DetachedProvedKg), uint64(s.DetachedPatchLo), uint64(s.DetachedPatchHi)})
		id := class + "/liquid-mixed-proxy"
		if s.Column.LiquidKg == 0 {
			v.Known[id][cell] = false
		} else {
			temperature, err := dynamicsea.Diagnose(s.Column)
			if err != nil {
				return nextgate.View{}, err
			}
			weighted := new(big.Int).Mul(big.NewInt(int64(temperature.LiquidMK)), big.NewInt(support.AreaM2))
			word, err := model.WideJFromBig(weighted)
			if err != nil {
				return nextgate.View{}, err
			}
			if err := put(id, cell, word); err != nil {
				return nextgate.View{}, err
			}
		}
	}
	for i, value := range state.Core.Wet.PressureRemainderKg {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nextgate.View{}, fmt.Errorf("C-stable mapper: nonfinite native pressure carry")
		}
		v.Carries["wet/pressure-rem"][i].FloatBits = math.Float64bits(value)
	}
	for i, s := range state.Core.Ice {
		support := m.ice[i]
		if s.SupportID != support.ID || s.Day != state.Core.Day {
			return nextgate.View{}, fmt.Errorf("C-stable mapper: actual fixed support/order/day differs")
		}
		kind := "grounded"
		if support.Kind == water.ShelfIceSupport {
			kind = "shelf"
		}
		for _, x := range []struct {
			phase string
			p     water.IceSupportParcel
		}{{"snow", s.Snow}, {"smb", s.SMB}} {
			id := "fixed/" + kind + "-" + x.phase
			if err := kg(id, support.Cell, x.p.Kg); err != nil {
				return nextgate.View{}, err
			}
			if err := put(id+"-cold", support.Cell, x.p.ColdJ); err != nil {
				return nextgate.View{}, err
			}
		}
		v.Carries["fixed/smb-rem"][i].Integer = s.SMBRem
		copy(v.Meta["fixed/identity-day-membership"][4*i:4*i+4], []uint64{uint64(s.SupportID), uint64(s.Day), uint64(s.OpeningSnowKg), uint64(s.PersistentSnowKg)})
	}
	copy(v.Meta["terrain/node-ids"], m.terrainIDs)
	liquid, sensible := v.Values["terrain/liquid"], v.Values["terrain/sensible"]
	for i, s := range state.Core.Runoff {
		cell := m.terrainCell[i]
		if s.Kg < 0 {
			return nextgate.View{}, fmt.Errorf("C-stable mapper: negative actual stock terrain/liquid")
		}
		w, err := model.AddWideJ(liquid[cell], model.WideJ{Low: uint64(s.Kg)})
		if err != nil {
			return nextgate.View{}, err
		}
		liquid[cell] = w
		j, err := model.AddWideJ(sensible[cell], s.SensibleJ)
		if err != nil {
			return nextgate.View{}, err
		}
		sensible[cell] = j
	}
	return v, nil
}

func v3StableSignedWord(value int64) model.WideJ {
	high := int64(0)
	if value < 0 {
		high = -1
	}
	return model.WideJ{High: high, Low: uint64(value)}
}
