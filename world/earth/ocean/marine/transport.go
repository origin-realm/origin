// Package marine redistributes sensible heat within the fixed ocean mixed
// layer. Its isotropic mixing is a parameterization, not an inferred current.
package marine

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	earthRadiusM = 6_371_000
	// Horizontal slab eddy mixing, not mean-ocean advection. Planet Simulator
	// reference manual, chapter 5, eq. 5.4:
	// https://www.mi.uni-hamburg.de/en/arbeitsgruppen/theoretische-meteorologie/modelle/sources/psreferencemanual.pdf#page=51
	diffusivityM2PerSecond = 1_000
)

// Face is one proven open face on the reconstructed coarse mesh. Its two
// cell indices are canonical, including at the longitude seam.
type Face struct {
	From, To           int
	LengthM, DistanceM float64
}

type Transport struct {
	areaM2    []int64
	faces     []Face
	component []int
	cflRate   float64
}

// New builds the four-neighbor sea graph. Only two completely open-ocean
// cells can exchange: a nonzero wet area in a mixed cell does not establish
// an open shared face or continuity between two of its faces. Dynamic sea
// ice is not a coast; its thermodynamics stay with the water/heat settlement.
func New(grid model.Grid) (*Transport, error) {
	rows, cols, size := grid.Rows, grid.Cols, len(grid.Cells)
	if rows <= 0 || cols < 3 || size/cols != rows || size%cols != 0 {
		return nil, fmt.Errorf("marine: invalid regular sphere dimensions")
	}
	t := &Transport{areaM2: make([]int64, size), component: make([]int, size)}
	for id, cell := range grid.Cells {
		area := cell.AreaM2
		if cell.Row != id/cols || cell.Col != id%cols {
			return nil, fmt.Errorf("marine: cell %d is not in south-to-north, eastward row order", id)
		}
		if !cell.JointKnown || area <= 0 || area > 1<<53 {
			return nil, fmt.Errorf("marine: cell %d requires a verified joint mask and positive area", id)
		}
		remaining := area
		for _, part := range [...]int64{cell.OpenSeaM2, cell.NonLandIceM2, cell.LandIceM2, cell.LandNoIceM2} {
			if part < 0 || part > remaining {
				return nil, fmt.Errorf("marine: cell %d has an invalid joint mask", id)
			}
			remaining -= part
		}
		if remaining != 0 {
			return nil, fmt.Errorf("marine: cell %d joint mask does not cover its area", id)
		}
		t.areaM2[id] = area
		t.component[id] = -1
		if cell.OpenSeaM2 == area {
			t.component[id] = id
		}
	}

	rates := make([]float64, size)
	addFace := func(a, b int, length, distance float64) {
		t.faces = append(t.faces, Face{min(a, b), max(a, b), length, distance})
		aRoot, bRoot := componentRoot(t.component, a), componentRoot(t.component, b)
		t.component[max(aRoot, bRoot)] = min(aRoot, bRoot)
		factor := diffusivityM2PerSecond * length / distance
		for _, cell := range [...]int{a, b} {
			// Round upward both after division and after summation; the CFL
			// bound is conservative for the stored binary conductances.
			term := math.Nextafter(factor/float64(t.areaM2[cell]), math.Inf(1))
			rates[cell] = math.Nextafter(rates[cell]+term, math.Inf(1))
		}
	}
	dPhi, dLambda := math.Pi/float64(rows), 2*math.Pi/float64(cols)
	for row := 0; row < rows; row++ {
		center := -math.Pi/2 + (float64(row)+0.5)*dPhi
		north := -math.Pi/2 + float64(row+1)*dPhi
		// Match the atmospheric mesh: shortest spherical center distance
		// at equal latitude, not the distance along the parallel.
		eastDistance := 2 * earthRadiusM * math.Asin(math.Cos(center)*math.Sin(dLambda/2))
		for col := 0; col < cols; col++ {
			id := row*cols + col
			if t.component[id] < 0 {
				continue
			}
			east := row*cols + (col+1)%cols
			if t.component[east] >= 0 {
				addFace(id, east, earthRadiusM*dPhi, eastDistance)
			}
			if row+1 < rows && t.component[id+cols] >= 0 {
				addFace(id, id+cols, earthRadiusM*math.Cos(north)*dLambda, earthRadiusM*dPhi)
			}
		}
	}
	for id, component := range t.component {
		if component >= 0 {
			t.component[id] = componentRoot(t.component, id)
		}
		t.cflRate = max(t.cflRate, rates[id])
	}
	slices.SortFunc(t.faces, func(a, b Face) int {
		if a.From != b.From {
			return cmp.Compare(a.From, b.From)
		}
		return cmp.Compare(a.To, b.To)
	})
	return t, nil
}

func componentRoot(component []int, id int) int {
	for component[id] != id {
		id = component[id]
	}
	return id
}

// OpenFaces returns the fixed candidate faces, independently of today's
// liquid inventory. Editing the result cannot change the transport graph.
func (t *Transport) OpenFaces() []Face { return slices.Clone(t.faces) }

// Components reports each eligible cell's smallest component index; an
// isolated open cell is its own component. Other cells are marked -1.
func (t *Transport) Components() []int { return slices.Clone(t.component) }

