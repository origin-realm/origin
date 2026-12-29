package water

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

// Used as an explicit no-current-data proxy: this is the marine mixing
// coefficient, not a reconstructed iceberg speed or LGM ocean current.
const icebergDiffusivityM2S = 1_000

type IcebergWetCell struct {
	CellAreaM2, OpenAreaM2 int64
	BasinID                int
	Active                 bool // single proved exposed ocean support in this state cell
}

type IcebergWetFace struct {
	From, To             int // canonical From < To
	LengthMM, DistanceMM int64
}

type IcebergFaceReceipt struct {
	From, To int
	MassKg   int64       // signed along From → To
	ColdJ    model.WideJ // cold sensible extensive J along the same orientation
}

type icebergEdge struct {
	IcebergWetFace
	couplingM2 int64
	denom      *big.Int
}

type IcebergDrift struct {
	cells []IcebergWetCell
	edges []icebergEdge
	exit  []bool
}

// NewIcebergDrift consumes proved open wet edges only. It cannot infer a new
// wet connection from neighboring masks, a basin label or a target's warmth.
func NewIcebergDrift(cells []IcebergWetCell, faces []IcebergWetFace) (*IcebergDrift, error) {
	d := &IcebergDrift{cells: slices.Clone(cells), exit: make([]bool, len(cells))}
	for _, c := range cells {
		if c.CellAreaM2 <= 0 || c.OpenAreaM2 < 0 || c.OpenAreaM2 > c.CellAreaM2 ||
			(c.Active && (c.OpenAreaM2 == 0 || c.BasinID < 0)) {
			return nil, fmt.Errorf("water: invalid iceberg wet cell")
		}
	}
	faces = slices.Clone(faces)
	slices.SortFunc(faces, func(a, b IcebergWetFace) int {
		if a.From != b.From {
			return cmp.Compare(a.From, b.From)
		}
		return cmp.Compare(a.To, b.To)
	})
	sums := make([]int64, len(cells))
	for i, f := range faces {
		if f.From < 0 || f.From >= f.To || f.To >= len(cells) || f.LengthMM <= 0 || f.DistanceMM <= 0 ||
			(i != 0 && faces[i-1].From == f.From && faces[i-1].To == f.To) {
			return nil, fmt.Errorf("water: invalid or duplicate iceberg wet face")
		}
		a, b := cells[f.From], cells[f.To]
		if !a.Active || !b.Active || a.BasinID != b.BasinID {
			return nil, fmt.Errorf("water: iceberg wet face crosses unproved support or different basins")
		}
		g, _, ok := divideProduct(icebergDiffusivityM2S*uint64(secondsInDay), uint64(f.LengthMM), 0, uint64(f.DistanceMM))
		if !ok || g > math.MaxInt64 {
			return nil, fmt.Errorf("water: iceberg wet face coupling overflows")
		}
		if err := addMass(&sums[f.From], int64(g)); err != nil {
			return nil, err
		}
		if err := addMass(&sums[f.To], int64(g)); err != nil {
			return nil, err
		}
		d.edges = append(d.edges, icebergEdge{IcebergWetFace: f, couplingM2: int64(g),
			denom: new(big.Int).Mul(big.NewInt(a.OpenAreaM2), big.NewInt(b.OpenAreaM2))})
	}
	for i := range d.edges {
		edge := &d.edges[i]
		// Symmetric limit: together the incident couplings cannot remove
		// more than any given source's entire one-step ice inventory.
		raw := edge.couplingM2
		for _, index := range [...]int{edge.From, edge.To} {
			if area := cells[index].OpenAreaM2; sums[index] > area {
				edge.couplingM2 = min(edge.couplingM2, areaShare(raw, area, sums[index]))
			}
		}
		if edge.couplingM2 > 0 {
			d.exit[edge.From], d.exit[edge.To] = true, true
		}
	}
	return d, nil
}

// Step redistributes the opening floating icebergs as an areal tracer on this
// wet graph. Cold content travels with the actual source ice, never with liquid
// or dynamic sea ice; melting and cooling the mixed layer remain separate.
// An isolated iceberg is retained and reported in noWetExitKg, not erased.
func (d *IcebergDrift) Step(before []model.V2IceReservoir) (after []model.V2IceReservoir, receipts []IcebergFaceReceipt, noWetExitKg int64, err error) {
	if len(before) != len(d.cells) {
		return nil, nil, 0, fmt.Errorf("water: iceberg drift state size mismatch")
	}
	after = slices.Clone(before)
	received := make([]IceStock, len(before))
	for i, stock := range before {
		if err := validateIceStock(IceStock(stock), d.cells[i].CellAreaM2); err != nil {
			return nil, nil, 0, err
		}
		if !d.exit[i] {
			if err := addMass(&noWetExitKg, stock.MassKg); err != nil {
				return nil, nil, 0, err
			}
		}
	}
	var massA, massB, concentration big.Int
	for _, f := range d.edges {
		a, b := before[f.From].MassKg, before[f.To].MassKg
		if f.couplingM2 == 0 || (a == 0 && b == 0) {
			continue
		}
		massA.Mul(massA.SetInt64(a), big.NewInt(d.cells[f.To].OpenAreaM2))
		massB.Mul(massB.SetInt64(b), big.NewInt(d.cells[f.From].OpenAreaM2))
		concentration.Sub(&massA, &massB)
		concentration.Mul(&concentration, big.NewInt(f.couplingM2))
		concentration.Quo(&concentration, f.denom)
		if !concentration.IsInt64() {
			return nil, nil, 0, fmt.Errorf("water: iceberg wet face mass exceeds ledger representation")
		}
		transfer := concentration.Int64()
		if transfer == 0 {
			continue
		}
		from, to, kg := f.From, f.To, transfer
		if transfer < 0 {
			from, to, kg = to, from, -transfer
		}
		fromArea, toArea := d.cells[from].CellAreaM2, d.cells[to].CellAreaM2
		left, parcel, err := SplitIceStock(IceStock(after[from]), kg, fromArea)
		if err != nil {
			return nil, nil, 0, err
		}
		after[from] = model.V2IceReservoir(left)
		cold := parcel.Sensible
		if transfer < 0 {
			cold = negate(cold, fromArea)
		}
		receipts = append(receipts, IcebergFaceReceipt{From: f.From, To: f.To, MassKg: transfer, ColdJ: wholeIceEnergy(cold, fromArea)})
		parcel, err = RebaseIceStock(parcel, fromArea, toArea)
		if err != nil {
			return nil, nil, 0, err
		}
		if err := addMass(&received[to].MassKg, parcel.MassKg); err != nil {
			return nil, nil, 0, err
		}
		received[to].Sensible, err = model.AddEnergy(received[to].Sensible, parcel.Sensible, toArea)
		if err != nil {
			return nil, nil, 0, err
		}
	}
	for i, inc := range received {
		if err := addMass(&after[i].MassKg, inc.MassKg); err != nil {
			return nil, nil, 0, err
		}
		after[i].Sensible, err = model.AddEnergy(after[i].Sensible, inc.Sensible, d.cells[i].CellAreaM2)
		if err != nil {
			return nil, nil, 0, err
		}
	}
	return after, receipts, noWetExitKg, nil
}
