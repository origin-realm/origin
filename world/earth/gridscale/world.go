package gridscale

import (
	"fmt"
	"math"
	"strconv"
)

const (
	ParentMinutes       = 300
	EpochID             = "genesis-pmip4-lgm-21ka-v1"
	DayUS         int64 = 86_400_000_000
)

type ArchiveRef struct {
	Day   int    `json:"day"`
	State string `json:"state"`
}

type SealRef struct {
	EpochID string `json:"epoch_id"`
	TimeUS  string `json:"t_us"`
	State   string `json:"state"`
}

func (s SealRef) elapsedUS() (int64, error) {
	if s.EpochID != EpochID || s.State == "" {
		return 0, fmt.Errorf("gridscale: invalid sealed identity or unknown epoch (want %s)", EpochID)
	}
	time, err := strconv.ParseUint(s.TimeUS, 10, 63)
	if err != nil || strconv.FormatUint(time, 10) != s.TimeUS {
		return 0, fmt.Errorf("gridscale: t_us must be a canonical non-negative int64 decimal string")
	}
	return int64(time), nil
}

// DayParts returns the zero-based global day and its elapsed microseconds.
// A remainder of zero is a day boundary everywhere, not a local midnight.
func (s SealRef) DayParts() (day, inDayUS int64, err error) {
	time, err := s.elapsedUS()
	if err != nil {
		return 0, 0, err
	}
	return time / DayUS, time % DayUS, nil
}

// SnapshotRef keeps the selected sealed state separate from source archive
// provenance. The grid never maps an archive day number to a physical time.
type SnapshotRef struct {
	Archive *ArchiveRef `json:"archive,omitempty"`
	Seal    *SealRef    `json:"seal,omitempty"`
}

func (s SnapshotRef) copy() SnapshotRef {
	if s.Archive != nil {
		a := *s.Archive
		s.Archive = &a
	}
	if s.Seal != nil {
		a := *s.Seal
		s.Seal = &a
	}
	return s
}

func (s SnapshotRef) validate() error {
	if s.Archive == nil && s.Seal == nil {
		return fmt.Errorf("gridscale: a source archive or sealed state is required")
	}
	if s.Archive != nil && (s.Archive.Day < 0 || s.Archive.State == "") {
		return fmt.Errorf("gridscale: invalid source archive identity")
	}
	if seal := s.Seal; seal != nil {
		_, err := seal.elapsedUS()
		return err
	}
	return nil
}

// RequireOpenSeal checks the caller-provided seal at the start of [a,b).
// It never substitutes an archive, a closing seal or a nearby snapshot.
func (s SnapshotRef) RequireOpenSeal(open SealRef) error {
	if err := s.validate(); err != nil {
		return err
	}
	if _, err := open.elapsedUS(); err != nil {
		return err
	}
	if s.Seal == nil || *s.Seal != open {
		return fmt.Errorf("gridscale: snapshot does not match the supplied opening seal")
	}
	return nil
}

// BlockInput describes a complete 5° parent, with original global NW minute
// indices. Elevation holds effective minute means in metres, north to south,
// west to east. If supplied, Ice has one fraction byte (0–255) per minute;
// nil is the explicit no-ice scenario. Snow and Plant are densities over the
// entire 5° footprint, kg/m² and kgC/m², not per-land-area densities.
type BlockInput struct {
	Row, Col    int
	Elevation   []float64
	Ice         []byte
	Snow, Plant float64
}

// World is an immutable snapshot built from caller-provided full parents.
// A parent can be read without neighbours; a Patch needs a real 5×5 stencil.
type World struct {
	ref      SnapshotRef
	geometry geometry
	blocks   map[int]*ledger
}

