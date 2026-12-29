package entry

import (
	"bytes"
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
)

type answerSelection struct {
	space        *pack.Space
	level, table int
	id, name     string
	nodes        []int
}

var missingAnswerPlace = bad("This world has no such place at this moment.")

func answerPlace(w pack.World, space *pack.Space, r Request) (answerSelection, error) {
	p := answerSelection{space: space, level: -1, table: -1}
	if p.space == nil || len(p.space.Levels) == 0 {
		if r.Level != "" || r.Where != "" {
			return p, bad("This world has no selectable place or level.")
		}
		return p, nil
	}
	asked := 0
	if r.Level != "" {
		asked = findLevel(p.space, r.Level)
		if asked < 0 {
			return p, bad("This world has no such level.")
		}
	}
	if p.space.Kind != "net" {
		if r.Where != "" && w.Point == nil {
			return p, bad("This world has no selectable place.")
		}
		p.level, p.id, p.name = asked, r.Where, r.Where
		return p, nil
	}
	p.id = r.Where
	if p.id == "" {
		p.id = p.space.Levels[0].ID
	}
	for i, level := range p.space.Levels {
		for j, node := range p.space.Nodes {
			if p.space.CellID(node, i) == p.id {
				p.nodes = append(p.nodes, j)
				if i == len(p.space.Levels)-1 {
					p.name, _ = node["name"].(string)
				}
			}
		}
		if len(p.nodes) != 0 || (i == 0 && p.id == level.ID) {
			p.level = i
			if i == 0 {
				p.name = level.Name
			}
			break
		}
	}
	if p.level < 0 {
		return p, missingAnswerPlace
	}
	if r.Level != "" && asked < p.level {
		return p, bad("The selected place is more fine-grained than the selected level; choose a different place or level.")
	}
	if p.name == "" {
		p.name = p.id
	}
	if r.Level != "" {
		p.table = asked
	}
	return p, nil
}

func findLevel(space *pack.Space, id string) int {
	for i, level := range space.Levels {
		if level.ID == id {
			return i
		}
	}
	return -1
}

type answerProjection struct {
	w           pack.World
	place       answerSelection
	view        map[string]any
	point       map[string]any
	cells       map[string][]any
	movingSpace bool
}

func readView(w pack.World, state []byte) (map[string]any, error) {
	if w.View == nil {
		return map[string]any{}, nil
	}
	return w.View(bytes.Clone(state))
}

