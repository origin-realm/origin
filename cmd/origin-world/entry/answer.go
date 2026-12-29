package entry

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// answer is only called on a verified cut. Live After callbacks publish state,
// not a six-field answer or an assertion that the live cut has been verified.
func answer(w pack.World, h timeline.History, r Request, _ string) (Row, error) {
	end := len(h.States) - 1
	at := end
	if r.At != nil {
		at = *r.At
	}
	if at < 0 || at > end {
		return nil, bad(fmt.Sprintf("This history reaches only step %d; choose a submitted step", end))
	}
	quantities, err := answerKeys(w, r.Keys)
	if err != nil {
		return nil, err
	}
	now, err := newAnswerProjection(w, h.States[at], r)
	if err != nil {
		return nil, err
	}
	place := now.place
	prior := map[int]answerProjection{}
	probes := probeSources(w, h, at, place, quantities)
	values := make([]Row, 0, len(quantities))
	finer := now.finerGroups()
	tab := now.tableGroups()
	cellValues, cellPrior, cellSteps := map[string][]any{}, map[string][]any{}, map[string]int{}
	cellProvenance := map[string]Row{}
	for _, q := range quantities {
		v := now.quantity(q)
		f := provenanceAt(q, place)
		row := Row{"key": q.Key, "value": v, "unit": q.Unit, "how": nil}
		presentProvenance(row, w, f, auditProvenance(w, q, f, place, probes), place)
		if tab != nil {
			cellValues[q.Key] = now.groupValues(q, tab)
			table := place
			table.level = place.table
			f := provenanceAt(q, table)
			cell := Row{"key": q.Key, "how": nil}
			presentProvenance(cell, w, f, auditProvenance(w, q, f, table, probes), table)
			cellProvenance[q.Key] = cell
		}
		sample, prev, note := sampleSteps(w, q, at)
		if sample >= 0 {
			row["sample_step"] = sample
		}
		if prev >= 0 {
			if _, ok := prior[prev]; !ok {
				p, err := newAnswerProjection(w, h.States[prev], r)
				if err != nil && !errors.Is(err, missingAnswerPlace) {
					return nil, err
				}
				if err != nil || p.place.level != place.level {
					p = answerProjection{}
				}
				prior[prev] = p
			}
			p := prior[prev]
			before := p.quantity(q)
			if v != nil && before != nil {
				moment := answerMoment(w, prev)
				moment["value"] = before
				row["prev"] = moment
				if a, ok := number(v); ok {
					if b, ok := number(before); ok {
						row["delta"] = finite(a - b)
					}
				}
			}
			if tab != nil {
				cellPrior[q.Key], cellSteps[q.Key] = p.valuesAligned(q, tab), prev
			}
		}
		if note != "" {
			row["prev_note"] = note
		}
		if f := now.reconcile(q, v, finer); f != nil {
			row["finer"] = f
		}
		values = append(values, row)
	}
	row := Row{
		"type": "answer", "at": answerMoment(w, at), "where": nil, "level": nil,
		"values": values, "head": end, "verified": true, "checks": now.checks(), "picture": w.View != nil,
	}
	if space := now.topology(); space != nil {
		row["space"] = space
	}
	if place.id != "" {
		row["where"], row["where_name"] = place.id, place.name
	}
	if place.level >= 0 {
		row["level"] = place.space.Levels[place.level].ID
	}
	if tab != nil {
		row["cells"] = Row{
			"level": place.space.Levels[place.table].ID, "ids": tab.ids,
			"values": cellValues, "prev": cellPrior, "prev_steps": cellSteps, "provenance": cellProvenance,
		}
	}
	position, digest, digestScope, digestPosition := answerAnchor(h, at)
	row["position"], row["digest"], row["digest_scope"], row["digest_position"] = position, digest, digestScope, digestPosition
	if _, hasScene := now.view["atlas_scene"].(pack.PerspectiveScene); w.StepIntent != nil || hasScene {
		row["history_digest"] = h.Digest // Same replay as the answer, independent of the position digest.
	}
	return row, nil
}

