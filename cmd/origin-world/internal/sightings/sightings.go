package sightings

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/cmd/origin-world/packs/winter"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// WinterSightingsOptions lists the only histories this
// read may open. For each source, only the first history is a discovery
// source; the rest authorize its direct parents in order back to the root.
type WinterSightingsOptions struct {
	Sources   [][]string
	Query     winter.SightingQuery
	Witnesses bool
	Cell      *winter.SightingCell
}

type WinterSightingsReport struct {
	PublicRoot        string               `json:"public_root,omitempty"`
	CollectionSHA256  string               `json:"approved_sha256,omitempty"`
	Rule              string               `json:"rule"`
	Query             winter.SightingQuery `json:"query"`
	Sources           []SightingSource     `json:"sources"`
	Findings          []SightingFinding    `json:"findings"`
	WitnessesIncluded bool                 `json:"witnesses_included"`
	CellInspection    *SightingCellReport  `json:"cell_inspection,omitempty"`
}

type SightingCut struct {
	History string `json:"history"`
	Through int    `json:"through"`
	Digest  string `json:"digest"`
}

type SightingSource struct {
	SightingCut
	Ancestors []SightingCut `json:"ancestors,omitempty"`
}

type SightingProof struct {
	History      string `json:"history"`
	PrefixDigest string `json:"prefix_digest"`
}

type SightingObservation struct {
	winter.MapSighting
	SightingProof
}

type SightingWitness struct {
	SightingProof
	Step      int      `json:"step"`
	Loss      int      `json:"loss"`
	Histories []string `json:"histories"`
}

type SightingFinding struct {
	winter.SightingCell
	From         int                   `json:"from"`
	To           int                   `json:"to"`
	Span         int                   `json:"span"`
	UnvisitedIn  []string              `json:"unvisited_in"`
	Observations []SightingObservation `json:"observations"`
	Witnesses    []SightingWitness     `json:"witnesses,omitempty"`
}

type witnessedCellStep struct {
	winter.SightingCell
	Step int
}

// WinterSightings has no default library, directory scan or writable engine.
// A report is returned only after every selected history and chain verifies.
func WinterSightings(ctx context.Context, engine entry.Engine, opts WinterSightingsOptions) (WinterSightingsReport, error) {
	if err := opts.Query.Validate(); err != nil {
		return WinterSightingsReport{}, invalidSightings(err.Error())
	}
	if err := validateSightingCell(opts.Cell); err != nil {
		return WinterSightingsReport{}, err
	}
	root := filepath.FromSlash(engine.Root)
	collection, err := captureSightingCollection(ctx, engine, opts.Sources)
	if err != nil {
		return WinterSightingsReport{}, err
	}
	return querySightingCollection(ctx, collection, opts.Cell, WinterSightingsReport{
		PublicRoot: root, Query: opts.Query, WitnessesIncluded: opts.Witnesses,
	})
}

