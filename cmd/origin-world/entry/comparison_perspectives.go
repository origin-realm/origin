package entry

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
)

const maxPerspectiveSteps = 64
const maxPerspectiveActors = 4
const maxPerspectiveSeen = 4

// comparisonPerspectives is a window ending at the requested step. It never
// scans actor fields from outside the verified pair or discloses actor IDs.
type comparisonPerspectives struct {
	from  int
	found bool
	rows  []comparisonPerspectiveRow
}

type comparisonPerspectiveRow struct {
	At       int                     `json:"at"`
	Parent   []comparisonPublicActor `json:"parent"`
	Child    []comparisonPublicActor `json:"child"`
	Proposed string                  `json:"proposed"`
	Seen     string                  `json:"seen"`
	Result   string                  `json:"result"`
}

type comparisonPublicActor struct {
	id       string
	Label    string                 `json:"label"`
	Proposed string                 `json:"proposed,omitempty"`
	Seen     []comparisonPublicSeen `json:"seen,omitempty"`
	Result   string                 `json:"result,omitempty"`
}

type comparisonPublicSeen struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Kind  string `json:"kind"`
	Unit  string `json:"unit,omitempty"`
}

func newComparisonPerspectives(cut, end int) *comparisonPerspectives {
	from := max(cut+1, end-maxPerspectiveSteps+1)
	return &comparisonPerspectives{from: from, rows: make([]comparisonPerspectiveRow, 0, end-from+1)}
}

func (p *comparisonPerspectives) step(at int, parent, child map[string]any) {
	if at < p.from {
		return
	}
	left, leftGap := publicComparisonActors(at, parent["perspective"])
	right, rightGap := publicComparisonActors(at, child["perspective"])
	p.found = p.found || len(left) > 0 || len(right) > 0
	row := comparisonPerspectiveRow{At: at, Parent: left, Child: right, Proposed: "gap", Seen: "gap", Result: "gap"}

	// Labels are public descriptions, not identity. Only compare records
	// for exactly the same set of eligible native actor IDs. Still show
	// each lane by itself if the two cannot be paired.
	left, right = identifiedPerspectiveActors(left), identifiedPerspectiveActors(right)
	unpairedSeen := len(left) != len(row.Parent) || len(right) != len(row.Child)
	incomplete := leftGap || rightGap
	ids := func(a, b comparisonPublicActor) bool { return a.id == b.id }
	if len(left) > 0 && slices.EqualFunc(left, right, ids) {
		row.Proposed = publicActorDifference(left, right, incomplete, func(a, b comparisonPublicActor) (bool, bool, bool) {
			return a.Proposed != "", b.Proposed != "", a.Proposed == b.Proposed
		})
		row.Seen = publicActorDifference(left, right, incomplete || unpairedSeen, func(a, b comparisonPublicActor) (bool, bool, bool) {
			return len(a.Seen) > 0, len(b.Seen) > 0, slices.EqualFunc(a.Seen, b.Seen, samePublicSeen)
		})
		row.Result = publicActorDifference(left, right, incomplete, func(a, b comparisonPublicActor) (bool, bool, bool) {
			return a.Result != "", b.Result != "", a.Result == b.Result
		})
	}
	p.rows = append(p.rows, row)
}

func identifiedPerspectiveActors(actors []comparisonPublicActor) []comparisonPublicActor {
	for len(actors) > 0 && actors[0].id == "" {
		actors = actors[1:] // Only the attributable records can be paired.
	}
	return actors
}

func publicActorDifference(left, right []comparisonPublicActor, gap bool, compare func(a, b comparisonPublicActor) (aKnown, bKnown, equal bool)) string {
	known := false
	for i, actor := range left {
		a, b, equal := compare(actor, right[i])
		switch {
		case a && b && !equal:
			return "different"
		case a && b:
			known = true
		default:
			gap = true
		}
	}
	if !known {
		return "gap"
	}
	if gap {
		return "partial"
	}
	return "same"
}

func publicComparisonActors(at int, raw any) ([]comparisonPublicActor, bool) {
	var frame pack.PerspectiveFrame
	switch value := raw.(type) {
	case pack.PerspectiveFrame:
		frame = value
	case *pack.PerspectiveFrame:
		if value == nil {
			return nil, true
		}
		frame = *value
	default:
		return nil, true
	}
	if frame.At != at {
		return nil, true
	}
	counts := make(map[string]int, maxPerspectiveActors)
	public := make([]pack.PerspectiveActor, 0, maxPerspectiveActors)
	for _, actor := range frame.Actors {
		if actor.Scope != pack.PerspectivePublic {
			continue
		}
		if len(public) == maxPerspectiveActors {
			return nil, true
		}
		public = append(public, actor)
		counts[actor.ID]++
	}
	var actors []comparisonPublicActor
	gap := false
	for _, actor := range public {
		if !actor.Active {
			continue
		}
		if !publicPerspectiveText(actor.Label) ||
			actor.ID != "" && (counts[actor.ID] != 1 || !comparisonToken(strings.ReplaceAll(actor.ID, ".", "-"))) {
			gap = true
			continue
		}
		reading := comparisonPublicActor{id: actor.ID, Label: actor.Label, Seen: publicComparisonSeen(actor.Seen)}
		// A place or register may report public facts without an actor
		// identity. Do not attribute an action to such a record.
		if actor.ID == "" {
			if len(reading.Seen) > 0 {
				actors = append(actors, reading)
			} else {
				gap = true
			}
			continue
		}
		// An action missing by design is not the actor's choice. In
		// particular, do not substitute a view-level choice or receipt.
		if action := actor.Action; action != nil && action.At == at && publicPerspectiveText(action.Label) {
			reading.Proposed = action.Label
			if publicPerspectiveText(action.Result) {
				reading.Result = action.Result
			}
		}
		actors = append(actors, reading)
	}
	slices.SortStableFunc(actors, func(a, b comparisonPublicActor) int { return strings.Compare(a.id, b.id) })
	return actors, gap
}

