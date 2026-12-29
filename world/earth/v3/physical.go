package v3

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type PhysicalConfig struct {
	ObserveJulyExchange  bool // retain paid heat terms only at the four diagnostic cells
	ObservePolarExchange bool // retain paid terms on the two caps, never change the forcing
	Layout               model.Grid
	Radiation            *heat.V2Radiation // Legacy A selection; mutually exclusive with Thermal.
	Thermal              ThermalV3         // Explicit coupled surface/diagnostic implementation.
	Atmosphere           func([]model.Energy, []int64) (model.AirTransfer, error)
	Wet                  *wetstep.Solver
	Topology             *wetstep.Topology
	Terrain              runoff.RunoffBinding
	Ice                  water.IceSupportsV3
}

type sourceKind uint8

const (
	bareSource sourceKind = iota + 1
	iceSource
	wetSource
)

type physicalSite struct {
	id, cell int
	kind     sourceKind
	index    int
	area     int64
}

type terrainPart struct {
	index int
	area  int64
}

type Physical struct {
	config        PhysicalConfig
	recordWet     bool
	thermal       ThermalV3
	wet           []wetstep.Support
	sites         [][]physicalSite
	iceByCell     [][]int
	wetByCell     [][]int
	terrain       []RunoffSite
	origins       map[runoff.RunoffOrigin][]terrainPart
	terrainOrigin []runoff.RunoffOrigin
	terrainIndex  map[int]int
	intake        *runoff.TerrainIntake
	spill         *runoff.SpillEngine
	marineRoutes  []runoff.MarineBinding
	localWetDatum map[int]int64
}

// RecordWetExchange retains the already paid partitions for a private replay.
// Call before stepping; it does not enable additional fluxes or payments.
func (p *Physical) RecordWetExchange() { p.recordWet = true }

// NewPhysical binds only the approved immutable source geometry and existing
// atmospheric/radiative implementation selected by the host. It does not select a new opening,
// pressure prior, orbital profile, diffusion coefficient or cloud process.
func NewPhysical(c PhysicalConfig) (*Physical, error) {
	thermal, err := selectThermalV3(c)
	if err != nil {
		return nil, err
	}
	if c.Atmosphere == nil || c.Wet == nil || c.Topology == nil || len(c.Layout.Cells) != c.Layout.Rows*c.Layout.Cols || len(c.Layout.Cells) == 0 {
		return nil, fmt.Errorf("v3 physical: missing actual atmospheric, surface or wet binding")
	}
	p := &Physical{config: c, thermal: thermal, wet: c.Topology.Nodes(), sites: make([][]physicalSite, len(c.Layout.Cells)),
		iceByCell: make([][]int, len(c.Layout.Cells)), wetByCell: make([][]int, len(c.Layout.Cells)), origins: make(map[runoff.RunoffOrigin][]terrainPart)}
	p.intake, err = runoff.BindTerrainIntake(c.Terrain.Graph, c.Ice.RawSupportID)
	if err != nil {
		return nil, err
	}
	p.spill, err = runoff.NewTerrainSpillEngine(c.Terrain)
	if err != nil {
		return nil, err
	}
	for i, s := range c.Ice.Supports {
		if s.Cell < 0 || s.Cell >= len(p.sites) {
			return nil, fmt.Errorf("v3 physical: ice support has no parent")
		}
		p.iceByCell[s.Cell] = append(p.iceByCell[s.Cell], i)
	}
	for i, s := range p.wet {
		if s.Cell < 0 || s.Cell >= len(p.sites) {
			return nil, fmt.Errorf("v3 physical: wet support has no parent")
		}
		p.wetByCell[s.Cell] = append(p.wetByCell[s.Cell], i)
	}
	nextSite := 0
	for cell, c := range c.Layout.Cells {
		if !c.JointKnown {
			return nil, fmt.Errorf("v3 physical: source-resolved joint geometry is required")
		}
		if c.BareLandAreaM2() > 0 {
			p.sites[cell] = append(p.sites[cell], physicalSite{id: nextSite, cell: cell, kind: bareSource, index: cell, area: c.BareLandAreaM2()})
			nextSite++
		}
		for _, i := range p.iceByCell[cell] {
			s := p.config.Ice.Supports[i]
			p.sites[cell] = append(p.sites[cell], physicalSite{id: nextSite, cell: cell, kind: iceSource, index: i, area: s.AreaM2})
			nextSite++
		}
		for _, i := range p.wetByCell[cell] {
			s := p.wet[i]
			if s.Class == wetstep.UnderFixedShelf {
				continue
			}
			p.sites[cell] = append(p.sites[cell], physicalSite{id: nextSite, cell: cell, kind: wetSource, index: i, area: s.AreaM2})
			nextSite++
		}
		var area int64
		for _, s := range p.sites[cell] {
			area += s.area
		}
		if area != c.AreaM2 {
			return nil, fmt.Errorf("v3 physical: exposed sites do not exactly cover parent %d", cell)
		}
	}
	p.terrainIndex = make(map[int]int, len(c.Terrain.Graph.Nodes))
	p.terrain = make([]RunoffSite, len(c.Terrain.Graph.Nodes))
	p.terrainOrigin = make([]runoff.RunoffOrigin, len(p.terrain))
	for i, node := range c.Terrain.Graph.Nodes {
		if len(node.Members) == 0 {
			return nil, fmt.Errorf("v3 physical: empty terrain support")
		}
		var first *runoff.RunoffOrigin
		for _, point := range node.Members {
			iceID := -1
			if point.Surface == runoff.GroundedIceSurface || point.Surface == runoff.ShelfTopSurface {
				if point.ID < 0 || point.ID >= len(c.Ice.RawSupportID) {
					return nil, fmt.Errorf("v3 physical: terrain source is outside fixed-ice support table")
				}
				iceID = int(c.Ice.RawSupportID[point.ID])
			}
			origin := runoff.RunoffOrigin{CellID: point.CellID, Surface: point.Surface, IceSupportID: iceID}
			if first != nil && *first != origin {
				return nil, fmt.Errorf("v3-A: one terrain heat account cannot silently pool different source supports")
			}
			first = &origin
			parts := p.origins[origin]
			if len(parts) > 0 && parts[len(parts)-1].index == i {
				parts[len(parts)-1].area += point.AreaM2
			} else {
				parts = append(parts, terrainPart{index: i, area: point.AreaM2})
			}
			p.origins[origin] = parts
		}
		p.terrainIndex[node.ID] = i
		p.terrain[i] = RunoffSite{SurfaceID: node.ID, Cell: first.CellID}
		p.terrainOrigin[i] = *first
	}
	// Pin just the actual outlets. Intake, service and per-cell tables
	// already own the data needed for every other operation; retaining
	// the full point/edge tree here kept millions of objects alive.
	p.marineRoutes = c.Terrain.MarineBindings()
	for _, route := range p.marineRoutes {
		if !route.LocalRunoffOnly {
			continue
		}
		node := route.To.NodeID
		if route.ShelfDrain || node < 0 || node >= len(p.wet) || p.wet[node].Class != wetstep.UnknownClosed ||
			p.wet[node].SourceBasin != route.To.BasinID || route.InitialHeadMM >= route.SillMM {
			return nil, fmt.Errorf("v3 physical: invalid local runoff outlet for source %d", route.FromSurfaceID)
		}
		if p.localWetDatum == nil {
			p.localWetDatum = make(map[int]int64)
		}
		if previous, exists := p.localWetDatum[node]; exists && previous != route.InitialHeadMM {
			return nil, fmt.Errorf("v3 physical: conflicting local runoff head datums at wet node %d", node)
		}
		p.localWetDatum[node] = route.InitialHeadMM
	}
	p.config.Terrain.Graph = runoff.RunoffGraph{}
	return p, nil
}

