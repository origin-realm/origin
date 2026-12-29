// Package explicit is the small-step reference for the dry-static-energy and
// column-water diffusion equation. It does not read climate or boundary fluxes.
package explicit

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

const gravity = 9.80665

type column struct {
	area               int64
	mass, geopotential big.Rat
}

type Solver struct {
	columns []column
	faces   []model.AirFaceGeometry
}

// New copies the supplied sphere geometry. The reference also accepts an
// unoriented graph for analytic small-mesh tests, with Rows and Cols omitted.
func New(mesh model.AirMesh) (*Solver, error) {
	n := len(mesh.Cells)
	if n == 0 || ((mesh.Rows != 0 || mesh.Cols != 0) &&
		(mesh.Rows <= 0 || mesh.Cols <= 0 || n/mesh.Cols != mesh.Rows || n%mesh.Cols != 0)) {
		return nil, fmt.Errorf("explicit air: invalid mesh dimensions")
	}
	s := &Solver{columns: make([]column, n), faces: slices.Clone(mesh.Faces)}
	for i, cell := range mesh.Cells {
		if cell.AreaM2 <= 0 || cell.MassKg <= 0 || !finite(cell.MassKg) || !finite(cell.AltitudeM) || !finite(gravity*cell.AltitudeM) {
			return nil, fmt.Errorf("explicit air: invalid column %d", i)
		}
		s.columns[i].area = cell.AreaM2
		s.columns[i].mass.SetFloat64(cell.MassKg)
		s.columns[i].geopotential.SetFloat64(gravity * cell.AltitudeM)
	}
	for i := range s.faces {
		f := &s.faces[i]
		if f.From == f.To || min(f.From, f.To) < 0 || max(f.From, f.To) >= n ||
			f.FactorKgPerM2 < 0 || !finite(f.FactorKgPerM2) {
			return nil, fmt.Errorf("explicit air: invalid face %d", i)
		}
		if f.From > f.To {
			f.From, f.To = f.To, f.From
		}
	}
	slices.SortFunc(s.faces, func(a, b model.AirFaceGeometry) int {
		if a.From != b.From {
			return cmp.Compare(a.From, b.From)
		}
		return cmp.Compare(a.To, b.To)
	})
	for i := 1; i < len(s.faces); i++ {
		a, b := s.faces[i-1], s.faces[i]
		if a.From == b.From && a.To == b.To {
			return nil, fmt.Errorf("explicit air: duplicate face %d–%d", a.From, a.To)
		}
	}
	return s, nil
}

type faceWeights struct {
	from, to                     int
	left, right, staticIntercept big.Int
	divisor                      big.Int

	netWater, netDryEnergy big.Int
}

// Step advances by a requested interval via enough equal, synchronous
// forward-Euler substeps to enforce dt*sum(G)/M <= 1 for every column.
// Each face amount is rounded towards zero once and applied identically at
// both ends. The untransferred fractions never leave either stock; there is
// no separate fractional face inventory. Face ledgers are net over the interval.
func (s *Solver) Step(air []model.Energy, vapor []int64, seconds int64, diffusivity float64) (model.AirTransfer, error) {
	n := len(s.columns)
	if len(air) != n || len(vapor) != n || seconds < 0 || diffusivity < 0 || !finite(diffusivity) {
		return model.AirTransfer{}, fmt.Errorf("explicit air: invalid states, duration or diffusivity")
	}
	heat, nextHeat := make([]big.Int, n), make([]big.Int, n)
	water, nextWater := make([]big.Int, n), make([]big.Int, n)
	for i, c := range s.columns {
		if air[i].Jm2 < 0 || air[i].RemJ < 0 || air[i].RemJ >= c.area || vapor[i] < 0 {
			return model.AirTransfer{}, fmt.Errorf("explicit air: invalid initial state %d", i)
		}
		heat[i].Mul(big.NewInt(air[i].Jm2), big.NewInt(c.area))
		heat[i].Add(&heat[i], big.NewInt(air[i].RemJ))
		water[i].SetInt64(vapor[i])
	}
	faces, steps, err := s.prepare(seconds, diffusivity)
	if err != nil {
		return model.AirTransfer{}, err
	}

	var waterAcross, energyAcross, scratch big.Int
	for step := 0; step < steps; step++ {
		for i := range water {
			nextWater[i].Set(&water[i])
			nextHeat[i].Set(&heat[i])
		}
		for i := range faces {
			f := &faces[i]
			f.amount(&waterAcross, &scratch, water, false)
			f.amount(&energyAcross, &scratch, heat, true)
			nextWater[f.from].Sub(&nextWater[f.from], &waterAcross)
			nextWater[f.to].Add(&nextWater[f.to], &waterAcross)
			nextHeat[f.from].Sub(&nextHeat[f.from], &energyAcross)
			nextHeat[f.to].Add(&nextHeat[f.to], &energyAcross)
			f.netWater.Add(&f.netWater, &waterAcross)
			f.netDryEnergy.Add(&f.netDryEnergy, &energyAcross)
		}
		for i := range nextWater {
			if nextWater[i].Sign() < 0 || nextHeat[i].Sign() < 0 {
				return model.AirTransfer{}, fmt.Errorf("explicit air: infeasible column %d after substep %d", i, step+1)
			}
		}
		water, nextWater = nextWater, water
		heat, nextHeat = nextHeat, heat
	}
	result := model.AirTransfer{
		Air:      make([]model.Energy, n),
		VaporKg:  make([]int64, n),
		Faces:    make([]model.FaceTransfer, len(faces)),
		Substeps: steps,
	}
	var quotient, remainder, area big.Int
	for i, c := range s.columns {
		quotient.QuoRem(&heat[i], area.SetInt64(c.area), &remainder)
		if !water[i].IsInt64() || !quotient.IsInt64() {
			return model.AirTransfer{}, fmt.Errorf("explicit air: final column %d exceeds model range", i)
		}
		result.Air[i] = model.Energy{Jm2: quotient.Int64(), RemJ: remainder.Int64()}
		result.VaporKg[i] = water[i].Int64()
	}
	for i := range faces {
		f := &faces[i]
		dry, err := model.WideJFromBig(&f.netDryEnergy)
		if err != nil || !f.netWater.IsInt64() {
			return model.AirTransfer{}, fmt.Errorf("explicit air: face %d–%d exceeds ledger range", f.from, f.to)
		}
		result.Faces[i] = model.FaceTransfer{From: f.from, To: f.to, VaporKg: f.netWater.Int64(), DryAirJ: dry}
	}
	return result, nil
}

