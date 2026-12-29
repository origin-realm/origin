// Package drymass settles the internal dry-air transports of the dynamical core.
package drymass

import (
	"fmt"
	"math"
	"slices"
)

const (
	gravity                = 9.81 // m/s², as in the dynamical core's energy diagnostics
	paymentSeconds         = 150
	maxPayments            = 900 / paymentSeconds
	maxPaymentSubdivisions = 8

	reverseFace uint64 = 1 << 63

	// CarryGrowthBitsPerStep bounds raw denominator growth per donor in
	// an ordinary step. A subdivided step can stage up to 48 * 63 = 3024
	// more denominator bits than its opening carry before the session check.
	CarryGrowthBitsPerStep = maxPayments * 63
)

type face struct {
	from, to    int    // endpoints for positive flux
	base        int64
	paymentBits uint64 // bit p pays one extra kg; bit 63 reverses the face
}

// For total = base*count + remainder, payment p is base plus
// floor(remainder*(p+1)/count) - floor(remainder*p/count). Only the small
// remainder is multiplied; even the largest valid whole-step mass is safe.
type paymentSchedule struct {
	count int64
	extra [maxPayments * maxPaymentSubdivisions]uint64
}

func newPaymentSchedule(count int64) *paymentSchedule {
	schedule := &paymentSchedule{count: count}
	for remainder := int64(1); remainder < count; remainder++ {
		var paid int64
		for p := int64(0); p < count; p++ {
			next := remainder * (p + 1) / count
			if next > paid {
				schedule.extra[remainder] |= 1 << p
			}
			paid = next
		}
	}
	return schedule
}

func (f *face) setPlan(kg int64, schedule *paymentSchedule) {
	var direction uint64
	if kg < 0 {
		direction = reverseFace
		kg = -kg
	}
	f.base = kg / schedule.count
	f.paymentBits = direction | schedule.extra[kg%schedule.count]
}

func (f face) transfer(payment int64) (from, to int, kg int64) {
	kg = f.base + int64(f.paymentBits>>payment&1)
	if f.paymentBits&reverseFace != 0 {
		return f.to, f.from, kg
	}
	return f.from, f.to, kg
}

// Ledger owns the committed cell stocks and one step's reusable staging space.
// Use a Ledger from a single integrator, not concurrently.
type Ledger struct {
	nx, columns int
	area        []float64
	stocks      []int64
	next        []int64
	faces       []face // all X faces, then interior Y, then interior W
	wStart      int
	total       amount
	checks      uint64
	vapor       *vaporLedger
}

// New initializes each cell to round-to-even(area * layer thickness / g) kg.
// Supply one cell area (m²) per latitude and thicknesses (Pa) bottom to top.
func New(nx, ny int, layers, area []float64) (*Ledger, error) {
	return newLedger(nx, ny, layers, area, nil, nil)
}

// NewTerrain initializes the reference layers with per-column pressure ratios.
func NewTerrain(nx, ny int, layers, area, surfaceRatio []float64) (*Ledger, error) {
	return newLedger(nx, ny, layers, area, surfaceRatio, nil)
}

// NewColumns initializes dry stocks from actual pressure thickness per cell (Pa).
func NewColumns(nx, ny int, layers, area, depths []float64) (*Ledger, error) {
	if depths == nil {
		return nil, fmt.Errorf("dry mass: missing actual pressure thickness")
	}
	return newLedger(nx, ny, layers, area, nil, depths)
}

