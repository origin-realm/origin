package dyn

import (
	"errors"
	"fmt"
	"math"
	"math/big"
)

// PressureRemap is an immutable mapping between two layerings of a pressure
// column. Construct one with NewPressureRemap, then reuse it for any number of
// columns or independent inventories that share those interfaces. It is safe
// for concurrent use.
type PressureRemap struct {
	sourceLayers     int
	sourceDescending bool
	targetDescending bool
	cuts             []pressureRemapCut
}

type pressureRemapCut struct {
	sourceLayer int      // Number of fully included source layers at the cut.
	fraction    *big.Rat // Fraction of the next layer included; nil at a source boundary.
}

// NewPressureRemap plans a conservative whole-kilogram inventory conversion.
// Each slice contains absolute pressure interfaces in Pa (not layer centers or
// thicknesses), with one more entry than layers. Each may independently increase
// from top to bottom or decrease from bottom to top. Pressures must be finite,
// nonnegative, and strictly monotone. Zero is allowed at the top.
//
// The top and bottom pressures must match exactly between the two layerings:
// there is no clipping, extrapolation, or change of domain. Interface values
// are used as the exact values represented by the supplied float64s. The plan
// does not retain or modify either input slice. For a ground-up moist column,
// take the bottom pressure of the first layer followed by the top pressure
// of each layer; do not pass the layer-center pressures.
func NewPressureRemap(sourceInterfacesPa, targetInterfacesPa []float64) (*PressureRemap, error) {
	sourceDescending, err := pressureRemapOrder("source", sourceInterfacesPa)
	if err != nil {
		return nil, err
	}
	targetDescending, err := pressureRemapOrder("target", targetInterfacesPa)
	if err != nil {
		return nil, err
	}

	sourceLayers := len(sourceInterfacesPa) - 1
	targetLayers := len(targetInterfacesPa) - 1
	sourceAt := func(i int) float64 {
		return sourceInterfacesPa[pressureRemapIndex(i, len(sourceInterfacesPa), sourceDescending)]
	}
	targetAt := func(i int) float64 {
		return targetInterfacesPa[pressureRemapIndex(i, len(targetInterfacesPa), targetDescending)]
	}
	if sourceAt(0) != targetAt(0) || sourceAt(sourceLayers) != targetAt(targetLayers) {
		return nil, errors.New("source and target pressure interfaces must have the same top and bottom pressures")
	}

	cuts := make([]pressureRemapCut, targetLayers)
	sourceLayer := 0
	layerTop, layerBottom := sourceAt(0), sourceAt(1)
	for targetLayer := range cuts {
		cutPa := targetAt(targetLayer + 1)
		for sourceLayer < sourceLayers && cutPa >= layerBottom {
			sourceLayer++
			layerTop = layerBottom
			if sourceLayer < sourceLayers {
				layerBottom = sourceAt(sourceLayer + 1)
			}
		}

		cut := &cuts[targetLayer]
		cut.sourceLayer = sourceLayer
		if cutPa != layerTop {
			top := new(big.Rat).SetFloat64(layerTop)
			bottom := new(big.Rat).SetFloat64(layerBottom)
			offset := new(big.Rat).SetFloat64(cutPa)
			offset.Sub(offset, top)
			span := bottom.Sub(bottom, top)
			cut.fraction = offset.Quo(offset, span)
		}
	}

	return &PressureRemap{
		sourceLayers:     sourceLayers,
		sourceDescending: sourceDescending,
		targetDescending: targetDescending,
		cuts:             cuts,
	}, nil
}

