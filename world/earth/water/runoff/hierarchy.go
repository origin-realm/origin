package runoff

import (
	"fmt"
	"math/big"
	"slices"
)

type BasinFootprintPoint struct {
	PointID     int
	AreaM2      int64
	ElevationMM int64
}

// IncrementalBasinCapacity uses the original DEM footprint, without filling
// or lowering a point. It counts only the layer between the two water levels:
// a parent footprint may geometrically include its children's footprints, but
// their lower storage layers do not get counted again. One m² × one mm = 1 kg
// of fresh water in this reference-volume approximation.
func IncrementalBasinCapacity(points []BasinFootprintPoint, lowerMM, upperMM int64) (*big.Int, error) {
	if upperMM < lowerMM || len(points) == 0 {
		return nil, fmt.Errorf("runoff: invalid measured basin layer")
	}
	seen := make(map[int]bool, len(points))
	total := new(big.Int)
	for _, p := range points {
		if p.PointID < 0 || p.AreaM2 <= 0 || seen[p.PointID] {
			return nil, fmt.Errorf("runoff: invalid or duplicate basin footprint")
		}
		seen[p.PointID] = true
		layer := new(big.Int).Sub(big.NewInt(upperMM), big.NewInt(max(lowerMM, p.ElevationMM)))
		if layer.Sign() > 0 {
			total.Add(total, layer.Mul(layer, big.NewInt(p.AreaM2)))
		}
	}
	return total, nil
}

// BasinLayer is a certified layer in a depression hierarchy. Children meet
// at this layer's FloorMM, so that loss below the common sill first opens
// capacity in the children, not in a fictitious second copy of the parent.
// A root can be held with unknown spill (CapacityKg nil, Exit nil). An outlet
// must be backed by an independent geometry proof before this stage.
type BasinLayer struct {
	NodeID           int
	FloorMM, SpillMM int64
	CapacityKg       *big.Int
	Children         []int
	Exit             *Receiver // optional marine exterior, only from root
	MayEvaporate     bool
}

type MarineHead struct {
	Receiver
	Known   bool
	LevelMM int64
}

type HeldOverflow struct {
	NodeID int
	Kg     int64 // unsupported marine acceptance; in the same root's stored mass
}

type HierarchyResult struct {
	SpillResult
	Held []HeldOverflow
}

// DepressionHierarchy settles certified volumes, not hydraulic travel time.
// It is a compact n-ary variant of Fill–Spill–Merge: only a parent's
// incremental volume is live once its children have reached the same sill.
// Barnes, Callaghan and Wickert (2021), https://doi.org/10.5194/esurf-9-105-2021
type DepressionHierarchy struct {
	layers    []BasinLayer
	index     map[int]int
	parent    []int
	children  [][]int
	postorder []int
}

func NewDepressionHierarchy(layers []BasinLayer) (*DepressionHierarchy, error) {
	n := len(layers)
	h := &DepressionHierarchy{layers: slices.Clone(layers), index: make(map[int]int, n),
		parent: make([]int, n), children: make([][]int, n)}
	for i := range h.layers {
		b := &h.layers[i]
		if _, exists := h.index[b.NodeID]; b.NodeID < 0 || exists {
			return nil, fmt.Errorf("runoff: invalid or duplicate basin node %d", b.NodeID)
		}
		h.index[b.NodeID], h.parent[i] = i, -1
		if b.CapacityKg != nil {
			if b.CapacityKg.Sign() < 0 || b.SpillMM < b.FloorMM ||
				(b.SpillMM == b.FloorMM && b.CapacityKg.Sign() != 0) {
				return nil, fmt.Errorf("runoff: invalid basin capacity at %d", b.NodeID)
			}
			b.CapacityKg = new(big.Int).Set(b.CapacityKg)
		}
		b.Children = slices.Clone(b.Children)
		slices.Sort(b.Children)
		if b.Exit != nil {
			exit := *b.Exit
			if exit.Kind != MarineReceiver || exit.NodeID < 0 || exit.BasinID < 0 || b.CapacityKg == nil {
				return nil, fmt.Errorf("runoff: invalid or unproved basin exterior at %d", b.NodeID)
			}
			b.Exit = &exit
		}
	}
	remaining := make([]int, n)
	for i, basin := range h.layers {
		for _, id := range basin.Children {
			child, ok := h.index[id]
			if !ok || child == i || h.parent[child] >= 0 {
				return nil, fmt.Errorf("runoff: duplicated or missing depression child %d", id)
			}
			source := h.layers[child]
			if source.CapacityKg == nil || source.SpillMM != basin.FloorMM || source.Exit != nil {
				return nil, fmt.Errorf("runoff: a child lacks a certified common sill or has an independent outlet")
			}
			h.parent[child] = i
			h.children[i] = append(h.children[i], child)
		}
		remaining[i] = len(basin.Children)
		if remaining[i] == 0 {
			h.postorder = append(h.postorder, i)
		}
	}
	for j := 0; j < len(h.postorder); j++ {
		if i := h.parent[h.postorder[j]]; i >= 0 {
			remaining[i]--
			if remaining[i] == 0 {
				h.postorder = append(h.postorder, i)
			}
		}
	}
	if len(h.postorder) != n {
		return nil, fmt.Errorf("runoff: cyclic depression hierarchy")
	}
	return h, nil
}