func newLedger(nx, ny int, layers, area, surfaceRatio, depths []float64) (*Ledger, error) {
	nz := len(layers)
	if nx <= 0 || ny <= 0 || nz == 0 || len(area) != ny || nx > math.MaxInt/ny/nz {
		return nil, fmt.Errorf("dry mass: invalid grid %d×%d×%d with %d row areas", nx, ny, nz, len(area))
	}
	columns := nx * ny
	if surfaceRatio != nil && len(surfaceRatio) != columns {
		return nil, fmt.Errorf("dry mass: expected %d pressure ratios", columns)
	}
	cells := columns * nz
	if depths != nil && len(depths) != cells {
		return nil, fmt.Errorf("dry mass: the pressure geometry does not match the grid")
	}
	nY, nW := cells-nx*nz, cells-columns
	if nY > math.MaxInt-cells || nW > math.MaxInt-cells-nY {
		return nil, fmt.Errorf("dry mass: face count overflows for grid %d×%d×%d", nx, ny, nz)
	}
	for j, cellArea := range area {
		if !(cellArea > 0) || math.IsInf(cellArea, 0) {
			return nil, fmt.Errorf("dry mass: invalid area at row %d: %g", j, cellArea)
		}
	}
	for k, thickness := range layers {
		if !(thickness > 0) || math.IsInf(thickness, 0) {
			return nil, fmt.Errorf("dry mass: invalid pressure thickness at layer %d: %g", k, thickness)
		}
	}
	ledger := newLedgerLayout(nx, ny, nz, area)
	yFace := cells
	for k, thickness := range layers {
		for j, cellArea := range area {
			var stock int64
			var ok bool
			if depths == nil {
				stock, ok = roundKG((cellArea * thickness) / gravity)
				if !ok {
					return nil, fmt.Errorf("dry mass: initial stock overflows at row %d layer %d", j, k)
				}
			}
			row := k*columns + j*nx
			west := row + nx - 1
			for cell := row; cell < row+nx; cell++ {
				if surfaceRatio != nil {
					ratio := surfaceRatio[cell%columns]
					if !(ratio > 0) || math.IsInf(ratio, 0) {
						return nil, fmt.Errorf("dry mass: invalid pressure ratio at cell %d", cell%columns)
					}
					stock, ok = roundKG((cellArea * (thickness * ratio)) / gravity)
					if !ok || stock <= 0 {
						return nil, fmt.Errorf("dry mass: invalid terrain stock at cell %d", cell)
					}
				}
				if depths != nil {
					stock, ok = roundKG(cellArea * depths[cell] / gravity)
					if !ok || stock <= 0 {
						return nil, fmt.Errorf("dry mass: invalid actual pressure stock at cell %d", cell)
					}
				}
				ledger.stocks[cell] = stock
				ledger.total = ledger.total.add(units(stock))
				yFace = ledger.addCellFaces(cell, west, j, k, yFace)
				west = cell
			}
		}
	}
	return ledger, nil
}

// newLedgerLayout allocates storage for a grid whose dimensions, face count
// and row areas have been validated by the opening or checkpoint path.
func newLedgerLayout(nx, ny, nz int, area []float64) *Ledger {
	columns := nx * ny
	cells := columns * nz
	nY, nW := cells-nx*nz, cells-columns
	return &Ledger{
		nx: nx, columns: columns, area: slices.Clone(area),
		stocks: make([]int64, cells), next: make([]int64, cells),
		faces: make([]face, cells+nY+nW), wStart: cells + nY,
	}
}

func (l *Ledger) addCellFaces(cell, west, row, layer, yFace int) int {
	l.faces[cell] = face{from: west, to: cell}
	if row > 0 {
		l.faces[yFace] = face{from: cell - l.nx, to: cell}
		yFace++
	}
	if layer > 0 {
		l.faces[l.wStart+cell-l.columns] = face{from: cell, to: cell - l.columns}
	}
	return yFace
}

// Step settles a 450- or 900-second segment. All inputs are longitude-fastest,
// then south to north, then bottom to top, with one entry per cell. X and Y
// have units Pa m²/s and are positive into the indexed cell from west/south.
// Both polar faces are closed (row zero of Y is ignored; north is implicit).
// W is Pa/s and positive downward from the indexed layer. Layer zero of W is
// the moving surface-pressure boundary, not a mass transfer. The top is closed.
// Each face is rounded once for the whole step. Its amount is paid on fixed
// 150-second boundaries, sending all payments due before any receipt is credited.
// The caller owns the clock and may seal only after the whole step succeeds.
func (l *Ledger) Step(dtSeconds float64, x, y, w []float64) error {
	return l.step(dtSeconds, x, y, w, 1, 0)
}