// RemapKG converts one inventory, such as dry mass, vapor, or a tracer. Supply
// one nonnegative kilogram count per source layer, in the order of the source
// interfaces. The returned slice is newly allocated in target layer order. On
// error the result is nil and neither the input nor the plan is changed.
//
// The inventory is assumed uniform per unit pressure within each source layer.
// At each target interface, the exact cumulative kilograms from the low-pressure
// end are rounded to the nearest whole kilogram (ties toward the larger
// cumulative value). Adjacent rounded values give the target inventories. This
// preserves the exact total, with at most 0.5 kg error per cumulative cut and
// 1 kg per target layer relative to the unrounded conversion. The total may
// exceed int64, but an individual output that exceeds int64 is an error.
//
// Do not remap mutually exclusive components separately if they must add up
// in every target layer. For example, rebinning [1, 4] Pa to [1, 2, 3, 4] Pa
// gives [1, 0, 1] kg from 2 kg, but each 1 kg remaps to [0, 1, 0] kg alone.
// Use RemapPartsKG: for two 1 kg components in that order it gives [1, 0, 0]
// and [0, 0, 1] kg, which sum to [1, 0, 1] kg.
//
// This is only a conversion of whole inventories. It does not carry fractional
// transport payments, resume a TransportSession or a moist column restart, or
// change the geometry of a dynamics core. Use the original inventory if
// converting to several layerings independently; remapping a remapped inventory
// applies the within-layer assumption and rounding again.
func (r *PressureRemap) RemapKG(source []int64) ([]int64, error) {
	if r == nil || r.sourceLayers == 0 {
		return nil, errors.New("pressure remap plan is not initialized")
	}
	if len(source) != r.sourceLayers {
		return nil, fmt.Errorf("source inventory has %d layers, want %d", len(source), r.sourceLayers)
	}
	for i, kg := range source {
		if kg < 0 {
			return nil, fmt.Errorf("source inventory layer %d must be nonnegative", i)
		}
	}

	target := make([]int64, len(r.cuts))
	sourceLayer := 0
	var prefix, previousCut, roundedCut, integerKG, targetKG big.Int
	var rounder pressureRemapRounder
	for targetLayer, cut := range r.cuts {
		// Keep only the running total at source boundaries, in wide integers.
		for sourceLayer < cut.sourceLayer {
			index := pressureRemapIndex(sourceLayer, r.sourceLayers, r.sourceDescending)
			prefix.Add(&prefix, integerKG.SetInt64(source[index]))
			sourceLayer++
		}
		roundedCut.Set(&prefix)
		if fraction := cut.fraction; fraction != nil {
			index := pressureRemapIndex(sourceLayer, r.sourceLayers, r.sourceDescending)
			kg := rounder.scale(source[index], fraction.Num(), fraction.Denom())
			roundedCut.Add(&roundedCut, integerKG.SetInt64(kg))
		}

		targetIndex := pressureRemapIndex(targetLayer, len(target), r.targetDescending)
		targetKG.Sub(&roundedCut, &previousCut)
		if !targetKG.IsInt64() {
			return nil, fmt.Errorf("target inventory layer %d exceeds int64 kilograms", targetIndex)
		}
		target[targetIndex] = targetKG.Int64()
		previousCut.Set(&roundedCut)
	}
	return target, nil
}

type pressureRemapRounder struct {
	product, quotient, remainder big.Int
}

// scale multiplies kg by a ratio in [0, 1] and rounds to nearest, with half
// ties up. The multiplication and division are exact even for wide ratios.
func (round *pressureRemapRounder) scale(kg int64, numerator, denominator *big.Int) int64 {
	round.product.SetInt64(kg)
	round.product.Mul(&round.product, numerator)
	round.quotient.QuoRem(&round.product, denominator, &round.remainder)
	if round.remainder.Lsh(&round.remainder, 1).Cmp(denominator) >= 0 {
		round.quotient.Add(&round.quotient, big.NewInt(1))
	}
	return round.quotient.Int64()
}

func pressureRemapOrder(name string, interfaces []float64) (bool, error) {
	if len(interfaces) < 2 {
		return false, fmt.Errorf("%s pressure interfaces must contain at least two entries", name)
	}
	descending := interfaces[0] > interfaces[1]
	for i, pressure := range interfaces {
		if !(pressure >= 0) || math.IsInf(pressure, 0) {
			return false, fmt.Errorf("%s pressure interface %d must be finite and nonnegative", name, i)
		}
		if i > 0 {
			previous := interfaces[i-1]
			if previous == pressure || (previous > pressure) != descending {
				return false, fmt.Errorf("%s pressure interfaces must be strictly monotone at index %d", name, i)
			}
		}
	}
	return descending, nil
}

func pressureRemapIndex(layer, count int, descending bool) int {
	if descending {
		return count - 1 - layer
	}
	return layer
}
