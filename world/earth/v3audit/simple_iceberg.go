package v3audit

import (
	"fmt"
	"math"
	"math/big"
	"sort"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
)

type simpleBergEdge struct {
	from, to         int
	raw, coefficient int64
}

// Build only from the bound actual wet faces, never same-basin labels or
// inferred adjacency. Exact coupling floors are independent of the producer.
func (a *WetAuditor) simpleBergEdges(stocks []simpleStock) ([]simpleBergEdge, []bool, error) {
	edges := make([]simpleBergEdge, 0, len(a.faces))
	sums := make([]big.Int, len(stocks))
	exit := make([]bool, len(stocks))
	active := func(i int) bool {
		return a.nodes[i].Class == wetstep.CertifiedOpen && stocks[i].core.mass[liquidPool].Sign() > 0
	}
	for _, f := range a.faces {
		if !active(f.From) || !active(f.To) {
			continue
		}
		if a.nodes[f.From].SourceBasin != a.nodes[f.To].SourceBasin {
			return nil, nil, fmt.Errorf("V3 simple audit: iceberg edge crosses unknown basin")
		}
		length, distance := math.Round(f.WetLengthM*1000), math.Round(f.DistanceM*1000)
		if length < 1 || distance < 1 || length >= math.MaxInt64 || distance >= math.MaxInt64 {
			return nil, nil, fmt.Errorf("V3 simple audit: iceberg face geometry not representable")
		}
		raw := new(big.Int).Quo(multiply(1000*86400, int64(length)), number(int64(distance)))
		if !raw.IsInt64() {
			return nil, nil, fmt.Errorf("V3 simple audit: iceberg raw coupling overflows")
		}
		from, to := min(f.From, f.To), max(f.From, f.To)
		edges = append(edges, simpleBergEdge{from: from, to: to, raw: raw.Int64()})
		sums[from].Add(&sums[from], raw)
		sums[to].Add(&sums[to], raw)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].from != edges[j].from {
			return edges[i].from < edges[j].from
		}
		return edges[i].to < edges[j].to
	})
	for i := range edges {
		e := &edges[i]
		if i > 0 && e.from == edges[i-1].from && e.to == edges[i-1].to {
			return nil, nil, fmt.Errorf("V3 simple audit: duplicate physical iceberg edge")
		}
		e.coefficient = e.raw
		for _, n := range []int{e.from, e.to} {
			if !sums[n].IsInt64() {
				return nil, nil, fmt.Errorf("V3 simple audit: iceberg incident raw coupling overflows")
			}
			if sums[n].Cmp(number(a.nodes[n].AreaM2)) > 0 {
				scaled := new(big.Int).Quo(multiply(e.raw, a.nodes[n].AreaM2), &sums[n])
				e.coefficient = min(e.coefficient, scaled.Int64())
			}
		}
		if e.coefficient > 0 {
			exit[e.from], exit[e.to] = true, true
		}
	}
	return edges, exit, nil
}

func (a *WetAuditor) applySimpleIcebergs(stocks []simpleStock, posts []wetstep.PostingReceipt, actual []water.IcebergFaceReceipt, noExit int64) error {
	fresh, err := simpleFresh(posts, len(stocks))
	if err != nil {
		return err
	}
	opening, remaining, received := make([]simpleParcel, len(stocks)), make([]simpleParcel, len(stocks)), make([]simpleParcel, len(stocks))
	hasOld := false
	for i := range stocks {
		mass := stocks[i].core.mass[icebergPool].Int64() - fresh[i].mass
		if mass < 0 {
			return fmt.Errorf("V3 simple audit: same-day fresh iceberg already spent")
		}
		opening[i].mass, remaining[i].mass = mass, mass
		opening[i].cold.Sub(&stocks[i].core.heat[icebergPool], &fresh[i].cold)
		remaining[i].cold.Set(&opening[i].cold)
		if mass > 0 {
			hasOld = true
		}
		if mass == 0 && opening[i].cold.Sign() != 0 {
			return fmt.Errorf("V3 simple audit: old iceberg empty but retains cold")
		}
	}
	if !hasOld {
		if len(actual) != 0 || noExit != 0 {
			return fmt.Errorf("V3 simple audit: new calving drifted on arrival day")
		}
		return nil
	}
	edges, exit, err := a.simpleBergEdges(stocks)
	if err != nil {
		return err
	}
	wantNoExit := new(big.Int)
	for i := range stocks {
		if !exit[i] {
			wantNoExit.Add(wantNoExit, number(opening[i].mass))
		}
	}
	if !wantNoExit.IsInt64() || noExit != wantNoExit.Int64() {
		return fmt.Errorf("V3 simple audit: retained no-wet-exit old iceberg kg differs")
	}
	at := 0
	for _, e := range edges {
		if e.coefficient == 0 {
			continue
		}
		numerator := difference(multiply(opening[e.from].mass, a.nodes[e.to].AreaM2), multiply(opening[e.to].mass, a.nodes[e.from].AreaM2))
		numerator.Mul(numerator, number(e.coefficient))
		numerator.Quo(numerator, multiply(a.nodes[e.from].AreaM2, a.nodes[e.to].AreaM2))
		if !numerator.IsInt64() {
			return fmt.Errorf("V3 simple audit: iceberg transfer not representable")
		}
		transfer := numerator.Int64()
		if transfer == 0 {
			continue
		}
		from, to, kg := e.from, e.to, transfer
		if transfer < 0 {
			if transfer == math.MinInt64 {
				return fmt.Errorf("V3 simple audit: iceberg transfer magnitude overflow")
			}
			from, to, kg = to, from, -transfer
		}
		if kg > remaining[from].mass {
			return fmt.Errorf("V3 simple audit: outgoing old iceberg exceeds actual source; no same-day multihop credit")
		}
		cold := simpleShare(&remaining[from].cold, kg, remaining[from].mass)
		remaining[from].mass -= kg
		remaining[from].cold.Sub(&remaining[from].cold, cold)
		if kg > math.MaxInt64-received[to].mass {
			return fmt.Errorf("V3 simple audit: iceberg receiver mass overflows")
		}
		received[to].mass += kg
		received[to].cold.Add(&received[to].cold, cold)
		signed := new(big.Int).Set(cold)
		if transfer < 0 {
			signed.Neg(signed)
		}
		j, err := simpleWide(signed)
		if err != nil {
			return err
		}
		want := water.IcebergFaceReceipt{From: e.from, To: e.to, MassKg: transfer, ColdJ: j}
		if at >= len(actual) || actual[at] != want {
			return fmt.Errorf("V3 simple audit: old iceberg face %d->%d changed exact kg/cold/orientation; want %+v", e.from, e.to, want)
		}
		at++
	}
	if at != len(actual) {
		return fmt.Errorf("V3 simple audit: extra/unknown iceberg face")
	}
	for i := range stocks {
		mass := sum(number(remaining[i].mass), number(received[i].mass), number(fresh[i].mass))
		if !mass.IsInt64() {
			return fmt.Errorf("V3 simple audit: final iceberg mass overflows")
		}
		stocks[i].core.mass[icebergPool].Set(mass)
		stocks[i].core.heat[icebergPool].Set(sum(&remaining[i].cold, &received[i].cold, &fresh[i].cold))
		if err := validateSimple(a.nodes[i], &stocks[i]); err != nil {
			return fmt.Errorf("V3 simple audit post-iceberg node %d: %w", i, err)
		}
	}
	return nil
}