func newAnswerProjection(w pack.World, state []byte, r Request) (answerProjection, error) {
	p := answerProjection{w: w}
	view, err := readView(w, state)
	if err != nil {
		return p, err
	}
	p.view = view
	var declared *pack.Space
	if w.Declaration != nil {
		declared = w.Declaration.Space
	}
	space, moving, err := declared.At(view["space"])
	if err != nil {
		return p, err
	}
	p.movingSpace = moving
	place, err := answerPlace(w, space, r)
	p.place = place
	if err != nil {
		return p, err
	}
	switch {
	case place.isNet() && w.Cells != nil:
		p.cells, err = w.Cells(bytes.Clone(state))
		if err != nil {
			return p, err
		}
		for key, cells := range p.cells {
			if len(cells) != len(place.space.Nodes) {
				return p, fmt.Errorf("Quantity %s has a different number of fine cells and network nodes", key)
			}
		}
	case !place.isNet() && place.level >= 0 && w.Point != nil:
		level := place.space.Levels[place.level].ID
		p.point, err = w.Point(bytes.Clone(state), place.id, level)
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

func (p answerProjection) topology() Row {
	if !p.movingSpace {
		return nil
	}
	return Row{
		"nodes": append([]map[string]any{}, p.place.space.Nodes...),
		"links": append([][]any{}, p.place.space.Links...),
	}
}

func (p answerSelection) isNet() bool {
	return p.space != nil && p.space.Kind == "net"
}

// answerState is also used by After. It does not infer any provenance or
// verification: it only merges deterministic top-level values into a view.
func answerState(w pack.World, state []byte) (map[string]any, error) {
	if w.Declaration == nil || w.Declaration.Space == nil || w.Declaration.Space.Kind != "net" {
		return readView(w, state)
	}
	p, err := newAnswerProjection(w, state, Request{})
	if err != nil {
		return nil, err
	}
	view := make(map[string]any, len(p.view))
	for k, v := range p.view {
		view[k] = v
	}
	if p.cells != nil {
		view["cells"] = p.cells
	}
	if space := p.topology(); space != nil {
		view["space"] = space
	}
	for _, q := range w.Quantities() {
		view[q.Key] = p.quantity(q)
	}
	return view, nil
}

func scalar(v any) any {
	switch v := v.(type) {
	case string:
		return v
	case bool:
		return v
	default:
		if _, ok := number(v); ok {
			return v
		}
		return nil
	}
}

func (p answerProjection) quantity(q pack.Quantity) any {
	if provenanceAt(q, p.place).How == "none" {
		return nil
	}
	if p.place.isNet() {
		return p.aggregate(q, p.place.nodes, p.place.level)
	}
	if p.w.Point != nil && p.place.level >= 0 {
		return scalar(p.point[q.Key])
	}
	if p.place.level > 0 {
		return nil // No point projection: a coarse scalar is not a finer reading.
	}
	return scalar(p.view[q.Key])
}

func (p answerProjection) aggregate(q pack.Quantity, nodes []int, level int) any {
	cells, ok := p.cells[q.Key]
	if !ok || len(nodes) == 0 {
		return nil
	}
	if level == len(p.place.space.Levels)-1 {
		return scalar(cells[nodes[0]])
	}
	if q.Up != "sum" && (q.Up != "mean" || q.Weight != "") {
		return nil
	}
	sum := 0.0
	for _, i := range nodes {
		n, ok := number(cells[i])
		if !ok {
			return nil
		}
		sum += n
	}
	if q.Up == "mean" {
		sum /= float64(len(nodes))
	}
	return finite(sum)
}

type answerGroups struct {
	level int
	ids   []string
	nodes [][]int
}

func (p answerProjection) groups(level int) *answerGroups {
	groups := &answerGroups{level: level, ids: []string{}}
	index := map[string]int{}
	for _, i := range p.place.nodes {
		id := p.place.space.CellID(p.place.space.Nodes[i], level)
		j, seen := index[id]
		if !seen {
			j = len(groups.ids)
			index[id] = j
			groups.ids = append(groups.ids, id)
			groups.nodes = append(groups.nodes, nil)
		}
		groups.nodes[j] = append(groups.nodes[j], i)
	}
	return groups
}

func (p answerProjection) finerGroups() *answerGroups {
	if !p.place.isNet() || p.place.level+1 >= len(p.place.space.Levels) {
		return nil
	}
	return p.groups(p.place.level + 1)
}

func (p answerProjection) tableGroups() *answerGroups {
	if !p.place.isNet() || p.place.table < 0 {
		return nil
	}
	return p.groups(p.place.table)
}

func (p answerProjection) groupValues(q pack.Quantity, groups *answerGroups) []any {
	values := make([]any, len(groups.ids))
	place := p.place
	place.level = groups.level
	if provenanceAt(q, place).How != "none" {
		for i, nodes := range groups.nodes {
			values[i] = p.aggregate(q, nodes, groups.level)
		}
	}
	return values
}

func (p answerProjection) valuesAligned(q pack.Quantity, current *answerGroups) []any {
	values := make([]any, len(current.ids))
	previous := p.tableGroups()
	if previous == nil {
		return values
	}
	byID := make(map[string]any, len(previous.ids))
	oldValues := p.groupValues(q, previous)
	for i, id := range previous.ids {
		byID[id] = oldValues[i]
	}
	for i, id := range current.ids {
		values[i] = byID[id]
	}
	return values
}

func (p answerProjection) reconcile(q pack.Quantity, current any, finer *answerGroups) Row {
	value, ok := number(current)
	if !ok || finer == nil || (q.Up != "sum" && q.Up != "mean") {
		return nil
	}
	place := p.place
	place.level = finer.level
	if provenanceAt(q, place).How == "none" {
		return nil
	}
	total := 0.0
	for _, group := range finer.nodes {
		n, ok := number(p.aggregate(q, group, finer.level))
		if !ok {
			return nil
		}
		if q.Up == "mean" {
			n *= float64(len(group))
		}
		total += n
	}
	row := Row{"level": p.place.space.Levels[finer.level].ID, "n": len(finer.ids)}
	if q.Up == "mean" {
		total /= float64(len(p.place.nodes))
		row["mean"] = finite(total)
	} else {
		row["sum"] = finite(total)
	}
	row["diff"] = finite(total - value)
	return row
}

func (p answerProjection) checks() []Row {
	out := []Row{}
	if p.w.Declaration == nil {
		return out
	}
	for _, c := range p.w.Declaration.Checks {
		row := Row{"key": c.Key, "value": nil, "equals": c.Equals, "unit": c.Unit}
		if value, ok := number(p.view[c.Key]); ok {
			row["value"], row["diff"], row["ok"] = value, finite(value-c.Equals), value == c.Equals
		}
		out = append(out, row)
	}
	return out
}