func (l *Ledger) step(dtSeconds float64, x, y, w []float64, subdivisions, maxCarryBits int) error {
	if dtSeconds != 450 && dtSeconds != 900 {
		return fmt.Errorf("dry mass: unsupported step %g s", dtSeconds)
	}
	cells := len(l.stocks)
	if len(x) != cells || len(y) != cells || len(w) != cells {
		return fmt.Errorf("dry mass: X/Y/W lengths %d/%d/%d, want %d each", len(x), len(y), len(w), cells)
	}
	switch subdivisions {
	case 1, 2, 4, maxPaymentSubdivisions:
	default:
		return fmt.Errorf("dry mass: payment subdivisions must be 1, 2, 4, or %d", maxPaymentSubdivisions)
	}
	schedule := newPaymentSchedule(int64(dtSeconds) / paymentSeconds * int64(subdivisions))
	if err := l.plan(dtSeconds, schedule, x, y, w); err != nil {
		return err
	}

	copy(l.next, l.stocks)
	if l.vapor != nil {
		l.vapor.stage()
	}
	for p := int64(0); p < schedule.count; p++ {
		if l.vapor != nil {
			if err := l.payVapor(p); err != nil {
				return fmt.Errorf("vapor payment %d/%d: %w", p+1, schedule.count, err)
			}
		}
		if err := l.settle(p); err != nil {
			return fmt.Errorf("dry mass: payment %d/%d: %w", p+1, schedule.count, err)
		}
		if l.vapor != nil {
			for cell, stock := range l.next {
				if stock <= 0 {
					return fmt.Errorf("vapor payment %d/%d: cell %d has zero dry stock during vapor transport", p+1, schedule.count, cell)
				}
			}
		}
	}

	var step stockLedger
	for i, opening := range l.stocks {
		step.add(opening, l.next[i])
	}
	if residual := step.closing.sub(step.opening); residual != (amount{}) {
		return fmt.Errorf("dry mass: step residual is %s kg", residual)
	}
	if step.opening != l.total {
		return fmt.Errorf("dry mass: opening stock %s kg differs from initial %s kg", step.opening, l.total)
	}
	if maxCarryBits > 0 && l.vapor != nil {
		if err := l.vapor.checkCarryBudget(maxCarryBits); err != nil {
			return err
		}
	}
	l.stocks, l.next = l.next, l.stocks
	if l.vapor != nil {
		l.vapor.commit()
	}
	l.checks++
	return nil
}

func (l *Ledger) settle(payment int64) error {
	for i, f := range l.faces {
		from, _, kg := f.transfer(payment)
		if kg > l.next[from] {
			return fmt.Errorf("face %d sends %d kg from cell %d with %d kg available", i, kg, from, l.next[from])
		}
		l.next[from] -= kg
	}
	for i, f := range l.faces {
		_, to, kg := f.transfer(payment)
		if kg > math.MaxInt64-l.next[to] {
			return fmt.Errorf("face %d receipt of %d kg overflows cell %d", i, kg, to)
		}
		l.next[to] += kg
	}
	return nil
}

func (l *Ledger) plan(dt float64, schedule *paymentSchedule, x, y, w []float64) error {
	xFaces := l.faces[:len(l.stocks)]
	for i := range xFaces {
		kg, ok := roundKG((x[i] * dt) / gravity)
		if !ok {
			return fmt.Errorf("dry mass: X transport cannot be represented at cell %d", i)
		}
		xFaces[i].setPlan(kg, schedule)
	}
	yFaces := l.faces[len(l.stocks):l.wStart]
	for i := range yFaces {
		cell := yFaces[i].to
		kg, ok := roundKG((y[cell] * dt) / gravity)
		if !ok {
			return fmt.Errorf("dry mass: Y transport cannot be represented at cell %d", cell)
		}
		yFaces[i].setPlan(kg, schedule)
	}
	wFaces := l.faces[l.wStart:]
	for i := range wFaces {
		cell := wFaces[i].from
		row := (cell % l.columns) / l.nx
		kg, ok := roundKG(((w[cell] * l.area[row]) * dt) / gravity)
		if !ok {
			return fmt.Errorf("dry mass: W transport cannot be represented at cell %d", cell)
		}
		wFaces[i].setPlan(kg, schedule)
	}
	return nil
}

func roundKG(value float64) (int64, bool) {
	kg := math.RoundToEven(value)
	// Reject NaN/infinities and require a magnitude usable by either endpoint.
	if !(kg > -(1<<63) && kg < 1<<63) {
		return 0, false
	}
	return int64(kg), true
}

// Stocks returns a copy of the last successfully settled cell stocks for a checkpoint.
func (l *Ledger) Stocks() []int64 { return slices.Clone(l.stocks) }

// Restore replaces the settled stocks only if they match this grid's size and
// conserve its initial mass. The caller verifies the rest of the checkpoint identity.
func (l *Ledger) Restore(stocks []int64) error {
	if len(stocks) != len(l.stocks) {
		return fmt.Errorf("dry mass: checkpoint has %d stocks, want %d", len(stocks), len(l.stocks))
	}
	var total amount
	for i, stock := range stocks {
		if stock < 0 {
			return fmt.Errorf("dry mass: checkpoint cell %d has negative stock %d kg", i, stock)
		}
		total = total.add(units(stock))
	}
	if total != l.total {
		return fmt.Errorf("dry mass: checkpoint has %s kg, want %s kg", total, l.total)
	}
	copy(l.stocks, stocks)
	l.checks = 0
	return nil
}

// TotalKG returns the verified invariant global mass as decimal kilograms.
func (l *Ledger) TotalKG() string { return l.total.String() }

// Checks counts successful exact opening/closing checks since New or Restore.
func (l *Ledger) Checks() uint64 { return l.checks }