type ledger struct {
	all     Values
	degrees [25]Values
	tens    [900]Values
	minutes []Values
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func NewWorld(ref SnapshotRef, inputs []BlockInput) (*World, error) {
	return NewWorldVersion(Version, ref, inputs)
}

// NewWorldVersion pins both the serialized patch version and its geometry.
func NewWorldVersion(version string, ref SnapshotRef, inputs []BlockInput) (*World, error) {
	g, err := geometryFor(version)
	if err != nil {
		return nil, err
	}
	if err := ref.validate(); err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, fmt.Errorf("gridscale: no 5° parent inputs")
	}
	w := &World{ref: ref.copy(), geometry: g, blocks: make(map[int]*ledger, len(inputs))}
	for _, input := range inputs {
		r, c := input.Row, input.Col
		if r < 0 || r >= Height || c < 0 || c >= Width || r%ParentMinutes != 0 || c%ParentMinutes != 0 {
			return nil, fmt.Errorf("gridscale: misaligned parent [%d,%d]", r, c)
		}
		id := slot(r, c)
		if w.blocks[id] != nil {
			return nil, fmt.Errorf("gridscale: duplicate parent [%d,%d]", r, c)
		}
		b, err := compileLedger(input, g)
		if err != nil {
			return nil, fmt.Errorf("gridscale: parent [%d,%d]: %w", r, c, err)
		}
		w.blocks[id] = b
	}
	return w, nil
}

func compileLedger(in BlockInput, g geometry) (*ledger, error) {
	const n = ParentMinutes * ParentMinutes
	if len(in.Elevation) != n || in.Ice != nil && len(in.Ice) != n {
		return nil, fmt.Errorf("want %d minute values for each supplied layer", n)
	}
	if !finite(in.Snow) || !finite(in.Plant) || in.Snow < 0 || in.Plant < 0 {
		return nil, fmt.Errorf("invalid whole-parent stocks")
	}
	b := &ledger{minutes: make([]Values, n)}
	var area [ParentMinutes]float64
	for y := range area {
		area[y] = g.cellArea(float64(in.Row+y), 1)
	}
	var sum Values
	for i, h := range in.Elevation {
		if !finite(h) {
			return nil, fmt.Errorf("non-finite elevation in minute %d", i)
		}
		v := Values{H: h}
		if h > 0 {
			ice := 0.
			if in.Ice != nil {
				ice = float64(in.Ice[i]) / 255
			}
			v.S = (1 + min(h/1800, 2)) * (1 + .4*ice)
			v.P = (1 - ice) * max(.025, 1-h/5400)
		}
		b.minutes[i] = v
		sum = sum.plus(v.times(area[i/ParentMinutes]))
	}
	parentArea := g.cellArea(float64(in.Row), ParentMinutes)
	mean := sum.times(1 / parentArea)
	b.all = Values{H: mean.H, S: in.Snow, P: in.Plant}
	for i, v := range b.minutes {
		x, y := i%ParentMinutes, i/ParentMinutes
		v.S = apportion(in.Snow, v.S, mean.S)
		v.P = apportion(in.Plant, v.P, mean.P)
		b.minutes[i] = v
		mass := v.times(area[y])
		j, k := y/10*30+x/10, y/60*5+x/60
		b.tens[j] = b.tens[j].plus(mass)
		b.degrees[k] = b.degrees[k].plus(mass)
	}
	for i, v := range b.tens {
		b.tens[i] = v.times(1 / g.cellArea(float64(in.Row+i/30*10), 10))
	}
	for i, v := range b.degrees {
		b.degrees[i] = v.times(1 / g.cellArea(float64(in.Row+i/5*60), 60))
	}
	if !finite(b.all.H) || !finite(in.Snow*parentArea) || !finite(in.Plant*parentArea) {
		return nil, fmt.Errorf("parent volume is not representable")
	}
	return b, nil
}

// If no cell has positive suitability, retain the input stock by equal
// density. Do not silently discard inventory from a mismatched source mask.
func apportion(total, weight, mean float64) float64 {
	if mean == 0 {
		return total
	}
	return total * (weight / mean)
}

func (w *World) parent(r, c int) (*ledger, error) {
	if r < 0 || r >= Height || c < 0 || c >= Width {
		return nil, fmt.Errorf("gridscale: minute [%d,%d] outside the globe", r, c)
	}
	b := w.blocks[slot(r, c)]
	if b == nil {
		return nil, fmt.Errorf("gridscale: missing parent [%d,%d] for minute [%d,%d]", r/300*300, c/300*300, r, c)
	}
	return b, nil
}

