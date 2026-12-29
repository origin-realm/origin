package runoff

import (
	"fmt"
	"math"
	"slices"
)

// WithBareTerminalEvaporation enables evaporation from opening liquid at a
// single exposed bare-land point with no proved outlet. The host still has to
// quote demand and debit cooling from that point's own bare-land heat account.
// The result changes neither the checked source geometry nor the D0 state.
// The caller must bind this policy separately in its versioned world recipe.
// A static table preserves old terminal ponds and recognizes verified inland
// ponds. An unknown pool created only by removing a route is not a new pond.
//
// Evaporation is an outlet of real terminal lakes (USGS,
// https://pubs.usgs.gov/pp/0750d/report.pdf#page=192). This rule is not a
// lake footprint or thermal model. A bare point at a shoreline with no proved
// outward head can still evaporate locally; it does not get a marine route.
func WithBareTerminalEvaporation(b RunoffBinding) (RunoffBinding, error) {
	if b.SourceSHA256 == "" || len(b.Graph.Nodes) == 0 ||
		b.Graph.Rows <= 0 || b.Graph.Cols < 2 || b.Graph.Rows > math.MaxInt/b.Graph.Cols {
		return RunoffBinding{}, fmt.Errorf("runoff: bare terminal evaporation needs a checked source mesh")
	}
	b.Graph.Nodes = slices.Clone(b.Graph.Nodes)
	for i := range b.Graph.Nodes {
		node := &b.Graph.Nodes[i]
		if !node.Exposed || node.Surface != BareLandSurface || len(node.Members) != 1 ||
			node.Next != nil || node.Exit != nil || node.CapacityKg != nil {
			continue
		}
		if b.Drainage != nil {
			at := b.Drainage.index(int32(node.ID))
			if at < 0 || !b.Drainage.entries[at].pond() {
				continue
			}
		}
		point := node.Members[0]
		if point.Surface != BareLandSurface || !point.ElevationKnown || point.AreaM2 <= 0 || point.CellID < 0 {
			continue
		}
		owner, exists := b.Graph.PointNode[point.ID]
		if !exists || owner != node.ID || node.MeshID != point.ID ||
			point.Row < 0 || point.Row >= b.Graph.Rows || point.Col < 0 || point.Col >= b.Graph.Cols ||
			point.ID != point.Row*b.Graph.Cols+point.Col {
			return RunoffBinding{}, fmt.Errorf("runoff: bare terminal %d lacks its original source point", node.ID)
		}
		node.MayEvaporate = true
	}
	return b, nil
}
