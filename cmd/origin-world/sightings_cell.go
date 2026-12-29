package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/internal/sightings"
	"github.com/origin-realm/origin/cmd/origin-world/packs/winter"
)

func parseSightingsCell(value string) (winter.SightingCell, error) {
	row, col, ok := strings.Cut(value, ",")
	if !ok {
		return winter.SightingCell{}, fmt.Errorf("--cell must be row,column")
	}
	r, rowErr := strconv.Atoi(strings.TrimSpace(row))
	c, colErr := strconv.Atoi(strings.TrimSpace(col))
	cell := winter.SightingCell{Row: r, Col: c}
	if rowErr != nil || colErr != nil || !cell.Valid() {
		return winter.SightingCell{}, fmt.Errorf("--cell row must be in 0–%d; column must be in 0–%d", winter.Rows-1, winter.Cols-1)
	}
	return cell, nil
}

func plainSightingsCell(text *strings.Builder, report sightings.WinterSightingsReport) {
	cell := report.CellInspection
	q := report.Query
	fmt.Fprintf(text, "%d row %d column | Query steps %d–%d, with at least %d consecutive steps (entries below still cover the full winter).\n",
		cell.Row, cell.Col, q.From, q.To, q.MinSpan)
	switch {
	case q.Barred:
		fmt.Fprintln(text, "Filter: barred points only.")
	case q.MaxLoss == nil:
		fmt.Fprintf(text, "Filter: loss of at least %d; no upper bound.\n", q.MinLoss)
	default:
		fmt.Fprintf(text, "Filter: loss %d–%d.\n", q.MinLoss, *q.MaxLoss)
	}
	if cell.Rules == nil {
		fmt.Fprintln(text, "Cannot interpret this rule's measurement units; not converted to days or casualties.")
	} else {
		fmt.Fprintf(text, "Units: %d days per physical step; map values are %s, not people. Each cumulative %d loss usually means one fewer person.\n",
			cell.Rules.DaysPerStep, cell.Rules.MapUnit, cell.Rules.LossPerPerson)
		fmt.Fprintln(text, cell.Rules.BothBarred)
		fmt.Fprintln(text, cell.Rules.Forecast)
		fmt.Fprintln(text, cell.Rules.Independence)
		fmt.Fprintln(text, "These are records from a past winter and past crews; they cannot be converted to later crews' losses or survival.")
	}
	for _, source := range cell.Sources {
		fmt.Fprintf(text, "%s | full recorded history", source.History)
		if len(source.StandingAt) == 0 {
			fmt.Fprintln(text, "Not standing at this point.")
		} else {
			fmt.Fprintf(text, "Steps when this point was occupied: %v (0 is the starting point).\n", source.StandingAt)
		}
		for begin := 0; begin < len(source.Steps); {
			first := source.Steps[begin]
			history := sightingCellHistory(first)
			end := begin + 1
			for end < len(source.Steps) {
				next := source.Steps[end]
				if next.Fact != first.Fact || next.Filter != first.Filter || sightingCellHistory(next) != history {
					break
				}
				end++
			}
			section := source.Steps[begin:end]
			last := section[len(section)-1]
			fmt.Fprintf(text, "  Physical steps %s · map ticks %s | %s | %s",
				sightingStepRange(first.ForStep, last.ForStep), sightingStepRange(first.MapAt, last.MapAt),
				sightingCellFactLabel(section), sightingCellFilterLabel(first))
			if history != "" {
				fmt.Fprintf(text, "| original tick %s", history)
			}
			fmt.Fprintln(text)
			begin = end
		}
	}
	for _, finding := range report.Findings {
		plainSightingWitnesses(text, finding.Witnesses)
	}
}

func plainSightingWitnesses(text *strings.Builder, witnesses []sightings.SightingWitness) {
	for _, witness := range witnesses {
		fmt.Fprintf(text, "  Witness: %s was actually at this point after step %d; loss on that step: %d (recorded in %s).\n",
			witness.History, witness.Step, witness.Loss, strings.Join(witness.Histories, ", "))
	}
}

func sightingCellHistory(step sightings.SightingCellProof) string {
	if step.Proof != nil {
		return step.Proof.History
	}
	return ""
}

func sightingStepRange(first, last int) string {
	if first == last {
		return strconv.Itoa(first)
	}
	return fmt.Sprintf("%d–%d", first, last)
}

func sightingCellFactLabel(steps []sightings.SightingCellProof) string {
	switch steps[0].Fact {
	case winter.SightingCellUnrecorded:
		return "No record for this tick"
	case winter.SightingCellNoMap:
		return "Record exists; map unavailable"
	case winter.SightingCellOffMap:
		return "Point is off-map (unknown)"
	case winter.SightingCellBarred:
		return "Visible: barred point -1"
	case winter.SightingCellVisible:
		loss := *steps[0].Loss
		if !slices.ContainsFunc(steps, func(step sightings.SightingCellProof) bool { return *step.Loss != loss }) {
			return fmt.Sprintf("Visible raw value %d", loss)
		}
		values := make([]string, len(steps))
		for i, step := range steps {
			values[i] = strconv.Itoa(*step.Loss)
		}
		return "Visible raw values by step " + strings.Join(values, " ")
	default:
		return "Unknown"
	}
}

func sightingCellFilterLabel(step sightings.SightingCellProof) string {
	switch step.Filter {
	case winter.SightingOutsideWindow:
		return "Outside the query window"
	case winter.SightingNoObservation:
		return "No sightings to filter"
	case winter.SightingVisited:
		return "Visited in the full history"
	case winter.SightingWrongKind:
		if step.Fact == winter.SightingCellBarred {
			return "Barred point excluded from loss filtering"
		}
		return "This point is not barred"
	case winter.SightingThreshold:
		return "Loss threshold not met"
	case winter.SightingTooShort:
		return "Qualifies, but the consecutive span is too short"
	case winter.SightingMatched:
		return "Matched"
	default:
		return "Not included in the current query"
	}
}