func (b *ledger) minute(r, c int) Values { return b.minutes[(r%300)*300+c%300] }

// Level reads a parent mean (span 300, 60, 10 or 1 minutes) without a stencil.
// The row and column identify any minute inside that parent.
func (w *World) Level(r, c, span int) (Level, error) {
	b, err := w.parent(r, c)
	if err != nil {
		return Level{}, err
	}
	return b.level(r, c, span, w.geometry)
}

func (b *ledger) level(r, c, span int, g geometry) (Level, error) {
	source := "Terrain-data area-weighted mean; snow and vegetation allocated by rule"
	var v Values
	switch span {
	case 300:
		v, source = b.all, "Terrain-data area-weighted mean; snow and vegetation supplied by the parent cell"
	case 60:
		v = b.degrees[(r%300)/60*5+(c%300)/60]
	case 10:
		v = b.tens[(r%300)/10*30+(c%300)/10]
	case 1:
		v, source = b.minute(r, c), "1-arcminute effective elevation; snow and vegetation allocated by rule"
	default:
		return Level{}, fmt.Errorf("gridscale: parent span must be 300, 60, 10 or 1 minute")
	}
	return g.level(int64(r/span), int64(c/span), float64(span), v, source), nil
}

func (w *World) Patch(r, c int) (*Patch, error) {
	b, err := w.parent(r, c)
	if err != nil {
		return nil, err
	}
	p := &Patch{Version: w.geometry.version, Source: w.ref.copy(), Row: r, Col: c}
	var neighbours [5][5]Values
	var heights tensor
	for j := range neighbours {
		for i := range neighbours[j] {
			y, x := max(0, min(Height-1, r+j-2)), wrap(c+i-2)
			b, err := w.parent(y, x)
			if err != nil {
				return nil, fmt.Errorf("gridscale: stencil for [%d,%d]: %w", r, c, err)
			}
			v := b.minute(y, x)
			neighbours[j][i], heights[j][i] = v, v.H
		}
	}
	var poles [2]float64
	if r == 0 || r == Height-1 {
		// A pole is shared by the entire longitude ring, not just this crop.
		// Refuse incomplete coverage rather than guessing a pole constant.
		for x := 0; x < Width; x += ParentMinutes {
			b, err := w.parent(r, x)
			if err != nil {
				return nil, fmt.Errorf("gridscale: incomplete polar ring: %w", err)
			}
			for minute := x; minute < x+ParentMinutes; minute++ {
				poles[r/(Height-1)] += b.minute(r, minute).H / Width
			}
		}
	}
	p.Surface = *fit(heights, r, poles)
	for i, span := range parentSpans {
		p.Parents[i], _ = b.level(r, c, span, w.geometry)
	}
	for i := range p.Nodes {
		y, x := i>>1, i&1
		if r+y == 0 || r+y == Height {
			continue
		}
		// All four patches meeting at this node see the same four stocks.
		// Use the common floor so each cell's unspent stock is non-negative.
		a, b, c, d := neighbours[y+1][x+1], neighbours[y+1][x+2], neighbours[y+2][x+1], neighbours[y+2][x+2]
		p.Nodes[i] = Stocks{S: min(a.S, b.S, c.S, d.S), P: min(a.P, b.P, c.P, d.P)}
	}
	v := p.averageStocks(0, 0, 1, 1)
	minute := p.Parents[3].Mean
	p.Correction = Stocks{S: minute.S - v.S, P: minute.P - v.P}
	return p, nil
}

// Ask reads the immutable snapshot; it never advances the engine or chooses a
// seal. The caller selects the correct snapshot before querying.
func (w *World) Ask(lat, lon, scale float64) (Result, error) {
	a, err := Locate(lat, lon)
	if err != nil {
		return Result{}, err
	}
	p, err := w.Patch(a.Row, a.Col)
	if err != nil {
		return Result{}, err
	}
	return p.Query(lat, lon, scale)
}
