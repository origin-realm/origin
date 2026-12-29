package wetstep

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
)

func bindIcebergDrift(graph *Topology, current []NodeStock) (*water.IcebergDrift, error) {
	nodes := make([]water.IcebergWetCell, len(graph.support))
	for i, n := range graph.support {
		wet := n.Class == CertifiedOpen && (current == nil || current[i].Column.LiquidKg > 0)
		nodes[i] = water.IcebergWetCell{CellAreaM2: n.AreaM2, BasinID: n.SourceBasin, Active: wet}
		if nodes[i].Active {
			nodes[i].OpenAreaM2 = n.AreaM2
		}
	}
	faces := make([]water.IcebergWetFace, 0, len(graph.faces))
	for i, f := range graph.faces {
		if !nodes[f.From].Active || !nodes[f.To].Active {
			if current == nil {
				return nil, fmt.Errorf("wet step: iceberg face %d has no certified open support", i)
			}
			continue
		}
		length, distance := math.Round(f.WetLengthM*1000), math.Round(f.DistanceM*1000)
		if length < 1 || distance < 1 || length >= math.MaxInt64 || distance >= math.MaxInt64 {
			return nil, fmt.Errorf("wet step: unrepresentable iceberg geometry at face %d", i)
		}
		faces = append(faces, water.IcebergWetFace{From: min(f.From, f.To), To: max(f.From, f.To), LengthMM: int64(length), DistanceMM: int64(distance)})
	}
	return water.NewIcebergDrift(nodes, faces)
}

// driftIcebergs runs one native-day redistribution. New calving has not yet
// spent a day on this graph: it adds flotation now, but cannot travel or
// be melted until the next opening cut. The water kernel uses K=1000 m²/s
// as a named areal diffusion proxy, not a reconstruction of real currents.
// Zero liquid closes the endpoint for this step; a seasonal ice mass does
// not by itself tell us the fraction of an individual face open to icebergs.
func acceptedCalving(posts []PostingReceipt) (map[int]NodeStock, error) {
	fresh := make(map[int]NodeStock)
	for _, p := range posts {
		if p.Accepted && p.Kind == CalvedIceberg {
			stock := fresh[p.Node]
			stock.IcebergKg += p.IcebergKg
			j, err := model.AddWideJ(stock.IcebergSensibleJ, p.IcebergSensibleJ)
			if err != nil {
				return nil, err
			}
			stock.IcebergSensibleJ = j
			fresh[p.Node] = stock
		}
	}
	return fresh, nil
}

func (s *Solver) driftIcebergs(nodes []NodeStock, posts []PostingReceipt, seconds int64) ([]water.IcebergFaceReceipt, int64, error) {
	fresh, err := acceptedCalving(posts)
	if err != nil {
		return nil, 0, err
	}
	hasOpeningIce, hasDryWetSupport := false, false
	for i, stock := range nodes {
		hasOpeningIce = hasOpeningIce || stock.IcebergKg > fresh[i].IcebergKg
		hasDryWetSupport = hasDryWetSupport || (s.graph.support[i].Class == CertifiedOpen && stock.Column.LiquidKg == 0)
	}
	if !hasOpeningIce {
		return nil, 0, nil
	}
	if seconds != model.SecondsPerDay {
		return nil, 0, fmt.Errorf("wet step: iceberg drift consumes one native day, not a fractional pressure interval")
	}
	opening := make([]model.V2IceReservoir, len(nodes))
	for i, stock := range nodes {
		recent := fresh[i]
		if stock.IcebergKg == recent.IcebergKg {
			continue
		}
		j := stock.IcebergSensibleJ.BigInt()
		j.Sub(j, recent.IcebergSensibleJ.BigInt())
		olderCold, err := model.WideJFromBig(j)
		if err != nil {
			return nil, 0, err
		}
		sensible, err := model.EnergyFromWideJ(olderCold, s.graph.support[i].AreaM2)
		if err != nil {
			return nil, 0, err
		}
		opening[i] = model.V2IceReservoir{MassKg: stock.IcebergKg - recent.IcebergKg, Sensible: sensible}
	}
	drift := s.icebergDrift
	if hasDryWetSupport {
		var err error
		drift, err = bindIcebergDrift(s.graph, nodes)
		if err != nil {
			return nil, 0, err
		}
	}
	closing, receipts, noExit, err := drift.Step(opening)
	if err != nil {
		return nil, 0, err
	}
	for i, stock := range closing {
		recent := fresh[i]
		if stock.MassKg == 0 && nodes[i].IcebergKg == recent.IcebergKg {
			continue
		}
		if stock.MassKg > math.MaxInt64-recent.IcebergKg {
			return nil, 0, fmt.Errorf("wet step: iceberg mass overflows at node %d", i)
		}
		olderCold, err := model.WideJFromEnergy(stock.Sensible, s.graph.support[i].AreaM2)
		if err != nil {
			return nil, 0, err
		}
		j, err := model.AddWideJ(olderCold, recent.IcebergSensibleJ)
		if err != nil {
			return nil, 0, err
		}
		nodes[i].IcebergKg = stock.MassKg + recent.IcebergKg
		nodes[i].IcebergSensibleJ = j
	}
	return receipts, noExit, nil
}