// MaximumCFL reports the conservative explicit CFL at the supplied duration.
// It uses the entire eligible graph, whether or not today's inventory is wet.
func (t *Transport) MaximumCFL(seconds int64) float64 {
	if seconds == 0 || t.cflRate == 0 {
		return 0
	}
	return math.Nextafter(t.cflRate*float64(seconds), math.Inf(1))
}

// Step applies a simultaneous explicit step of sensible sea heat only.
// Its stock includes exact whole-cell joule remainders. Liquid is copied,
// not moved, and an empty liquid pool cannot exchange. An unstable duration
// is rejected rather than silently reducing mixing or forcing a short step.
func (t *Transport) Step(prior []model.Energy, liquidKg []int64, seconds int64) (model.SeaTransfer, error) {
	n := len(t.areaM2)
	if len(prior) != n || len(liquidKg) != n || seconds < 0 || seconds > 1<<53 {
		return model.SeaTransfer{}, fmt.Errorf("marine: invalid heat/liquid dimensions or duration")
	}
	if cfl := t.MaximumCFL(seconds); cfl > 1 && !t.stableExactly(seconds) {
		return model.SeaTransfer{}, fmt.Errorf("marine: explicit CFL %.9g exceeds 1 for %d s", cfl, seconds)
	}
	result := model.SeaTransfer{
		Sea:      slices.Clone(prior),
		LiquidKg: slices.Clone(liquidKg),
		Faces:    make([]model.SeaFaceTransfer, len(t.faces)),
		Substeps: 1,
	}
	openJ, closeJ := make([]model.WideJ, n), make([]model.WideJ, n)
	for i, heat := range prior {
		if heat.Jm2 < 0 || liquidKg[i] < 0 {
			return model.SeaTransfer{}, fmt.Errorf("marine: negative heat or liquid at cell %d", i)
		}
		wide, err := model.WideJFromEnergy(heat, t.areaM2[i])
		if err != nil {
			return model.SeaTransfer{}, fmt.Errorf("marine: cell %d: %w", i, err)
		}
		openJ[i], closeJ[i] = wide, wide
	}
	for i, face := range t.faces {
		from, to := face.From, face.To
		f := model.SeaFaceTransfer{From: from, To: to}
		if seconds != 0 && liquidKg[from] > 0 && liquidKg[to] > 0 {
			j, err := faceJoules(face, seconds, openJ[from], openJ[to], t.areaM2[from], t.areaM2[to])
			if err != nil {
				return model.SeaTransfer{}, fmt.Errorf("marine: face %d–%d: %w", from, to, err)
			}
			f.J = j
			opposite, err := model.NegateWideJ(j)
			if err != nil {
				return model.SeaTransfer{}, err
			}
			closeJ[from], err = model.AddWideJ(closeJ[from], opposite)
			if err != nil {
				return model.SeaTransfer{}, err
			}
			closeJ[to], err = model.AddWideJ(closeJ[to], j)
			if err != nil {
				return model.SeaTransfer{}, err
			}
		}
		result.Faces[i] = f
	}
	for i, energy := range closeJ {
		if energy.High < 0 {
			return model.SeaTransfer{}, fmt.Errorf("marine: infeasible negative heat after exchange at cell %d", i)
		}
		normalized, err := model.EnergyFromWideJ(energy, t.areaM2[i])
		if err != nil {
			return model.SeaTransfer{}, fmt.Errorf("marine: resulting cell %d: %w", i, err)
		}
		result.Sea[i] = normalized
	}
	return result, nil
}

func (t *Transport) stableExactly(seconds int64) bool {
	// Distinguish a genuinely unstable step from one exactly on the bound
	// that the upward-rounded floating estimate cannot certify.
	swept := make([]big.Rat, len(t.areaM2))
	var faceArea, elapsed, available big.Rat
	elapsed.SetInt64(seconds)
	for _, f := range t.faces {
		faceArea.SetFloat64(diffusivityM2PerSecond * f.LengthM / f.DistanceM)
		faceArea.Mul(&faceArea, &elapsed)
		for _, i := range [...]int{f.From, f.To} {
			swept[i].Add(&swept[i], &faceArea)
			if swept[i].Cmp(available.SetInt64(t.areaM2[i])) > 0 {
				return false
			}
		}
	}
	return true
}

func faceJoules(face Face, seconds int64, from, to model.WideJ, areaFrom, areaTo int64) (model.WideJ, error) {
	// Both endpoints are all ocean, with the same per-m² heat capacity
	// C=ρ cp h (fixed 50 m). Since H/A=C*T, that common capacity cancels
	// in K*(L/d)*C*(T_from−T_to). Keep H/A exact and round only the signed
	// final face amount toward zero; each unrealized fraction stays put.
	var a, b, numerator, other, denominator big.Int
	a.SetInt64(areaFrom)
	b.SetInt64(areaTo)
	numerator.Mul(from.BigInt(), &b)
	other.Mul(to.BigInt(), &a)
	numerator.Sub(&numerator, &other)
	if numerator.Sign() == 0 {
		return model.WideJ{}, nil
	}
	conductance := new(big.Rat).SetFloat64(diffusivityM2PerSecond * face.LengthM / face.DistanceM)
	numerator.Mul(&numerator, conductance.Num())
	other.SetInt64(seconds)
	numerator.Mul(&numerator, &other)
	denominator.Mul(&a, &b)
	denominator.Mul(&denominator, conductance.Denom())
	numerator.Quo(&numerator, &denominator)
	return model.WideJFromBig(&numerator)
}
