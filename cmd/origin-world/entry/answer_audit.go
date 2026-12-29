package entry

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type provenanceResult struct {
	status  string
	reason  string
	sources []string
}

type sourceProbe struct {
	key     string
	changed map[string]bool
	missing string
}

func probeSources(w pack.World, h timeline.History, at int, place answerSelection, quantities []pack.Quantity) []sourceProbe {
	if w.Declaration == nil {
		return nil
	}
	table := place
	if place.table >= 0 {
		table.level = place.table
	}
	var calc []pack.Quantity
	for _, q := range quantities {
		if provenanceAt(q, place).How == "calc" || provenanceAt(q, table).How == "calc" {
			calc = append(calc, q)
		}
	}
	if len(calc) == 0 {
		return nil
	}
	var sources []pack.Source
	for _, s := range w.Declaration.Sources {
		if s.How == "copy" || s.How == "data" || s.File != "" {
			sources = append(sources, s)
		}
	}
	if len(sources) == 0 {
		return nil
	}
	if w.BindSources == nil {
		return []sourceProbe{{missing: "The rule is not connected to a replaceable local data input."}}
	}
	probes := make([]sourceProbe, 0, len(sources))
	for _, source := range sources {
		alternative, err := w.PerturbSource(source.Key)
		if err != nil {
			probes = append(probes, sourceProbe{key: source.Key, missing: "The data has no replaceable local input, or the rule does not accept replacement."})
			continue
		}
		changed, err := probeAnswer(w, alternative, h, at, place, calc)
		if err != nil {
			probes = append(probes, sourceProbe{key: source.Key, missing: "Original or replacement data could not be replayed and projected from ledger events; provenance is unverified."})
			continue
		}
		if !alternative.ObservedSource(source.Key) {
			probes = append(probes, sourceProbe{key: source.Key, missing: "Replay did not observe the rule reading this replacement data from the explicit entry point."})
			continue
		}
		probes = append(probes, sourceProbe{key: source.Key, changed: changed})
	}
	return probes
}

func auditProvenance(w pack.World, q pack.Quantity, f pack.Provenance, place answerSelection, probes []sourceProbe) provenanceResult {
	result := provenanceResult{}
	if f.How != "calc" {
		return result
	}
	for _, probe := range probes {
		switch {
		case probe.missing != "" && result.status != "downgraded":
			result.status, result.reason = "unverified", probe.missing
		case probe.changed[q.Key] && !declaredDependency(w, q, place, probe.key, map[string]bool{}):
			if result.status != "downgraded" {
				result = provenanceResult{status: "downgraded", reason: "Replacing an undeclared dependency changes the result; cannot mark it as computed."}
			}
			result.sources = append(result.sources, probe.key)
		case result.status == "":
			result = provenanceResult{status: "tested", reason: "This replacement revealed no undeclared effects; this does not prove the author's stated calculation process."}
		}
	}
	return result
}

func declaredDependency(w pack.World, q pack.Quantity, place answerSelection, source string, seen map[string]bool) bool {
	if seen[q.Key] {
		return false
	}
	seen[q.Key] = true
	for _, k := range provenanceAt(q, place).Eats {
		if k == source {
			return true
		}
		for _, upstream := range w.Quantities() {
			if upstream.Key == k && declaredDependency(w, upstream, place, source, seen) {
				return true
			}
		}
	}
	return false
}

func presentProvenance(row Row, w pack.World, f pack.Provenance, result provenanceResult, place answerSelection) {
	if f.How == "" || f.How == "none" {
		return
	}
	if result.status == "" {
		result = provenanceResult{status: "author", reason: "Author-declared; the underlying system does not authenticate provenance."}
	}
	audit := Row{"status": result.status, "reason": result.reason}
	if len(result.sources) != 0 {
		audit["sources"] = result.sources
	}
	row["provenance"] = audit
	if result.status == "downgraded" || result.status == "unverified" {
		row["declared_how"] = f.How
		return
	}
	row["how"] = f.How
	if f.By != "" {
		row["by"] = f.By
	}
	if len(f.Eats) == 0 {
		return
	}
	var eats []string
	for _, key := range f.Eats {
		how := ""
		for _, s := range w.Declaration.Sources {
			if s.Key == key {
				how = s.How
			}
		}
		child := place
		if place.isNet() {
			child.level = len(place.space.Levels) - 1
		}
		for _, q := range w.Quantities() {
			if q.Key == key {
				how = provenanceAt(q, child).How
			}
		}
		eats = append(eats, key+":"+how)
	}
	row["eats"] = eats
}