// Operators captures the actual opening marine head for the terrain proposal.
// It never uses the post-pressure read projection to create a marine stock.
func (p *Physical) Operators(cut string, opening State, audit func(model.Grid, State, State, []model.Forcing, []model.V2Drivers, Trace) (model.Budget, error)) (Operators, error) {
	if p == nil || cut == "" || opening.RunoffSHA256 != p.config.Terrain.SourceSHA256 || opening.IceSupportsSHA256 != p.config.Ice.SourceSHA256 {
		return Operators{}, fmt.Errorf("v3 physical: opening is not bound to these immutable source assets")
	}
	if _, err := p.config.Wet.QuoteSources(cloneWet(opening.Wet), nil); err != nil {
		return Operators{}, fmt.Errorf("v3 physical: bound wet opening validation: %w", err)
	}
	heads, err := p.marineHeads(opening.Wet)
	if err != nil {
		return Operators{}, err
	}
	offer := func(cut string, before, in []runoff.Liquid, evap []runoff.EvaporationDemand) (*runoff.MarineOffer, error) {
		return p.spill.OfferMarine(cut, before, in, evap, p.marineRoutes, heads)
	}
	return Operators{OpeningCut: cut, Wet: p.config.Wet, WetSupports: slices.Clone(p.wet), RunoffSites: slices.Clone(p.terrain), IceSupports: slices.Clone(p.config.Ice.Supports),
		Prepare: func(g model.Grid, s State, f []model.Forcing, d []model.V2Drivers, r []water.WaterV3Requests) (Prepared, error) {
			return p.prepare(cut, offer, g, s, f, d, r)
		},
		openingPrepare: func(g model.Grid, s State, f []model.Forcing, d []model.V2Drivers, r []water.WaterV3Requests, paid *[]runoff.EvaporationReceipt) (Prepared, error) {
			return p.prepareRunoff(func(before []runoff.Liquid, evap []runoff.EvaporationDemand) ([]runoff.EvaporationReceipt, error) {
				return p.spill.QuoteOpeningEvaporation(cut, before, evap, p.marineRoutes, heads)
			}, g, s, f, d, r, paid)
		},
		Air: p.config.Atmosphere, PlanAfterAir: func(g model.Grid, s State, e Prepared, a model.AirTransfer, f []model.Forcing, d []model.V2Drivers) (Planned, error) {
			return p.plan(cut, g, s, e, a, f, d)
		},
		OfferRunoff: offer, FinalizeDry: p.finalize, Audit: audit}, nil
}

