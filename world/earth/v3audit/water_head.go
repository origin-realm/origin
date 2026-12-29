package v3audit

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"slices"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type waterHeadPoint struct {
	bedMM      int64
	distanceMM [4]uint64
	neighbor   [4]int32 // audit pin index plus one; zero means no proved face
}

const waterHeadMarine int32 = -1

type waterHeadTransfer struct {
	receiver int32 // zero: none; positive: terrain pin index plus one; -1: certified marine
	kg       int64
}

// Derive faces from the raw terrain coordinates read by the auditor. Neither
// faces nor water levels are taken from the writer's selected transfers.
func bindWaterHead(g runoff.RunoffGraph, rawCount int) ([]waterHeadPoint, error) {
	if g.Rows < 1 || g.Cols < 2 || g.Rows > math.MaxInt32/g.Cols || g.Rows*g.Cols != rawCount ||
		len(g.Nodes) == 0 || len(g.Nodes) >= math.MaxInt32 || len(g.Depressions) != 0 {
		return nil, fmt.Errorf("V3 audit: water-head routing needs singleton pools on the original D4 mesh")
	}
	index := make([]int32, rawCount)
	points := make([]waterHeadPoint, len(g.Nodes))
	// Ground, including fixed grounded ice, is one continuous surface.
	// A shelf top is a separate layer; its cavity is not a land face.
	layer := make([]uint8, len(points))
	for i, n := range g.Nodes {
		if len(n.Members) != 1 {
			return nil, fmt.Errorf("V3 audit: water-head node %d has multiple or missing raw points", n.ID)
		}
		p := n.Members[0]
		if owner, ok := g.PointNode[p.ID]; !ok || owner != n.ID || n.ID != p.ID || n.MeshID != p.ID ||
			n.Surface != p.Surface || p.Row < 0 || p.Row >= g.Rows || p.Col < 0 || p.Col >= g.Cols ||
			p.ID != p.Row*g.Cols+p.Col || index[p.ID] != 0 || p.AreaM2 <= 0 {
			return nil, fmt.Errorf("V3 audit: water-head node %d lost its raw point", n.ID)
		}
		index[p.ID] = int32(i + 1)
		points[i].bedMM = p.ElevationMM
		if n.Exposed && p.ElevationKnown {
			switch p.Surface {
			case runoff.BareLandSurface, runoff.GroundedIceSurface, runoff.LakeSurface:
				layer[i] = 1
			case runoff.ShelfTopSurface:
				layer[i] = 2
			}
		}
		if n.Next != nil && n.Next.Kind == runoff.MarineReceiver {
			adjacent := waterHeadRawFaces(p.Row, p.Col, g.Rows, g.Cols)
			if layer[i] == 0 || n.Exit == nil || n.Exit.FromMeshID != p.ID || n.Exit.ToMeshID < 0 ||
				!slices.Contains(adjacent[:], n.Exit.ToMeshID) || n.Exit.ProvenSegmentMM <= 0 ||
				n.Exit.WetNodeID != n.Next.NodeID || n.Exit.BasinID != n.Next.BasinID ||
				n.CapacityKg == nil || n.CapacityKg.Sign() != 0 {
				return nil, fmt.Errorf("V3 audit: water-head node %d lacks its original certified marine face", n.ID)
			}
		}
	}
	for i, n := range g.Nodes {
		p := n.Members[0]
		for d, raw := range waterHeadRawFaces(p.Row, p.Col, g.Rows, g.Cols) {
			length := p.NeighborDistanceMM[d]
			if p.NeighborDistanceMM == [4]int64{} {
				length = 1 // explicitly unlocated, unit-distance synthetic fixture
			}
			if length < 0 || (raw >= 0 && length == 0) {
				return nil, fmt.Errorf("V3 audit: water-head distance missing at raw point %d", p.ID)
			}
			if raw < 0 || raw == p.ID || index[raw] == 0 || layer[i] == 0 || layer[i] != layer[index[raw]-1] {
				continue
			}
			points[i].neighbor[d], points[i].distanceMM[d] = index[raw], uint64(length)
		}
	}
	return points, nil
}

