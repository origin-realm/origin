package runoff

import (
	"fmt"
	"math"
	"math/bits"
)

// RunoffOrigin is the support that made a new liquid parcel (not the cell
// it happened to fall into). Bare land uses IceSupportID=-1. New grounded and
// shelf water belong only to their own D0-resolved fixed-ice source support.
type RunoffOrigin struct {
	CellID       int
	Surface      TerrainSurface
	IceSupportID int
}

type RunoffInput struct {
	From   RunoffOrigin
	Parcel Liquid
}

type intakePoint struct {
	plan int
	area int64
}

type originIntake struct {
	points []intakePoint
	area   int64
}

// TerrainIntake binds currently generated runoff to actual source points in
// SpillEngine plan order. It may not be used to move any existing stock from
// another run, or to distribute a wet node's deposits over neighboring land.
type TerrainIntake struct {
	planCount int
	byOrigin  map[RunoffOrigin]originIntake
}

// SourceAreaM2 reports the source support that is bound to this intake.
func (t *TerrainIntake) SourceAreaM2(from RunoffOrigin) (int64, bool) {
	if t == nil {
		return 0, false
	}
	group, ok := t.byOrigin[from]
	return group.area, ok
}

func BindTerrainIntake(graph RunoffGraph, iceSupportByRaw []int32) (*TerrainIntake, error) {
	if graph.Rows <= 0 || graph.Cols < 2 || len(iceSupportByRaw)%graph.Cols != 0 ||
		len(iceSupportByRaw)/graph.Cols != graph.Rows {
		return nil, fmt.Errorf("runoff: raw ice-support labels do not cover the terrain grid")
	}
	intake := &TerrainIntake{planCount: len(graph.Nodes), byOrigin: make(map[RunoffOrigin]originIntake)}
	seen := make([]bool, len(iceSupportByRaw))
	for i, node := range graph.Nodes {
		for _, point := range node.Members {
			if point.ID < 0 || point.ID >= len(seen) || seen[point.ID] || point.AreaM2 <= 0 || point.CellID < 0 {
				return nil, fmt.Errorf("runoff: overlapping or absent terrain intake point %d", point.ID)
			}
			seen[point.ID] = true
			support := int(iceSupportByRaw[point.ID])
			switch point.Surface {
			case BareLandSurface:
				if support != -1 {
					return nil, fmt.Errorf("runoff: bare intake overlaps fixed ice at %d", point.ID)
				}
			case GroundedIceSurface, ShelfTopSurface:
				if support < 0 {
					return nil, fmt.Errorf("runoff: fixed ice intake has no source support at %d", point.ID)
				}
			default:
				continue // unknown/lake support is not a dry or ice source of input
			}
			origin := RunoffOrigin{CellID: point.CellID, Surface: point.Surface, IceSupportID: support}
			group := intake.byOrigin[origin]
			if point.AreaM2 > math.MaxInt64-group.area {
				return nil, fmt.Errorf("runoff: source support area overflow at %d", point.ID)
			}
			if n := len(group.points); n > 0 && group.points[n-1].plan == i {
				group.points[n-1].area += point.AreaM2
			} else {
				group.points = append(group.points, intakePoint{plan: i, area: point.AreaM2})
			}
			group.area += point.AreaM2
			intake.byOrigin[origin] = group
		}
	}
	return intake, nil
}

// LocalInputs spreads only new liquid from a named same-day source over its
// own exact raw area as a uniform-input assumption. Integer kilograms are
// assigned by area-prefix differences; signed sensible J travel with mass,
// and the last nonempty parcel receives all remaining J. The terrain still
// chooses every next edge, and each destination belongs to only one plan.
func (t *TerrainIntake) LocalInputs(inputs []RunoffInput) ([]Liquid, error) {
	out := make([]Liquid, t.planCount)
	for _, input := range inputs {
		group, ok := t.byOrigin[input.From]
		if !ok || !validLiquid(input.Parcel) {
			return nil, fmt.Errorf("runoff: input is not backed by its raw terrain origin: %+v", input.From)
		}
		if input.Parcel.Kg == 0 {
			continue
		}
		var cumArea, distributed int64
		remaining := input.Parcel
		for _, p := range group.points {
			cumArea += p.area
			next := areaMassPrefix(input.Parcel.Kg, cumArea, group.area)
			if next == distributed {
				continue
			}
			left, share, err := splitLiquid(remaining, next-distributed)
			if err != nil {
				return nil, err
			}
			out[p.plan], err = addLiquid(out[p.plan], share)
			if err != nil {
				return nil, err
			}
			remaining, distributed = left, next
		}
	}
	return out, nil
}

func areaMassPrefix(kg, area, total int64) int64 {
	hi, lo := bits.Mul64(uint64(kg), uint64(area))
	whole, _ := bits.Div64(hi, lo, uint64(total))
	return int64(whole)
}
