package sightings

import "github.com/origin-realm/origin/cmd/origin-world/packs/winter"

type SightingCellReport struct {
	winter.SightingCell
	Rules   *winter.SightingRuleNotes `json:"recognized_rules,omitempty"`
	Sources []SightingCellSource      `json:"sources"`
}

type SightingCellSource struct {
	History    string              `json:"history"`
	StandingAt []int               `json:"standing_at"`
	Steps      []SightingCellProof `json:"steps"`
}

type SightingCellProof struct {
	winter.SightingCellStep
	Proof *SightingProof `json:"proof,omitempty"`
}

func validateSightingCell(cell *winter.SightingCell) error {
	if cell != nil && !cell.Valid() {
		return invalidSightings("--cell must be row,column in the local winter map (0-based)")
	}
	return nil
}

func explainSightingSource(frozen frozenSightingSource, query winter.SightingQuery, cell winter.SightingCell, spans []winter.SightingSpan) SightingCellSource {
	standingAt, steps := winter.ExplainSightingCell(frozen.Frames, query, cell, spans)
	source := SightingCellSource{History: frozen.History, StandingAt: standingAt, Steps: make([]SightingCellProof, len(steps))}
	for at, step := range steps {
		source.Steps[at].SightingCellStep = step
		if at < len(frozen.Proofs) {
			source.Steps[at].Proof = &frozen.Proofs[at]
		}
	}
	return source
}