func waterHeadRawFaces(row, col, rows, cols int) [4]int {
	east, west := (col+1)%cols, (col+cols-1)%cols
	faces := [4]int{row*cols + east, -1, row*cols + west, -1}
	if row != rows-1 {
		faces[1] = (row+1)*cols + col
	}
	if row != 0 {
		faces[3] = (row-1)*cols + col
	}
	return faces
}

func (l cloudTerrainLedger) waterHeadMass(i int) int64 {
	if l.compact != nil {
		return l.compact[i].Kg
	}
	if !l.exact[i].mass.IsInt64() {
		return -1
	}
	return l.exact[i].mass.Int64()
}

// All donor selection and water-level balancing are based on the same frozen
// post-evaporation/intake cut. The caller applies all debits before any credit.
func (a *Auditor) planWaterHeadTransfers(old v3.State, stocks cloudTerrainLedger) ([]waterHeadTransfer, error) {
	n := len(a.waterHead)
	level := make([]waterHeadLevel, n)
	for i, p := range a.waterHead {
		kg := stocks.waterHeadMass(i)
		if kg < 0 {
			return nil, fmt.Errorf("V3 audit: invalid opening water-head mass at raw point %d", a.terrain[i].id)
		}
		level[i] = makeWaterHeadLevel(p.bedMM, kg, a.terrain[i].area)
	}
	plan := make([]waterHeadTransfer, n)
	groups := make([][4]int32, n)
	for i, p := range a.terrain {
		kg := stocks.waterHeadMass(i)
		if kg == 0 {
			continue
		}
		if p.next != nil && p.next.Kind == runoff.MarineReceiver {
			open, err := a.cloudTerrainCoastOpen(p, old)
			if err != nil {
				return nil, err
			}
			if open {
				// If wet settlement rejects this parcel it stays put. Do not
				// choose a different face after discovering the rejection.
				plan[i] = waterHeadTransfer{receiver: waterHeadMarine, kg: kg}
				continue
			}
		}
		to := a.bestWaterHeadFace(i, level, stocks)
		if to == 0 {
			continue
		}
		plan[i].receiver = to
		group := &groups[to-1]
		slot := slices.Index(group[:], int32(0))
		if slot < 0 {
			return nil, fmt.Errorf("V3 audit: more than four distinct D4 donors at raw point %d", a.terrain[to-1].id)
		}
		group[slot] = int32(i + 1)
	}
	for i, group := range groups {
		if group[0] == 0 {
			continue
		}
		var donors [4]waterBalancePool
		count := 0
		for _, from := range group {
			if from == 0 {
				break
			}
			donors[count] = a.waterBalancePool(stocks, int(from)-1)
			count++
		}
		mass := auditWaterBalance(a.waterBalancePool(stocks, i), donors[:count])
		for j := 0; j < count; j++ {
			plan[group[j]-1].kg = mass[j]
		}
	}
	return plan, nil
}

func (a *Auditor) waterBalancePool(stocks cloudTerrainLedger, i int) waterBalancePool {
	return waterBalancePool{a.waterHead[i].bedMM, uint64(a.terrain[i].area), uint64(stocks.waterHeadMass(i))}
}

// The quotient is the exact integral part of z + m/A, and rem/A the
// remaining positive fraction. An out-of-int64 quotient takes the exact
// rational path rather than wrapping a height.
type waterHeadLevel struct {
	mm        int64
	remainder uint64
}

func makeWaterHeadLevel(bedMM, mass, area int64) waterHeadLevel {
	depth := mass / area
	if bedMM > math.MaxInt64-depth {
		return waterHeadLevel{remainder: math.MaxUint64}
	}
	return waterHeadLevel{bedMM + depth, uint64(mass % area)}
}

func (h waterHeadLevel) fits() bool { return h.remainder != math.MaxUint64 }