// Replay the admitted sequence in order without writing a counterfactual
// journal. Same-step branches apply their exact recorded changes to the state
// entering that moment; they do not increment the physical clock.
func probeAnswer(w, alternative pack.World, h timeline.History, through int, place answerSelection, qs []pack.Quantity) (map[string]bool, error) {
	worlds := []pack.World{w, alternative}
	states := make([][]byte, len(worlds))
	changed := make(map[string]bool, len(qs))
	for i, rule := range worlds {
		if rule.Initial == nil || rule.Advance == nil || rule.Change == nil {
			return nil, errors.New("missing modern world rules")
		}
		state, err := rule.Initial()
		if err != nil || !json.Valid(state) {
			return nil, errors.New("cannot replay genesis")
		}
		states[i] = bytes.Clone(state)
	}
	if err := probeProjection(worlds, states, place, qs, changed); err != nil {
		return nil, err
	}
	step := 0
	for _, event := range h.Events {
		if event.Step > through {
			break
		}
		switch event.Kind {
		case "step":
			if event.Step != step+1 || !bytes.Equal(h.States[step], states[0]) {
				return nil, errors.New("replay diverged at a committed step")
			}
			step = event.Step
		case "fork":
			if event.Step != step || event.Parent == "" {
				return nil, errors.New("cannot replay a legacy or invalid fork with modern rules")
			}
		default:
			return nil, errors.New("unknown world event")
		}
		for i, rule := range worlds {
			apply := rule.Advance
			if event.Kind == "fork" {
				apply = rule.Change
			}
			state, err := apply(step, bytes.Clone(states[i]), bytes.Clone(event.Payload))
			if err != nil || !json.Valid(state) {
				return nil, errors.New("replay could not apply a committed event")
			}
			states[i] = bytes.Clone(state)
		}
		if err := probeProjection(worlds, states, place, qs, changed); err != nil {
			return nil, err
		}
	}
	if step != through || !bytes.Equal(h.States[step], states[0]) {
		return nil, errors.New("replay diverged at the requested step")
	}
	return changed, nil
}

func probeProjection(worlds []pack.World, states [][]byte, place answerSelection, quantities []pack.Quantity, changed map[string]bool) error {
	r := Request{Where: place.id}
	if place.table >= 0 {
		r.Level = place.space.Levels[place.table].ID
	} else if place.level >= 0 && !place.isNet() {
		r.Level = place.space.Levels[place.level].ID
	}
	base, err := newAnswerProjection(worlds[0], states[0], r)
	if err != nil && !errors.Is(err, missingAnswerPlace) {
		return err
	}
	probe, alternateErr := newAnswerProjection(worlds[1], states[1], r)
	if alternateErr != nil && !errors.Is(alternateErr, missingAnswerPlace) {
		return alternateErr
	}
	if err != nil && alternateErr != nil {
		return nil
	}
	for _, q := range quantities {
		if (err != nil) != (alternateErr != nil) || !reflect.DeepEqual(base.quantity(q), probe.quantity(q)) ||
			(place.isNet() && !reflect.DeepEqual(base.leafValues(q.Key), probe.leafValues(q.Key))) {
			changed[q.Key] = true
		}
	}
	return nil
}

// Probe the children too: offsetting changes must not hide a dependency
// simply because the aggregate stayed the same. Frame order is not identity.
func (p answerProjection) leafValues(key string) map[string]any {
	cells, exists := p.cells[key]
	if !exists {
		return nil
	}
	leaves := make(map[string]any, len(p.place.nodes))
	fine := len(p.place.space.Levels) - 1
	for _, i := range p.place.nodes {
		leaves[p.place.space.CellID(p.place.space.Nodes[i], fine)] = scalar(cells[i])
	}
	return leaves
}