func answerKeys(w pack.World, keys string) ([]pack.Quantity, error) {
	qs := w.Quantities()
	if keys == "" {
		return qs, nil
	}
	want := map[string]bool{}
	for _, k := range strings.Split(keys, ",") {
		if k == "" || want[k] {
			return nil, bad("Use --keys to list unique quantity keys, separated by commas.")
		}
		want[k] = true
	}
	out := make([]pack.Quantity, 0, len(want))
	for _, q := range qs {
		if want[q.Key] {
			out = append(out, q)
			delete(want, q.Key)
		}
	}
	if len(want) != 0 {
		return nil, bad("This world has no quantity with that key; use list to see the quantity keys.")
	}
	return out, nil
}

func answerAnchor(h timeline.History, at int) (position int, digest, scope string, digestPosition int) {
	position = 1
	for _, event := range h.Events {
		if event.Step > at {
			break
		}
		position, digest = event.Position, ""
		if event.Kind == "step" {
			digest = event.Digest
		}
	}
	if at == len(h.States)-1 {
		return position, h.Digest, "position", position
	}
	if digest != "" {
		return position, digest, "position", position
	}
	// Fork Event.Digest is the parent proof, not the child's fingerprint.
	// Genesis likewise has no standalone proof in the public History API.
	digestPosition = 1
	if len(h.Events) > 0 {
		digestPosition = h.Events[len(h.Events)-1].Position
	}
	return position, h.Digest, "history", digestPosition
}

func answerMoment(w pack.World, step int) Row {
	c := pack.Clock{}
	if w.Declaration != nil && w.Declaration.Clock != nil {
		c = *w.Declaration.Clock
	}
	unit := c.Unit
	if unit == "" {
		unit = "step"
	}
	out := Row{"step": step, "name": fmt.Sprintf("At %d %s", step, unit)}
	start, anchored := c.Start()
	if !anchored || (step > 0 && c.Seconds > math.MaxInt64/int64(step)) {
		return out
	}
	elapsed := int64(step) * c.Seconds
	if start.Unix() > math.MaxInt64-elapsed {
		return out
	}
	moment := time.Unix(start.Unix()+elapsed, int64(start.Nanosecond())).UTC()
	if moment.Year() < 0 || moment.Year() > 9999 {
		return out
	}
	out["time"] = moment.Format(time.RFC3339Nano)
	out["name"] = moment.Format("2006-01-02 15:04:05 UTC")
	return out
}

func sampleSteps(w pack.World, q pack.Quantity, at int) (sample, prev int, note string) {
	if q.Every == 0 {
		return at, at - 1, ""
	}
	if w.Declaration == nil || w.Declaration.Clock == nil || w.Declaration.Clock.Seconds <= 0 {
		return -1, -1, "No seconds-per-step value is declared; cannot locate the previous moment."
	}
	seconds := w.Declaration.Clock.Seconds
	if q.Every%seconds != 0 {
		return -1, -1, "The quantity's step interval does not align with whole ledger steps; cannot locate the previous moment."
	}
	stride := q.Every / seconds
	sample = int(int64(at) / stride * stride)
	prev = -1
	if int64(sample) >= stride {
		prev = sample - int(stride)
	}
	return sample, prev, ""
}

func provenanceAt(q pack.Quantity, place answerSelection) pack.Provenance {
	if place.level < 0 {
		if len(q.From) > 0 {
			return q.From[0]
		}
		return pack.Provenance{}
	}
	for _, p := range q.From {
		if p.To == "" || place.level <= findLevel(place.space, p.To) {
			return p
		}
	}
	if len(q.From) != 0 {
		return pack.Provenance{How: "none"}
	}
	return pack.Provenance{}
}

func finite(n float64) any {
	if math.IsInf(n, 0) || math.IsNaN(n) {
		return nil
	}
	return n
}

func number(v any) (float64, bool) {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case float32:
		n = float64(x)
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case int32:
		n = float64(x)
	case uint:
		n = float64(x)
	case uint64:
		n = float64(x)
	case uint32:
		n = float64(x)
	case json.Number:
		var err error
		n, err = x.Float64()
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return n, finite(n) != nil
}
