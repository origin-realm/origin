package wetstep

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water"
)

func simpleDryLimit(support Support, n NodeStock) int64 {
	// At zero freeboard, displaced liquid balances ice plus snow.
	// The 1025/917 model densities are unchanged. Lack of a route to
	// another patch is not lack of buoyancy on this patch.
	supported := support.Class == CertifiedOpen || support.Class == UnknownClosed && support.LocalSnowLoad
	if !supported || n.Column.LiquidKg <= 0 {
		return 0
	}
	return SimpleDryCapacityKg(n.Column.IceKg)
}

// RebalanceSimpleSnow is the mechanical part shared by the actual local
// thermal journal and the wet replay. Neither air nor latent heat is paid.
// Detached material stays one solid pool in the same wet control volume;
// no pore water, salinity, extra optical area, or support from an iceberg.
func RebalanceSimpleSnow(support Support, n NodeStock) (NodeStock, error) {
	return RebalanceSimpleSnowFrom(support, n, n)
}

// RebalanceSimpleSnowFrom keeps one proven footprint for the actually lost
// old cover. The coordinate is the existing nested model area strip, not a
// reconstruction of individual floes. Unknown/disjoint material is kept
// in the same solid pool but cannot authorize heating.
func RebalanceSimpleSnowFrom(support Support, before, n NodeStock) (NodeStock, error) {
	if !validColdStock(n.DetachedSnowKg, n.DetachedSnowSensibleJ) || !validColdStock(n.FloatingSnowKg, n.FloatingSnowSensibleJ) ||
		support.Class == UnderFixedShelf && (n.DetachedSnowKg != 0 || n.FloatingSnowKg != 0) {
		return NodeStock{}, fmt.Errorf("wet step: invalid solid load on flotation support %d", support.Cell)
	}
	shift := n.FloatingSnowKg - simpleDryLimit(support, n)
	if shift <= 0 {
		return n, nil
	}
	if shift > math.MaxInt64-n.DetachedSnowKg {
		return NodeStock{}, fmt.Errorf("wet step: detached snow exceeds physical representation")
	}
	cold, err := model.EnergyFromWideJ(n.FloatingSnowSensibleJ, support.AreaM2)
	if err != nil {
		return NodeStock{}, err
	}
	dry, detached, err := water.SplitIceStock(water.IceStock{MassKg: n.FloatingSnowKg, Sensible: cold}, shift, support.AreaM2)
	if err != nil {
		return NodeStock{}, err
	}
	n.FloatingSnowSensibleJ, err = model.WideJFromEnergy(dry.Sensible, support.AreaM2)
	if err != nil {
		return NodeStock{}, err
	}
	j, err := model.WideJFromEnergy(detached.Sensible, support.AreaM2)
	if err != nil {
		return NodeStock{}, err
	}
	n.DetachedSnowSensibleJ, err = model.AddWideJ(n.DetachedSnowSensibleJ, j)
	if err != nil {
		return NodeStock{}, err
	}
	n.FloatingSnowKg, n.DetachedSnowKg = dry.MassKg, n.DetachedSnowKg+detached.MassKg
	if support.Class == CertifiedOpen && n.Column.LiquidKg > 0 {
		lo, hi := ModeledCoverNumerator900(support, n.Column.IceKg), ModeledCoverNumerator900(support, before.Column.IceKg)
		if hi > lo && (n.DetachedProvedKg == 0 || lo <= n.DetachedPatchHi && hi >= n.DetachedPatchLo) {
			oldDry := min(before.FloatingSnowKg, dry.MassKg+shift)
			proved := min(shift, coverShare(oldDry, hi-lo, hi))
			if proved > 0 {
				if n.DetachedProvedKg == 0 {
					n.DetachedPatchLo, n.DetachedPatchHi = lo, hi
				} else {
					n.DetachedPatchLo, n.DetachedPatchHi = min(lo, n.DetachedPatchLo), max(hi, n.DetachedPatchHi)
				}
				n.DetachedProvedKg += proved
			}
		}
	}
	return n, nil
}

// ModeledCoverNumerator900 is the existing optical sea-ice coverage in
// units of 1/900 m². It is not an independent concentration state.
func ModeledCoverNumerator900(support Support, iceKg int64) int64 {
	return min(support.AreaM2*900, iceKg)
}

func coverShare(value, n, d int64) int64 {
	if value <= 0 || n <= 0 || d <= 0 {
		return 0
	}
	var product big.Int
	return product.Quo(product.Mul(big.NewInt(value), big.NewInt(n)), big.NewInt(d)).Int64()
}

func validDetachedProof(support Support, n NodeStock) bool {
	if n.DetachedProvedKg == 0 {
		return n.DetachedPatchLo == 0 && n.DetachedPatchHi == 0
	}
	return support.Class == CertifiedOpen && n.DetachedProvedKg > 0 && n.DetachedProvedKg <= n.DetachedSnowKg &&
		n.DetachedPatchLo >= 0 && n.DetachedPatchHi > n.DetachedPatchLo && n.DetachedPatchHi <= support.AreaM2*900
}

type SimpleFlotationReceipt struct {
	ProvedKg         int64
	PatchLo, PatchHi int64
	Node             int
	AfterPostingID   string
	DetachedKg       int64
	DetachedColdJ    model.WideJ
}

type SimplePhaseReceipt struct {
	Contact                   SimpleContactGrant
	Node                      int
	SnowMeltKg, IcebergMeltKg int64
	SnowHeatJ, IcebergHeatJ   model.WideJ
}

func simpleRebalance(support Support, node int, id string, before NodeStock, stock *NodeStock, receipts *[]SimpleFlotationReceipt) error {
	paid := *stock
	after, err := RebalanceSimpleSnowFrom(support, before, paid)
	if err != nil {
		return err
	}
	if delta := after.DetachedSnowKg - paid.DetachedSnowKg; delta != 0 {
		j, err := model.WideJFromBig(new(big.Int).Sub(after.DetachedSnowSensibleJ.BigInt(), paid.DetachedSnowSensibleJ.BigInt()))
		if err != nil {
			return err
		}
		*receipts = append(*receipts, SimpleFlotationReceipt{Node: node, AfterPostingID: id, DetachedKg: delta, DetachedColdJ: j, ProvedKg: after.DetachedProvedKg - paid.DetachedProvedKg, PatchLo: after.DetachedPatchLo, PatchHi: after.DetachedPatchHi})
	}
	*stock = after
	return nil
}
