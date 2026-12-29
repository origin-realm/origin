package dyn

import (
	"fmt"
	"math"
)

// SigmaGrid describes a pure sigma column geometry on the transport grid.
// SurfacePa is already aligned to that grid: longitude varies fastest, then
// latitude from south to north. SurfacePa and TopPa are absolute pressures in
// Pa, not hPa. TopPa is fixed across columns, finite, and nonnegative. Each
// finite surface pressure must exceed it.
//
// SigmaInterfaces is the shared, dimensionless list of layer interfaces from
// bottom to top. It must decrease strictly from 1 at the surface to 0 at the
// top, with one more entry than there are layers. Do not pass layer centers
// or hybrid A/B coefficients.
type SigmaGrid struct {
	NX, NY          int
	SurfacePa       []float64
	TopPa           float64
	SigmaInterfaces []float64
}

// SigmaLayerPa returns initial cell pressure thicknesses (Pa) for
// TransportRequest.ActualLayerPa. Each layer receives its fraction of the
// column pressure span: (sigma[k] - sigma[k+1]) * (surfacePa - topPa).
// Thus the top stays fixed and the internal interfaces follow the surface
// pressure. The result is longitude-fastest, then south to north, then bottom
// to top. It is newly allocated; on error there is no result.
//
// Supply TransportRequest.LayerPa separately, with the same number of layers.
// For a sigma reference profile, use this function on a 1×1 grid with your
// chosen reference surface pressure, the same top pressure, and the same
// interfaces. RowAreaM2 controls how thickness becomes mass in SettleTransport.
//
// This function does not infer pressure from height, convert units, verify
// spatial alignment, compute fluxes, or change the dynamical core's geometry.
func SigmaLayerPa(grid SigmaGrid) ([]float64, error) {
	interfaces := grid.SigmaInterfaces
	layers := len(interfaces) - 1
	if grid.NX < 1 || grid.NY < 1 || layers < 1 || grid.NX > TransportMaxCells/grid.NY/layers {
		return nil, fmt.Errorf("grid must have positive dimensions and at most %d cells", TransportMaxCells)
	}
	columns := grid.NX * grid.NY
	if len(grid.SurfacePa) != columns {
		return nil, fmt.Errorf("surface_pa: got %d entries, want %d", len(grid.SurfacePa), columns)
	}
	if !(grid.TopPa >= 0) || math.IsInf(grid.TopPa, 0) {
		return nil, fmt.Errorf("top_pa: must be finite and nonnegative")
	}
	if interfaces[0] != 1 || interfaces[layers] != 0 {
		return nil, fmt.Errorf("sigma_interfaces: must start at 1 and end at 0")
	}
	fractions := make([]float64, layers)
	for k := range fractions {
		if !(interfaces[k] > interfaces[k+1]) {
			return nil, fmt.Errorf("sigma_interfaces[%d]: must be less than the previous interface", k+1)
		}
		fractions[k] = interfaces[k] - interfaces[k+1]
	}

	actual := make([]float64, columns*layers)
	for column, surface := range grid.SurfacePa {
		if !(surface > grid.TopPa) || math.IsInf(surface, 0) {
			return nil, fmt.Errorf("surface_pa[%d]: must be finite and greater than top_pa", column)
		}
		span := surface - grid.TopPa
		var total, correction float64
		for k, fraction := range fractions {
			depth := fraction * span
			if depth == 0 || !sigmaDepthPrecise(fraction, span, depth) {
				return nil, fmt.Errorf("column %d layer %d: pressure thickness underflows or loses precision", column, k)
			}
			actual[k*columns+column] = depth
			// Compensate accumulation so many thin layers are not lost in the total.
			increment := depth - correction
			next := total + increment
			correction = (next - total) - increment
			total = next
		}
		if !(math.Abs(total-span)/span <= sigmaRoundoff) {
			return nil, fmt.Errorf("column %d: layer thicknesses do not sum to surface_pa minus top_pa within float64 precision", column)
		}
	}
	return actual, nil
}

// Four float64 ULPs at 1, expressed as a relative error bound.
const sigmaRoundoff = 0x1p-50

func sigmaDepthPrecise(fraction, span, depth float64) bool {
	if depth >= 0x1p-1022 { // The smallest normal float64.
		return true
	}
	// An inexact subnormal can lose most of its relative precision. Scale up
	// the exact product and its rounded result before measuring the error, so
	// the error itself doesn't disappear into subnormal rounding.
	scaledDepth := math.Ldexp(depth, 64)
	residual := math.FMA(math.Ldexp(fraction, 64), span, -scaledDepth)
	return math.Abs(residual) <= sigmaRoundoff*scaledDepth
}
