package entry

import (
	"errors"
	"math"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type bundleFrame struct {
	World      bundleWorld       `json:"world"`
	At         int               `json:"at"`
	Leaf       bundleReading     `json:"leaf"`
	Candidate  *bundleCandidate  `json:"candidate,omitempty"`
	Parent     *bundleReading    `json:"parent,omitempty"`
	Comparison *bundleComparison `json:"comparison,omitempty"`
}

type bundleWorld struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Quantities []pack.Metric `json:"quantities"`
}

type bundleReading struct {
	Name   string             `json:"name"`
	Head   int                `json:"head"`
	Values map[string]float64 `json:"values"`
}

type bundleCandidate struct {
	Name string `json:"name"`
	Head int    `json:"head"`
	Cut  *int   `json:"cut,omitempty"`
}

type bundleComparison struct {
	Type          string                 `json:"type"`
	World         string                 `json:"world"`
	History       string                 `json:"history"`
	Head          int                    `json:"head"`
	Comparisons   []bundleDifferences    `json:"comparisons"`
	Observation   *comparisonObservation `json:"observation,omitempty"`
	Research      *researchReading       `json:"research,omitempty"`
	PublicChanges []string               `json:"public_changes,omitempty"`
}

type bundleDifferences struct {
	Other      string        `json:"other"`
	Through    int           `json:"through"`
	First      *int          `json:"first"`
	FirstEvent *int          `json:"first_event"`
	Rows       []bundleDelta `json:"rows"`
}

type bundleDelta struct {
	Step  int                `json:"step"`
	Delta map[string]float64 `json:"delta"`
}

func (b *WorldBundle) hasFrame(at int, pair bool) bool {
	return at >= 0 && at < len(b.leaf.states) && (!pair || b.parent != nil && at < len(b.parent.states))
}

func (b *WorldBundle) frame(at int, pair bool) (bundleFrame, error) {
	if !b.hasFrame(at, pair) {
		return bundleFrame{}, errors.New("no carried frame at this boundary")
	}
	world := bundleWorld{ID: b.world.ID, Name: b.world.Name, Quantities: bundleMetrics(b.world)}
	leaf, err := b.reading(b.leaf, world.Quantities, at)
	if err != nil {
		return bundleFrame{}, err
	}
	frame := bundleFrame{World: world, Leaf: leaf, At: at}
	if b.parent != nil {
		frame.Candidate = &bundleCandidate{Name: b.parent.stamp.Name, Head: b.parent.stamp.Head}
	}
	if !pair {
		return frame, nil
	}
	parent, err := b.reading(*b.parent, world.Quantities, at)
	if err != nil {
		return bundleFrame{}, err
	}
	frame.Parent = &parent
	// An aligned read can show both frames without disclosing a later fork.
	if at >= b.cut {
		frame.Candidate.Cut = &b.cut
	}
	if at > b.cut {
		frame.Comparison = b.compare(at, world.Quantities)
	}
	return frame, nil
}

func bundleMetrics(w pack.World) []pack.Metric {
	metrics := make([]pack.Metric, 0, len(w.Metrics))
	for _, m := range w.Metrics {
		if !comparisonToken(m.Key) {
			continue
		}
		if !comparisonLabelPart(m.Name) {
			m.Name = m.Key
		}
		if !comparisonLabelPart(m.Unit) {
			m.Unit = ""
		}
		metrics = append(metrics, m)
	}
	return metrics
}

func (b *WorldBundle) reading(book worldBundleBook, metrics []pack.Metric, at int) (bundleReading, error) {
	view, err := answerState(b.world, book.states[at])
	if err != nil {
		return bundleReading{}, err
	}
	result := bundleReading{Name: book.stamp.Name, Head: book.stamp.Head, Values: map[string]float64{}}
	for _, metric := range metrics {
		if value, ok := number(view[metric.Key]); ok && !math.IsNaN(value) && !math.IsInf(value, 0) {
			result.Values[metric.Key] = value
		}
	}
	return result, nil
}

func (b *WorldBundle) readPrefix(name string, at int) (timeline.History, string, error) {
	var book worldBundleBook
	switch {
	case name == b.leaf.stamp.Name:
		book = b.leaf
	case b.parent != nil && name == b.parent.stamp.Name:
		book = *b.parent
	default:
		return timeline.History{}, "", errors.New("no such carried comparison side")
	}
	digest, err := book.committed.PrefixDigest(at)
	if err != nil {
		return timeline.History{}, "", err
	}
	return book.committed.History(), digest, nil
}

func (b *WorldBundle) compare(at int, metrics []pack.Metric) *bundleComparison {
	r := Request{History: b.parent.stamp.Name, Other: b.leaf.stamp.Name, At: &at}
	var result *bundleComparison
	if err := compareNativeProposal(b.world, r, true, b.readPrefix, func(row Row, changes []string) error {
		pairs, ok := row["comparisons"].([]Row)
		if !ok || len(pairs) != 1 {
			return nil
		}
		pair := pairs[0]
		first, _ := pair["first"].(*int)
		firstEvent, _ := pair["first_event"].(*int)
		observed, _ := row["observation"].(*comparisonObservation)
		research, _ := row["research"].(*researchReading)
		rows, _ := pair["rows"].([]Row)
		kept := make([]bundleDelta, 0, min(len(rows), maxComparisonAmountSteps+1))
		for _, row := range rows[max(0, len(rows)-maxComparisonAmountSteps-1):] {
			step, _ := row["step"].(int)
			deltas, _ := row["delta"].(map[string]float64)
			approved := make(map[string]float64)
			for _, m := range metrics {
				if value, ok := deltas[m.Key]; ok && !math.IsInf(value, 0) && !math.IsNaN(value) {
					approved[m.Key] = value
				}
			}
			kept = append(kept, bundleDelta{Step: step, Delta: approved})
		}
		result = &bundleComparison{Type: "comparison", World: b.world.ID, History: r.History, Head: at,
			Comparisons: []bundleDifferences{{Other: r.Other, Through: at, First: first, FirstEvent: firstEvent, Rows: kept}},
			Observation: observed, Research: research, PublicChanges: changes,
		}
		return nil
	}); err != nil {
		return nil
	}
	return result
}