func (f *faceWeights) amount(dst, scratch *big.Int, field []big.Int, dry bool) {
	dst.Mul(&field[f.from], &f.left)
	scratch.Mul(&field[f.to], &f.right)
	dst.Sub(dst, scratch)
	if dry {
		dst.Add(dst, &f.staticIntercept)
	}
	dst.Quo(dst, &f.divisor)
}

type faceRatios struct {
	left, right, staticIntercept big.Rat
}

func (s *Solver) prepare(seconds int64, diffusivity float64) ([]faceWeights, int, error) {
	// These exact rationals represent the shared binary mesh coefficients,
	// not an independently rounded mass grid.
	intensity := new(big.Rat).SetFloat64(diffusivity)
	intensity.Mul(intensity, new(big.Rat).SetInt64(seconds))
	wholeInterval := make([]faceRatios, len(s.faces))
	outgoing := make([]big.Rat, len(s.columns))
	var swept big.Rat
	for i, face := range s.faces {
		from, to := &s.columns[face.From], &s.columns[face.To]
		term := &wholeInterval[i]
		swept.SetFloat64(face.FactorKgPerM2)
		swept.Mul(&swept, intensity)
		term.left.Quo(&swept, &from.mass)
		term.right.Quo(&swept, &to.mass)
		term.staticIntercept.Sub(&from.geopotential, &to.geopotential)
		term.staticIntercept.Mul(&term.staticIntercept, &swept)
		outgoing[face.From].Add(&outgoing[face.From], &term.left)
		outgoing[face.To].Add(&outgoing[face.To], &term.right)
	}
	maximum := new(big.Rat)
	for i := range outgoing {
		if maximum.Cmp(&outgoing[i]) < 0 {
			maximum.Set(&outgoing[i])
		}
	}
	var count, rem big.Int
	count.QuoRem(maximum.Num(), maximum.Denom(), &rem)
	if rem.Sign() != 0 {
		count.Add(&count, big.NewInt(1))
	}
	if !count.IsInt64() || count.Int64() > int64(math.MaxInt) {
		return nil, 0, fmt.Errorf("explicit air: number of CFL substeps exceeds supported range")
	}
	steps := max(1, int(count.Int64()))
	count.SetInt64(int64(steps))
	faces := make([]faceWeights, len(s.faces))
	var denominator, scratch big.Int
	for i, face := range s.faces {
		f := &faces[i]
		term := &wholeInterval[i]
		f.from, f.to = face.From, face.To
		denominator.Mul(term.left.Denom(), term.right.Denom())
		denominator.Mul(&denominator, term.staticIntercept.Denom())
		f.divisor.Mul(&denominator, &count)
		f.left.Mul(scratch.Quo(&denominator, term.left.Denom()), term.left.Num())
		f.right.Mul(scratch.Quo(&denominator, term.right.Denom()), term.right.Num())
		f.staticIntercept.Mul(scratch.Quo(&denominator, term.staticIntercept.Denom()), term.staticIntercept.Num())
	}
	return faces, steps, nil
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