func captureSightingCollection(ctx context.Context, engine entry.Engine, selected [][]string) (sightingCollection, error) {
	collection := sightingCollection{Version: sightingsCollectionVersion, World: winter.ID}
	if err := validateSightingSources(selected); err != nil {
		return collection, err
	}
	root := filepath.FromSlash(engine.Root)
	if err := timeline.CheckPortableDirectory(root); err != nil {
		return collection, invalidSightings("--public-root must point to an existing, non-linked absolute local history library")
	}
	if err := timeline.CheckPortableDirectory(filepath.Join(root, winter.ID)); err != nil {
		return collection, invalidSightings("--public-root must contain a regular " + winter.ID + " subdirectory")
	}

	physical := make(map[string]*timeline.Committed)
	sources := slices.Clone(selected)
	slices.SortFunc(sources, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	err := engine.ReadInstalledLineages(ctx, winter.ID, sources, func(names []string, captures []*timeline.Committed) error {
		book := captures[0].History()
		source := SightingSource{SightingCut: sightingCut(names[0], book)}
		for i, ancestor := range captures {
			if previous := physical[names[i]]; previous != nil && !previous.SameSourceCut(ancestor) {
				return invalidSightings("An explicitly selected history changed during verification; retry")
			}
			physical[names[i]] = ancestor
			if i > 0 {
				source.Ancestors = append(source.Ancestors, sightingCut(names[i], ancestor.History()))
			}
		}
		rule, frames, err := winter.ProjectSightingFrames(book.States)
		if err != nil {
			return err
		}
		if collection.Rule != "" && collection.Rule != rule {
			return invalidSightings("The explicitly selected history is not the same built-in winter rule")
		}
		collection.Rule = rule
		proofs, err := sightingProofs(book, names, captures)
		if err != nil {
			return err
		}
		collection.Sources = append(collection.Sources, frozenSightingSource{source, frames, proofs})
		return nil
	})
	return collection, err
}

func querySightingCollection(ctx context.Context, collection sightingCollection, cell *winter.SightingCell, report WinterSightingsReport) (WinterSightingsReport, error) {
	report.Rule = collection.Rule
	report.Sources = []SightingSource{}
	report.Findings = []SightingFinding{}
	if cell != nil {
		report.CellInspection = &SightingCellReport{SightingCell: *cell, Rules: winter.RecognizeSightingRule(collection.Rule)}
	}
	var witnesses map[witnessedCellStep][]SightingWitness
	if report.WitnessesIncluded {
		witnesses = make(map[witnessedCellStep][]SightingWitness)
	}
	for _, frozen := range collection.Sources {
		if err := ctx.Err(); err != nil {
			return WinterSightingsReport{}, err
		}
		name := frozen.History
		report.Sources = append(report.Sources, frozen.SightingSource)
		spans := winter.SearchSightingFrames(frozen.Frames, report.Query)
		if report.CellInspection != nil {
			report.CellInspection.Sources = append(report.CellInspection.Sources, explainSightingSource(frozen, report.Query, *cell, spans))
		}
		for _, span := range spans {
			if cell != nil && span.SightingCell != *cell {
				continue
			}
			first, last := span.Observations[0], span.Observations[len(span.Observations)-1]
			finding := SightingFinding{
				SightingCell: span.SightingCell, From: first.ForStep, To: last.ForStep, Span: len(span.Observations),
				UnvisitedIn: []string{name}, Observations: make([]SightingObservation, 0, len(span.Observations)),
			}
			for _, sample := range span.Observations {
				finding.Observations = append(finding.Observations, SightingObservation{sample, frozen.Proofs[sample.ObservedAt]})
			}
			report.Findings = append(report.Findings, finding)
		}
		if report.WitnessesIncluded {
			addSightingWitnesses(witnesses, name, frozen.Frames, frozen.Proofs, report.Query)
		}
	}
	report.Findings = mergeSightingFindings(report.Findings)
	if report.WitnessesIncluded {
		for i := range report.Findings {
			finding := &report.Findings[i]
			for step := finding.From; step <= finding.To; step++ {
				finding.Witnesses = append(finding.Witnesses, witnesses[witnessedCellStep{finding.SightingCell, step}]...)
			}
		}
	}
	return report, ctx.Err()
}

func invalidSightings(message string) error {
	return nativeio.Problem{Code: "invalid", Message: message, Next: "Use sightings --help to learn how to select public original histories."}
}

func validateSightingSources(sources [][]string) error {
	if len(sources) == 0 {
		return invalidSightings("Provide at least one --source history ID[,direct parent ID,more distant ancestor ID]; histories are not searched automatically")
	}
	selected := map[string]bool{}
	for _, names := range sources {
		if len(names) == 0 || selected[names[0]] {
			return invalidSightings("Each --source must explicitly select a unique original history")
		}
		selected[names[0]] = true
		seen := map[string]bool{}
		for _, name := range names {
			if !nativeio.ValidName(name) || seen[name] {
				return invalidSightings("--source accepts only unique local history IDs; parent chains must be ordered from nearest to farthest")
			}
			seen[name] = true
		}
	}
	return nil
}

func sightingCut(name string, book timeline.History) SightingCut {
	return SightingCut{History: name, Through: len(book.States) - 1, Digest: book.Digest}
}

// At a fork's own physical boundary the guide map is unchanged: only the next
// action changes. Attribute the map and the already completed step to the
// history that actually reached this boundary, not every descendant copy.
func sightingProofs(book timeline.History, names []string, captures []*timeline.Committed) ([]SightingProof, error) {
	origin := make(map[string]*timeline.Committed, len(names))
	for i, name := range names {
		origin[name] = captures[i]
	}
	var inherited []timeline.Event
	for _, event := range book.Events {
		if event.Kind == "fork" {
			inherited = append(inherited, event)
		}
	}
	proofs := make([]SightingProof, len(book.States))
	for at := range proofs {
		name := names[0]
		if len(inherited) > 0 && at <= inherited[0].Step {
			name = inherited[0].Parent
		}
		capture := origin[name]
		if capture == nil {
			return nil, invalidSightings("Could not verify the map's original state in the explicitly selected ancestry")
		}
		root, err := capture.PrefixDigest(at)
		if err != nil {
			return nil, err
		}
		proofs[at] = SightingProof{History: name, PrefixDigest: root}
		for len(inherited) > 0 && inherited[0].Step == at {
			inherited = inherited[1:]
		}
	}
	return proofs, nil
}

func compareSightingFindings(a, b SightingFinding) int {
	for _, values := range [][2]int{{a.From, b.From}, {b.Span, a.Span}, {a.Row, b.Row}, {a.Col, b.Col}} {
		if values[0] < values[1] {
			return -1
		}
		if values[0] > values[1] {
			return 1
		}
	}
	for i, av := range a.Observations {
		if cmp := strings.Compare(av.PrefixDigest, b.Observations[i].PrefixDigest); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(av.History, b.Observations[i].History); cmp != 0 {
			return cmp
		}
	}
	return 0
}

func mergeSightingFindings(findings []SightingFinding) []SightingFinding {
	slices.SortStableFunc(findings, compareSightingFindings)
	merged := findings[:0]
	for _, finding := range findings {
		if i := len(merged) - 1; i >= 0 && compareSightingFindings(merged[i], finding) == 0 {
			merged[i].UnvisitedIn = append(merged[i].UnvisitedIn, finding.UnvisitedIn...)
		} else {
			merged = append(merged, finding)
		}
	}
	return merged
}

func addSightingWitnesses(index map[witnessedCellStep][]SightingWitness, history string, frames []winter.SightingFrame, proofs []SightingProof, q winter.SightingQuery) {
	for _, frame := range frames {
		if frame.At < q.From || frame.At > q.To || frame.StepLoss == nil {
			continue
		}
		key := witnessedCellStep{frame.SightingCell, frame.At}
		proof := proofs[frame.At]
		matches := index[key]
		if i := slices.IndexFunc(matches, func(w SightingWitness) bool { return w.SightingProof == proof }); i >= 0 {
			matches[i].Histories = append(matches[i].Histories, history)
		} else {
			index[key] = append(matches, SightingWitness{SightingProof: proof, Step: frame.At, Loss: *frame.StepLoss, Histories: []string{history}})
		}
	}
}
