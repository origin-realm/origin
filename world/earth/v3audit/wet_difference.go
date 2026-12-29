package v3audit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
)

// Only the error path formats receipts/context. This adds no passing branch,
// budget credit, replay, source quote, or permission to adopt a candidate.
func (a *Auditor) wetDepositFirstDifferenceError(day int64, grid model.Grid, trace v3.Trace, required, submitted []wetstep.Posting) error {
	first := 0
	for first < len(required) && first < len(submitted) && required[first] == submitted[first] {
		first++
	}
	var want, got *wetstep.Posting
	node := -1
	site := -1
	if first < len(required) {
		p := required[first]
		want = &p
		node = p.Node
		site = p.SourceSurfaceID
	}
	if first < len(submitted) {
		p := submitted[first]
		got = &p
		if node < 0 {
			node = p.Node
			site = p.SourceSurfaceID
		}
	}
	context := "no valid source node"
	if node >= 0 && node < len(a.wet.nodes) && node < len(trace.LocalQuote.Nodes) {
		support := a.wet.nodes[node]
		stock := trace.LocalQuote.Nodes[node]
		row, col := -1, -1
		if support.Cell >= 0 && support.Cell < len(grid.Cells) {
			row, col = grid.Cells[support.Cell].Row, grid.Cells[support.Cell].Col
		}
		covered := min(support.AreaM2*900, stock.Column.IceKg)
		context = fmt.Sprintf("cell=%d row=%d col=%d node=%d class=%d area_m2=%d after_local_salt_ice_kg=%d covered_num_kg=%d covered_den_kg_m2=900 floor_covered_m2=%d open_m2=%d after_local_liquid_kg=%d after_local_liquid_j=%s", support.Cell, row, col, node, support.Class, support.AreaM2, stock.Column.IceKg, covered, covered/900, (support.AreaM2*900-covered)/900, stock.Column.LiquidKg, joules(stock.Column.LiquidSensibleJ))
	}
	return fmt.Errorf("V3 audit: wet deposits/affordable open-snow melt differ from actual exposed source law: day=%d first=%d site=%d required_count=%d submitted_count=%d %s required=%+v submitted=%+v", day, first, site, len(required), len(submitted), context, want, got)
}
