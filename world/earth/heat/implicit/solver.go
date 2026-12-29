// Package implicit diffuses dry static energy and atmospheric water on one
// closed spherical mesh. Vapor's latent energy follows its mass; this module
// never adds that latent transfer to the dry sensible-energy store.
package implicit

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const gravity = 9.80665 // m/s²; add a static geopotential to the dry mixing variable.

type column struct {
	area       int64
	invMass    float64
	invDensity float64
	potential  float64
}

// Solver's compiled geometry is immutable and may be shared across calls.
// Each eastward line is periodic; each northward line terminates at both poles.
type Solver struct {
	rows, cols int
	columns    []column
	faces      []model.AirFaceGeometry
	eastFaces  []int // row major, including the eastward dateline face at each row's end.
	northFaces []int // column major, not including a boundary face at either pole.
}

func New(mesh model.AirMesh) (*Solver, error) {
	rows, cols := mesh.Rows, mesh.Cols
	if rows < 1 || cols < 1 || cols == 2 || rows > math.MaxInt/cols || rows*cols != len(mesh.Cells) {
		return nil, fmt.Errorf("implicit: invalid mesh shape %d by %d", rows, cols)
	}
	eastCount := 0
	if cols > 1 {
		eastCount = rows * cols
	}
	northCount := (rows - 1) * cols
	if len(mesh.Faces)-eastCount != northCount {
		return nil, fmt.Errorf("implicit: want %d east/west and %d north/south faces", eastCount, northCount)
	}
	s := &Solver{
		rows: rows, cols: cols, columns: make([]column, len(mesh.Cells)),
		faces:     append([]model.AirFaceGeometry(nil), mesh.Faces...),
		eastFaces: make([]int, eastCount), northFaces: make([]int, northCount),
	}
	for i, c := range mesh.Cells {
		if c.AreaM2 <= 0 || !positiveFinite(c.MassKg) || !finite(c.AltitudeM) {
			return nil, fmt.Errorf("implicit: invalid geometry for cell %d", i)
		}
		s.columns[i] = column{c.AreaM2, 1 / c.MassKg, float64(c.AreaM2) / c.MassKg, gravity * c.AltitudeM}
		if !positiveFinite(s.columns[i].invMass) || !positiveFinite(s.columns[i].invDensity) || !finite(s.columns[i].potential) {
			return nil, fmt.Errorf("implicit: unrepresentable geometry for cell %d", i)
		}
	}
	for i := range s.eastFaces {
		s.eastFaces[i] = -1
	}
	for i := range s.northFaces {
		s.northFaces[i] = -1
	}
	for i, edge := range s.faces {
		if err := s.indexFace(i, edge); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Solver) indexFace(i int, edge model.AirFaceGeometry) error {
	from, to := edge.From, edge.To
	if from < 0 || to <= from || to >= len(s.columns) || !positiveFinite(edge.FactorKgPerM2) {
		return fmt.Errorf("implicit: invalid face %d", i)
	}
	var positions []int
	var origin int
	if edge.EastWest {
		if s.cols == 1 || from/s.cols != to/s.cols {
			return fmt.Errorf("implicit: invalid east face %d", i)
		}
		positions, origin = s.eastFaces, from
		switch {
		case to == from+1:
		case from%s.cols == 0 && to%s.cols == s.cols-1:
			origin = to
		default:
			return fmt.Errorf("implicit: nonadjacent east face %d", i)
		}
	} else {
		if to-from != s.cols {
			return fmt.Errorf("implicit: nonadjacent north face %d", i)
		}
		positions = s.northFaces
		origin = (from%s.cols)*(s.rows-1) + from/s.cols
	}
	if positions[origin] != -1 {
		return fmt.Errorf("implicit: duplicate physical face %d", i)
	}
	positions[origin] = i
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func positiveFinite(v float64) bool { return v > 0 && v < math.Inf(1) }

// Step performs one implicit east/west sweep followed by one implicit
// north/south sweep, for the same duration in each direction (Lie splitting).
// Each physical face settles once. A shorter duration can be stepped several
// times for a convergence witness; no update modifies the caller's opening cut.
func (s *Solver) Step(air []model.Energy, vapor []int64, seconds int64, diffusivity float64) (model.AirTransfer, error) {
	if len(air) != len(s.columns) || len(vapor) != len(s.columns) || seconds < 0 || diffusivity < 0 || !finite(diffusivity) {
		return model.AirTransfer{}, fmt.Errorf("implicit: invalid state arrays, duration, or diffusivity")
	}
	for i, c := range s.columns {
		if air[i].Jm2 < 0 || air[i].RemJ < 0 || air[i].RemJ >= c.area || vapor[i] < 0 {
			return model.AirTransfer{}, fmt.Errorf("implicit: invalid opening air or vapor inventory in cell %d", i)
		}
	}
	out := model.AirTransfer{
		Air: append([]model.Energy(nil), air...), VaporKg: append([]int64(nil), vapor...),
		Faces: make([]model.FaceTransfer, len(s.faces)),
	}
	for i, f := range s.faces {
		out.Faces[i] = model.FaceTransfer{From: f.From, To: f.To}
	}
	stepMixing := float64(seconds) * diffusivity
	if stepMixing == 0 {
		return out, nil
	}
	if !positiveFinite(stepMixing) {
		return model.AirTransfer{}, fmt.Errorf("implicit: unrepresentable integrated diffusivity")
	}
	work := newLineWork(max(s.rows, s.cols) + 1)
	if s.cols > 1 {
		for row := range s.rows {
			start := row * s.cols
			if err := s.advanceLine(&out, &work, start, 1, s.eastFaces[start:start+s.cols], true, stepMixing); err != nil {
				return model.AirTransfer{}, fmt.Errorf("implicit: east ring %d: %w", row, err)
			}
		}
	}
	if s.rows > 1 {
		for col := range s.cols {
			n := s.rows - 1
			if err := s.advanceLine(&out, &work, col, s.cols, s.northFaces[col*n:(col+1)*n], false, stepMixing); err != nil {
				return model.AirTransfer{}, fmt.Errorf("implicit: north line %d: %w", col, err)
			}
		}
	}
	out.Substeps = 1
	return out, nil
}

type lineWork struct {
	specificEnergy, specificVapor []float64
	diagonal, off, dry, wet, z    []float64
	dryFlux                       []model.WideJ
	wetFlux                       []int64
	prefix                        []int
}

func newLineWork(size int) lineWork {
	return lineWork{
		specificEnergy: make([]float64, size), specificVapor: make([]float64, size),
		diagonal: make([]float64, size), off: make([]float64, size), dry: make([]float64, size),
		wet: make([]float64, size), z: make([]float64, size),
		dryFlux: make([]model.WideJ, size), wetFlux: make([]int64, size), prefix: make([]int, size),
	}
}

type intersection struct{ low, high float64 }

func (b *intersection) bound(center, quantum float64) {
	// Each state was published as an integer total. At extreme cell areas,
	// the float representation of the specific value itself is coarser than
	// that quantum; include four arithmetic ulps, not a climate tolerance.
	ulp := math.Nextafter(center, math.Inf(1)) - center
	halfWidth := quantum/2 + 4*ulp
	b.low, b.high = max(b.low, center-halfWidth), min(b.high, center+halfWidth)
}

func (s *Solver) advanceLine(out *model.AirTransfer, work *lineWork, start, stride int, faces []int, periodic bool, stepMixing float64) error {
	n := len(faces)
	nodes := n + 1
	if periodic {
		nodes = n
	}
	dryUniform := intersection{math.Inf(-1), math.Inf(1)}
	wetUniform := dryUniform
	for i := range nodes {
		index := start + i*stride
		c := s.columns[index]
		h := out.Air[index]
		density := float64(h.Jm2) + float64(h.RemJ)/float64(c.area)
		work.specificEnergy[i] = math.FMA(density, c.invDensity, c.potential)
		work.specificVapor[i] = float64(out.VaporKg[index]) * c.invMass
		if !finite(work.specificEnergy[i]) || !finite(work.specificVapor[i]) {
			return fmt.Errorf("unrepresentable mixing potential in cell %d", index)
		}
		dryUniform.bound(work.specificEnergy[i], c.invMass) // 1 J / M
		wetUniform.bound(work.specificVapor[i], c.invMass)  // 1 kg / M
	}
	dryActive, wetActive := dryUniform.low > dryUniform.high, wetUniform.low > wetUniform.high
	if !dryActive && !wetActive {
		return nil
	}
	origin, period := 0, n
	if periodic {
		origin, period = s.ringOriginAndPeriod(work, start, stride, faces)
	}
	for i := range faces {
		index, next := (i+origin)%nodes, (i+origin+1)%nodes
		faceIndex := faces[index]
		from, to := s.columns[start+index*stride], s.columns[start+next*stride]
		conductance := stepMixing * s.faces[faceIndex].FactorKgPerM2
		if !positiveFinite(conductance) {
			return fmt.Errorf("unrepresentable integrated face conductance for face %d", faceIndex)
		}
		work.diagonal[i] = 1/conductance + from.invMass + to.invMass
		work.off[i] = -to.invMass
		work.dry[i], work.wet[i] = 0, 0
		if dryActive {
			work.dry[i] = work.specificEnergy[index] - work.specificEnergy[next]
		}
		if wetActive {
			work.wet[i] = work.specificVapor[index] - work.specificVapor[next]
		}
	}
	var corner float64
	if periodic {
		corner = work.off[n-1]
	}
	if err := solveLine(work.diagonal[:n], work.off, work.dry, work.wet, work.z, corner); err != nil {
		return err
	}
	// If the input pattern itself repeats, the exact solution repeats too.
	// Remove floating factorization asymmetry before integer settlement.
	equalPeriodicFluxes(work.dry[:n], period)
	equalPeriodicFluxes(work.wet[:n], period)
	return s.settleLine(out, work, start, stride, faces, nodes, origin, periodic)
}