// Settle charges actual pond evaporation on the opening water first. The
// remaining volumes and accounted input fill children, pass proven sills,
// and merge at their common floor. A marine head can prevent outgoing water,
// never create land inflow; those unaccepted kilograms stay on the land side.
func (h *DepressionHierarchy) Settle(before, localIn []Liquid, evap []EvaporationDemand,
	heads []MarineHead) (HierarchyResult, error) {
	return h.settle(before, localIn, evap, heads, func(int) bool { return true })
}

func (h *DepressionHierarchy) settle(before, localIn []Liquid, evap []EvaporationDemand,
	heads []MarineHead, accept func(int) bool) (HierarchyResult, error) {
	n := len(h.layers)
	if len(before) != n || len(localIn) != n || len(evap) != n {
		return HierarchyResult{}, fmt.Errorf("runoff: inundation input size differs from the certified hierarchy")
	}
	headByReceiver := make(map[Receiver]MarineHead, len(heads))
	seenWet := make(map[int]bool, len(heads))
	for _, head := range heads {
		if head.Kind != MarineReceiver || head.NodeID < 0 || head.BasinID < 0 || seenWet[head.NodeID] {
			return HierarchyResult{}, fmt.Errorf("runoff: invalid or duplicate marine level")
		}
		seenWet[head.NodeID], headByReceiver[head.Receiver] = true, head
	}
	result := HierarchyResult{SpillResult: SpillResult{Storage: make([]Liquid, n)}}
	for i, b := range h.layers {
		if !validLiquid(before[i]) || !validLiquid(localIn[i]) || evap[i].RequestedKg < 0 || evap[i].CoolingGrantJ.High < 0 {
			return HierarchyResult{}, fmt.Errorf("runoff: invalid basin input at %d", b.NodeID)
		}
		left, receipt, err := evaporatePond(SpillPlan{NodeID: b.NodeID, MayEvaporate: b.MayEvaporate}, before[i], evap[i])
		if err != nil {
			return HierarchyResult{}, err
		}
		if receipt.RequestedKg != 0 {
			result.Evaporation = append(result.Evaporation, receipt)
		}
		result.Storage[i], err = addLiquid(left, localIn[i])
		if err != nil {
			return HierarchyResult{}, err
		}
	}
	for _, i := range h.postorder {
		b := h.layers[i]
		if err := h.fillChildren(i, &result.SpillResult); err != nil {
			return HierarchyResult{}, err
		}
		if b.CapacityKg == nil && result.Storage[i].Kg > 0 {
			result.HeldLiquid = append(result.HeldLiquid, HeldLiquid{NodeID: b.NodeID, Kg: result.Storage[i].Kg, Reason: "hierarchy-exterior-unproved"})
		}
		excess := overflowAbove(result.Storage[i].Kg, b.CapacityKg)
		if excess == 0 {
			continue
		}
		if parent := h.parent[i]; parent >= 0 {
			if err := h.moveWithin(i, parent, excess, &result.SpillResult); err != nil {
				return HierarchyResult{}, err
			}
		} else if b.Exit != nil {
			head := headByReceiver[*b.Exit]
			if !head.Known || head.LevelMM >= b.SpillMM || !accept(b.NodeID) {
				result.Held = append(result.Held, HeldOverflow{NodeID: b.NodeID, Kg: excess})
				continue
			}
			left, outgoing, err := splitLiquid(result.Storage[i], excess)
			if err != nil {
				return HierarchyResult{}, err
			}
			result.Storage[i] = left
			result.Transfers = append(result.Transfers, SpillReceipt{FromSurfaceID: b.NodeID, To: *b.Exit, Parcel: outgoing})
		} else {
			result.Held = append(result.Held, HeldOverflow{NodeID: b.NodeID, Kg: excess})
		}
	}
	return result, nil
}

func (h *DepressionHierarchy) fillChildren(source int, result *SpillResult) error {
	if result.Storage[source].Kg == 0 || len(h.children[source]) == 0 {
		return nil
	}
	// Count and fill each lower stratum before the stratum that covers it.
	// Stable child IDs make the choice among equal-height deficits repeatable.
	// A stack for true postorder, including trees deeper than two levels.
	pending := slices.Clone(h.children[source])
	var ordered []int
	for len(pending) != 0 {
		i := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		ordered = append(ordered, i)
		pending = append(pending, h.children[i]...)
	}
	for j := len(ordered) - 1; j >= 0 && result.Storage[source].Kg > 0; j-- {
		destination := ordered[j]
		deficit := new(big.Int).Sub(h.layers[destination].CapacityKg, big.NewInt(result.Storage[destination].Kg))
		if deficit.Sign() <= 0 {
			continue
		}
		amount := result.Storage[source].Kg
		if deficit.IsInt64() {
			amount = min(amount, deficit.Int64())
		}
		if err := h.moveWithin(source, destination, amount, result); err != nil {
			return err
		}
	}
	return nil
}

func (h *DepressionHierarchy) moveWithin(source, destination int, mass int64, result *SpillResult) error {
	left, parcel, err := splitLiquid(result.Storage[source], mass)
	if err != nil {
		return err
	}
	result.Storage[source] = left
	result.Storage[destination], err = addLiquid(result.Storage[destination], parcel)
	if err != nil {
		return err
	}
	result.Transfers = append(result.Transfers, SpillReceipt{
		FromSurfaceID: h.layers[source].NodeID,
		To:            Receiver{Kind: SurfaceReceiver, NodeID: h.layers[destination].NodeID}, Parcel: parcel,
	})
	return nil
}
