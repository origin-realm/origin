package entry

import (
	"fmt"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
)

type researchAction struct {
	Choice  string `json:"choice"`
	Outcome string `json:"outcome"`
}

type researchFollowup struct {
	Status string          `json:"status"`
	At     int             `json:"at,omitempty"`
	Parent *researchAction `json:"parent,omitempty"`
	Child  *researchAction `json:"child,omitempty"`
}

// A separate current reading, not a part of the v1 original or the generic
// observation. It never exposes view IDs, witnesses, hashes, or raw inputs.
type researchReading struct {
	At         int              `json:"at"`
	Parent     researchAction   `json:"parent"`
	Original   string           `json:"child_original"`
	External   researchAction   `json:"external"`
	Autonomous researchFollowup `json:"autonomous"`
}

type comparisonResearchCapture struct {
	read                    func(int, map[string]any) (pack.ResearchStep, bool)
	at                      int
	old, external, resident string
	catchment               bool
	reading                 *researchReading
}

func (c *comparisonResearchCapture) step(at int, left, right map[string]any) {
	if at < c.at {
		return
	}
	if at > c.at {
		if c.reading == nil || c.reading.Autonomous.Status == "gap" || c.reading.Autonomous.Status == "different" {
			return
		}
		c.reading.Autonomous.Status = "same"
	}
	parent, parentOK := c.read(at, left)
	child, childOK := c.read(at, right)
	known := parentOK && childOK && parent.Resident != "" && parent.Resident == child.Resident &&
		parent.Original == "" && researchActionAllowed(parent, c.catchment) && researchActionAllowed(child, c.catchment)
	a, b := researchAction{parent.Choice, parent.Outcome}, researchAction{child.Choice, child.Outcome}
	if at == c.at {
		if known && parent.Choice == c.old && child.Original == c.old && child.Choice == c.external {
			c.resident = parent.Resident
			c.reading = &researchReading{At: at, Parent: a, Original: child.Original, External: b, Autonomous: researchFollowup{Status: "none"}}
		}
		return
	}
	if !known || parent.Resident != c.resident || child.Original != "" {
		c.reading.Autonomous = researchFollowup{Status: "gap", At: at}
	} else if a.Choice != b.Choice {
		c.reading.Autonomous = researchFollowup{Status: "different", At: at, Parent: &a, Child: &b}
	}
}

func researchActionAllowed(step pack.ResearchStep, catchment bool) bool {
	known := step.Choice == "collect" || step.Choice == "rest" || catchment && (step.Choice == "inspect" || step.Choice == "clear")
	return known && (step.Outcome == "granted" || step.Outcome == "denied")
}

// ResearchComparisonLines renders the same bounded reading as the GUI. It is
// empty for an ordinary comparison, whose plain output remains unchanged.
func ResearchComparisonLines(row Row) []string {
	research, ok := row["research"].(*researchReading)
	if !ok || research == nil {
		return nil
	}
	lines := []string{fmt.Sprintf("Step %d: under the default rule, both branches originally chose %s. Parent: world %s: %s. Branch: external research input changed this proposal to %s; world %s: %s.",
		research.At, researchChoiceName(research.Original), researchRuling(research.Parent.Outcome), researchChoiceName(research.Parent.Choice),
		researchChoiceName(research.External.Choice), researchRuling(research.External.Outcome), researchChoiceName(research.External.Choice))}
	switch next := research.Autonomous; next.Status {
	case "different":
		lines = append(lines, fmt.Sprintf("Step %d, first difference under the default rule: parent chose %s, world %s; branch chose %s, world %s.",
			next.At, researchChoiceName(next.Parent.Choice), researchRuling(next.Parent.Outcome),
			researchChoiceName(next.Child.Choice), researchRuling(next.Child.Outcome)))
	case "gap":
		lines = append(lines, fmt.Sprintf("Step %d is missing the default-rule choice record, so the first step where the branches chose differently cannot be determined.", next.At))
	case "none":
		lines = append(lines, "There are no later steps in the selected range to compare.")
	case "same":
		lines = append(lines, "No difference was found in the default-rule choices over the selected later segment.")
	}
	if observation, ok := row["observation"].(*comparisonObservation); ok && observation != nil && observation.StepAmounts != nil {
		for _, series := range observation.StepAmounts.Series {
			name := strings.TrimPrefix(series.Name, "Current ")
			if series.First.Status == "different" {
				values := series.Rows[series.First.At-observation.From-1]
				lines = append(lines, fmt.Sprintf("Step %d: %s first differs: parent %s %s; branch %s %s.",
					series.First.At, name, *values.Parent, series.Unit, *values.Child, series.Unit))
			} else if series.First.Status == "gap" {
				lines = append(lines, fmt.Sprintf("Step %d has an incomplete %s record, so when the first difference occurred cannot be determined.", series.First.At, name))
			}
			if series.Key != "driver_consumption" {
				continue
			}
			window := fmt.Sprintf("Step %d", observation.To)
			if start := observation.From + 1; start < observation.To {
				window = fmt.Sprintf("Steps %d–%d", start, observation.To)
			}
			if series.ParentTotal == nil || series.ChildTotal == nil {
				lines = append(lines, fmt.Sprintf("%s: cumulative value for %s is incomplete; cannot compare.", window, name))
				continue
			}
			lines = append(lines, fmt.Sprintf("%s: cumulative value for %s — parent %s %s; branch %s %s.",
				window, name, *series.ParentTotal, series.Unit, *series.ChildTotal, series.Unit))
		}
	}
	return lines
}

func researchChoiceName(choice string) string {
	switch choice {
	case "collect":
		return "Get water"
	case "rest":
		return "Rest"
	case "inspect":
		return "Check for blockage"
	case "clear":
		return "Clear blockage"
	}
	return choice
}

func researchRuling(outcome string) string {
	if outcome == "granted" {
		return "Approved"
	}
	return "Rejected"
}