func (a *Auditor) bestWaterHeadFace(i int, level []waterHeadLevel, stocks cloudTerrainLedger) int32 {
	source := a.waterHead[i]
	var best int32
	var length uint64
	for d, to := range source.neighbor {
		if to == 0 || a.compareWaterHeads(i, int(to)-1, level, stocks) <= 0 {
			continue
		}
		nextLength := source.distanceMM[d]
		if best != 0 {
			if to == best {
				length = min(length, nextLength)
				continue
			}
			cmp := a.compareWaterSlopes(i, int(to)-1, int(best)-1, nextLength, length, level, stocks)
			if cmp < 0 || (cmp == 0 && a.terrain[to-1].id > a.terrain[best-1].id) {
				continue
			}
		}
		best, length = to, nextLength
	}
	return best
}

func (a *Auditor) compareWaterHeads(i, j int, level []waterHeadLevel, stocks cloudTerrainLedger) int {
	x, y := level[i], level[j]
	if !x.fits() || !y.fits() {
		return a.waterBalancePool(stocks, i).level().Cmp(a.waterBalancePool(stocks, j).level())
	}
	if x.mm < y.mm {
		return -1
	}
	if x.mm > y.mm {
		return 1
	}
	return compareHeadRatios(x.remainder, uint64(a.terrain[i].area), y.remainder, uint64(a.terrain[j].area))
}

// A rounded-to-grid positive gap q denotes a strict interval (q-1,q+1).
// Establish the ordering using exact cross-products of disjoint endpoints;
// overlapping intervals alone never decide the route, even at a tie.
func compareGapIntervals(x, xLength, y, yLength uint64) int {
	if x == math.MaxUint64 || y == math.MaxUint64 {
		return 0
	}
	if x > 0 && compareHeadRatios(x-1, xLength, y+1, yLength) >= 0 {
		return 1
	}
	if y > 0 && compareHeadRatios(y-1, yLength, x+1, xLength) >= 0 {
		return -1
	}
	return 0
}

func (a *Auditor) compareWaterSlopes(i, j, k int, jLength, kLength uint64, level []waterHeadLevel, stocks cloudTerrainLedger) int {
	if jLength == kLength {
		return a.compareWaterHeads(k, j, level, stocks)
	}
	x, y, z := level[i], level[j], level[k]
	if x.fits() && y.fits() && z.fits() {
		dy, dz := uint64(x.mm)-uint64(y.mm), uint64(x.mm)-uint64(z.mm)
		if cmp := compareGapIntervals(dy, jLength, dz, kLength); cmp != 0 {
			return cmp
		}
		// Tighten to 2^-16 mm through integer division, not float
		// approximations. The remaining interval still needs a proof.
		if max(dy, dz) < math.MaxUint64>>16 {
			tick := func(v waterHeadLevel, i int) uint64 {
				q, _ := bits.Div64(v.remainder>>48, v.remainder<<16, uint64(a.terrain[i].area))
				return q
			}
			upper := tick(x, i)
			dy = (dy << 16) + upper - tick(y, j)
			dz = (dz << 16) + upper - tick(z, k)
			if cmp := compareGapIntervals(dy, jLength, dz, kLength); cmp != 0 {
				return cmp
			}
		}
	}
	head := a.waterBalancePool(stocks, i).level()
	var left, right, length big.Rat
	left.Sub(head, a.waterBalancePool(stocks, j).level())
	right.Sub(head, a.waterBalancePool(stocks, k).level())
	left.Mul(&left, length.SetInt64(int64(kLength)))
	right.Mul(&right, length.SetInt64(int64(jLength)))
	return left.Cmp(&right)
}

func compareHeadRatios(x, xDen, y, yDen uint64) int {
	xHi, xLo := bits.Mul64(x, yDen)
	yHi, yLo := bits.Mul64(y, xDen)
	if xHi < yHi || (xHi == yHi && xLo < yLo) {
		return -1
	}
	if xHi == yHi && xLo == yLo {
		return 0
	}
	return 1
}