func (p *Physical) marineHeads(state wetstep.State) ([]runoff.MarineHead, error) {
	if len(state.Nodes) != len(p.wet) {
		return nil, fmt.Errorf("v3 physical: opening wet state is incomplete")
	}
	fivePoolHead := p.config.Terrain.WaterSurfaceHead || p.config.Terrain.Drainage != nil
	var out []runoff.MarineHead
	for i, s := range p.wet {
		datum, local := p.localWetDatum[i]
		if s.Class != wetstep.CertifiedOpen && !local {
			continue
		}
		n := state.Nodes[i]
		load := new(big.Int).SetInt64(n.Column.LiquidKg)
		for _, kg := range []int64{n.Column.IceKg, n.FloatingSnowKg, n.IcebergKg} {
			load.Add(load, big.NewInt(kg))
		}
		if fivePoolHead {
			// Match the stable terrain audit on every static-table outlet.
			// Older fixed D4 recipes retain their four-pool convention.
			load.Add(load, big.NewInt(n.DetachedSnowKg))
		}
		load.Sub(load, new(big.Int).Mul(big.NewInt(s.AreaM2), big.NewInt(wetstep.OpeningKgM2)))
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(load, big.NewInt(s.AreaM2), r)
		if r.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		}
		// For a local intake the 50 m model reference load is not a surveyed
		// elevation. Its difference shifts the explicitly bound D0 head.
		if local {
			q.Add(q, big.NewInt(datum))
		}
		if !q.IsInt64() {
			return nil, fmt.Errorf("v3 physical: marine head exceeds integer datum range")
		}
		out = append(out, runoff.MarineHead{Receiver: runoff.Receiver{Kind: runoff.MarineReceiver, NodeID: i, BasinID: s.SourceBasin}, Known: true, LevelMM: q.Int64()})
	}
	return out, nil
}

func (p *Physical) partition(cell int, request model.WaterV2Demand) ([]water.WaterV3SiteDemand, error) {
	areas := make([]water.WaterV3SiteArea, len(p.sites[cell]))
	for i, s := range p.sites[cell] {
		areas[i] = water.WaterV3SiteArea{SiteID: s.id, AreaM2: s.area}
	}
	return water.PartitionDemandV3(request, p.config.Layout.Cells[cell].AreaM2, areas)
}

func wideEnergy(e model.Energy, area int64) (model.WideJ, error) {
	return model.WideJFromEnergy(e, area)
}
func addWhole(e model.Energy, j model.WideJ, area int64) (model.Energy, error) {
	x, err := model.EnergyFromWideJ(j, area)
	if err != nil {
		return model.Energy{}, err
	}
	return model.AddEnergy(e, x, area)
}
func subtractWhole(e model.Energy, j model.WideJ, area int64) (model.Energy, error) {
	x, err := model.NegateWideJ(j)
	if err != nil {
		return model.Energy{}, err
	}
	return addWhole(e, x, area)
}
func addWide(a, b model.WideJ) (model.WideJ, error) { return model.AddWideJ(a, b) }
func phaseHeat(kg, cost int64) (model.WideJ, error) {
	return model.WideJFromBig(new(big.Int).Mul(big.NewInt(kg), big.NewInt(cost)))
}
func shareWide(all model.WideJ, through, before, total int64) (model.WideJ, error) {
	if total <= 0 || before < 0 || through < before || through > total {
		return model.WideJ{}, fmt.Errorf("v3 physical: invalid shared heat support")
	}
	x := all.BigInt()
	a := new(big.Int).Mul(new(big.Int).Set(x), big.NewInt(through))
	a.Quo(a, big.NewInt(total))
	b := new(big.Int).Mul(x, big.NewInt(before))
	b.Quo(b, big.NewInt(total))
	return model.WideJFromBig(a.Sub(a, b))
}
func shareMass(kg, through, before, total int64) (int64, error) {
	if kg < 0 || total <= 0 || before < 0 || through < before || through > total {
		return 0, fmt.Errorf("v3 physical: invalid source mass partition")
	}
	a := new(big.Int).Mul(big.NewInt(kg), big.NewInt(through))
	a.Quo(a, big.NewInt(total))
	b := new(big.Int).Mul(big.NewInt(kg), big.NewInt(before))
	b.Quo(b, big.NewInt(total))
	a.Sub(a, b)
	if !a.IsInt64() {
		return 0, fmt.Errorf("v3 physical: mass share is out of range")
	}
	return a.Int64(), nil
}