func publicComparisonSeen(seen []pack.PerspectiveObservation) []comparisonPublicSeen {
	if len(seen) == 0 || len(seen) > maxPerspectiveSeen {
		return nil
	}
	result := make([]comparisonPublicSeen, 0, len(seen))
	labels := make(map[string]bool, len(seen))
	for _, sight := range seen {
		if !publicPerspectiveText(sight.Label) || labels[sight.Label] || sight.Unit != "" && !publicPerspectiveText(sight.Unit) {
			return nil
		}
		value, kind := publicPerspectiveScalar(sight.Value)
		if kind == "" {
			return nil
		}
		labels[sight.Label] = true
		result = append(result, comparisonPublicSeen{Label: sight.Label, Value: value, Kind: kind, Unit: sight.Unit})
	}
	slices.SortFunc(result, func(a, b comparisonPublicSeen) int { return strings.Compare(a.Label, b.Label) })
	return result
}

func publicPerspectiveText(text string) bool {
	return len(text) <= 64 && comparisonLabelPart(strings.ReplaceAll(text, "·", "-"))
}

func samePublicSeen(a, b comparisonPublicSeen) bool {
	if a.Label != b.Label || a.Unit != b.Unit || a.Kind != b.Kind {
		return false
	}
	if a.Value == b.Value {
		return true
	}
	if a.Kind != "number" {
		return false
	}
	left, leftOK := new(big.Rat).SetString(a.Value)
	right, rightOK := new(big.Rat).SetString(b.Value)
	return leftOK && rightOK && left.Cmp(right) == 0
}

func exactPublicNumber(n json.Number) (string, bool) {
	text := n.String()
	if len(text) == 0 || len(text) > 24 || !strings.ContainsRune("0123456789-", rune(text[0])) || !json.Valid([]byte(text)) {
		return "", false
	}
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(text[i+1:])
		if err != nil || exponent < -324 || exponent > 324 {
			return "", false
		}
	}
	approximate, err := n.Float64()
	return text, err == nil && finite(approximate) != nil
}

func publicPerspectiveScalar(value any) (string, string) {
	if n, ok := value.(json.Number); ok {
		if text, ok := exactPublicNumber(n); ok {
			return text, "number"
		}
		return "", ""
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.String:
		if publicPerspectiveText(v.String()) {
			return v.String(), "text"
		}
	case reflect.Bool:
		return strconv.FormatBool(v.Bool()), "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10), "number"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10), "number"
	case reflect.Float32, reflect.Float64:
		value := v.Float()
		// A JSON integer already decoded into an unsafe binary float
		// may have lost digits. Do not turn it into an exact looking fact.
		limit := float64(1<<53 - 1)
		if v.Kind() == reflect.Float32 {
			limit = 1<<24 - 1
		}
		if finite(value) != nil && math.Abs(value) <= limit {
			return strconv.FormatFloat(value, 'g', -1, v.Type().Bits()), "number"
		}
	}
	return "", ""
}

// NativePerspectiveLines is the same current, public reading as the Atlas,
// rendered at the selected step. JSON retains the rest of the bounded window.
func NativePerspectiveLines(row Row) []string {
	o, _ := row["observation"].(*comparisonObservation)
	if o == nil || len(o.Perspectives) == 0 {
		return nil
	}
	step := o.Perspectives[len(o.Perspectives)-1]
	term := func(status string) string {
		switch status {
		case "same":
			return "Same"
		case "different":
			return "Different"
		case "partial":
			return "Same on verified items; additional gaps remain"
		default:
			return "Insufficient records to compare"
		}
	}
	lines := []string{fmt.Sprintf("Step %d public record: proposed %s; observations recorded %s; outcome %s.", step.At, term(step.Proposed), term(step.Seen), term(step.Result))}
	for _, lane := range []struct {
		name   string
		actors []comparisonPublicActor
	}{{"Parent", step.Parent}, {"Branch", step.Child}} {
		if len(lane.actors) == 0 {
			lines = append(lines, lane.name+": unknown.")
		}
		for _, actor := range lane.actors {
			proposed, result := actor.Proposed, actor.Result
			if proposed == "" {
				proposed = "Unknown"
			}
			if result == "" {
				result = "Unknown"
			}
			seen := make([]string, 0, len(actor.Seen))
			for _, item := range actor.Seen {
				seen = append(seen, strings.TrimSpace(item.Label+" "+item.Value+" "+item.Unit))
			}
			if len(seen) == 0 {
				seen = append(seen, "Unknown")
			}
			lines = append(lines, fmt.Sprintf("%s · %s: proposed %s; recorded observations %s; outcome %s.", lane.name, actor.Label, proposed, strings.Join(seen, ", "), result))
		}
	}
	return lines
}
