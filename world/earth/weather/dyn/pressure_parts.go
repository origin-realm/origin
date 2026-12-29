package dyn

import (
	"errors"
	"fmt"
	"math/big"
)

// RemapPartsKG jointly converts mutually exclusive components of a whole-kg
// inventory. Supply at least one component, with one nonnegative count per source
// layer in source interface order. All-zero layers are valid. The returned total
// and each component are independent new slices in target interface order, with
// components in input order. The method does not modify the input, and the
// caller is responsible for supplying disjoint stocks. On error both output
// slices are nil.
//
// For every target layer, the components sum exactly to the result of applying
// RemapKG to the source totals, and each component keeps its exact column total.
// A source or target layer total must fit in int64; a column total may exceed it.
//
// At each target cut, the plan first rounds the cumulative total as RemapKG
// would. Within the source layer containing the cut, it divides that layer's
// whole-kg quota among components in input order. Each component receives its
// share of the remaining quota in proportion to its share of remaining source
// stock, rounded to nearest with half ties up. The last receives the balance;
// an empty remainder assigns zero. Differences between successive allocations
// give the target inventories. Component order can change this split, even
// without half ties. RemapKG's rounding error bounds apply to the total, not
// the individual components; this is not an independent remap of each component.
func (r *PressureRemap) RemapPartsKG(parts [][]int64) (total []int64, mapped [][]int64, err error) {
	if r == nil || r.sourceLayers == 0 {
		return nil, nil, errors.New("pressure remap plan is not initialized")
	}
	if len(parts) == 0 {
		return nil, nil, errors.New("pressure remap requires at least one inventory component")
	}

	sourceTotal := make([]int64, r.sourceLayers)
	const maxKG = 1<<63 - 1
	for component, stock := range parts {
		if len(stock) != r.sourceLayers {
			return nil, nil, fmt.Errorf("inventory component %d has %d layers, want %d", component, len(stock), r.sourceLayers)
		}
		for layer, kg := range stock {
			if kg < 0 {
				return nil, nil, fmt.Errorf("inventory component %d layer %d must be nonnegative", component, layer)
			}
			if kg > maxKG-sourceTotal[layer] {
				return nil, nil, fmt.Errorf("source inventory layer %d total exceeds int64 kilograms", layer)
			}
			sourceTotal[layer] += kg
		}
	}
	total, err = r.RemapKG(sourceTotal)
	if err != nil {
		return nil, nil, err
	}

	mapped = make([][]int64, len(parts))
	for component := range mapped {
		mapped[component] = make([]int64, len(total))
	}

	// Track only the shares previously allocated within the current source
	// layer. At each split, adding one kg to the incoming quota adds one kg
	// either to the share or to the quota left, so allocations are monotone.
	// The checked total bounds each nonnegative target-layer sum.
	included := make([]int64, len(parts))
	sourceLayer := 0
	var rounder pressureRemapRounder
	var partWeight, remainingWeight big.Int
	for targetLayer, cut := range r.cuts {
		targetIndex := pressureRemapIndex(targetLayer, len(total), r.targetDescending)
		for sourceLayer < cut.sourceLayer {
			sourceIndex := pressureRemapIndex(sourceLayer, r.sourceLayers, r.sourceDescending)
			for component, stock := range parts {
				mapped[component][targetIndex] += stock[sourceIndex] - included[component]
				included[component] = 0
			}
			sourceLayer++
		}

		if cut.fraction == nil {
			continue
		}
		sourceIndex := pressureRemapIndex(sourceLayer, r.sourceLayers, r.sourceDescending)
		remainingStock := sourceTotal[sourceIndex]
		remainingQuota := rounder.scale(remainingStock, cut.fraction.Num(), cut.fraction.Denom())
		for component, stock := range parts {
			part := stock[sourceIndex]
			share := remainingQuota
			if remainingStock > 0 && component < len(parts)-1 {
				share = rounder.scale(remainingQuota, partWeight.SetInt64(part), remainingWeight.SetInt64(remainingStock))
			}
			mapped[component][targetIndex] += share - included[component]
			included[component] = share
			remainingQuota -= share
			remainingStock -= part
		}
	}
	return total, mapped, nil
}
