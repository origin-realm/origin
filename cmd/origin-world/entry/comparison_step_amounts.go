package entry

import (
	"math/big"
	"strconv"

	"github.com/origin-realm/origin/worldpack/pack"
)

const maxComparisonAmountSteps = 256
const maxComparisonAmountSeries = 4

type comparisonStepAmounts struct {
	MaxSteps  int                    `json:"max_steps"`
	MaxSeries int                    `json:"max_series"`
	Limited   string                 `json:"limited,omitempty"`
	Series    []comparisonStepSeries `json:"series,omitempty"`
}

type comparisonStepSeries struct {
	pack.Metric
	First         comparisonObservationField `json:"first"`
	ParentTotal   *string                    `json:"parent_total"`
	ChildTotal    *string                    `json:"child_total"`
	Rows          []comparisonStepAmountRow  `json:"rows"`
	read          func(step int, view map[string]any) (int64, bool)
	parent, child comparisonAmountSum
}

// Values and totals are exact decimal strings, including beyond JavaScript's
// safe integer range. Null means missing, never zero or a partial sum.
type comparisonStepAmountRow struct {
	Parent *string `json:"parent"`
	Child  *string `json:"child"`
}

type comparisonAmountSum struct {
	value   big.Int
	missing bool
}

func newComparisonStepAmounts(declared []pack.StepAmount, steps int) *comparisonStepAmounts {
	if len(declared) == 0 {
		return nil
	}
	amounts := &comparisonStepAmounts{MaxSteps: maxComparisonAmountSteps, MaxSeries: maxComparisonAmountSeries}
	switch {
	case steps > maxComparisonAmountSteps:
		amounts.Limited = "steps"
		return amounts
	case len(declared) > maxComparisonAmountSeries:
		amounts.Limited = "series"
		return amounts
	}
	seen := map[string]bool{}
	for _, amount := range declared {
		if amount.Read == nil || !comparisonToken(amount.Key) || seen[amount.Key] ||
			!comparisonLabelPart(amount.Name) || amount.Unit != "" && !comparisonLabelPart(amount.Unit) {
			return nil
		}
		seen[amount.Key] = true
		amounts.Series = append(amounts.Series, comparisonStepSeries{
			Metric: amount.Metric, First: comparisonObservationField{Status: "same"}, read: amount.Read,
			Rows: make([]comparisonStepAmountRow, 0, steps),
		})
	}
	return amounts
}

func (amounts *comparisonStepAmounts) step(at int, left, right map[string]any) {
	for i := range amounts.Series {
		series := &amounts.Series[i]
		x, leftOK := series.read(at, left)
		y, rightOK := series.read(at, right)
		row := comparisonStepAmountRow{Parent: series.parent.add(x, leftOK), Child: series.child.add(y, rightOK)}
		series.First.decide(at, row.Parent != nil && row.Child != nil, x != y)
		series.Rows = append(series.Rows, row)
	}
}

func (sum *comparisonAmountSum) add(amount int64, present bool) *string {
	if !present || amount < 0 {
		sum.missing = true
		return nil
	}
	var exact big.Int
	sum.value.Add(&sum.value, exact.SetInt64(amount))
	decimal := strconv.FormatInt(amount, 10)
	return &decimal
}

func (amounts *comparisonStepAmounts) finish() {
	for i := range amounts.Series {
		series := &amounts.Series[i]
		series.ParentTotal, series.ChildTotal = series.parent.total(), series.child.total()
	}
}

func (sum *comparisonAmountSum) total() *string {
	if sum.missing {
		return nil
	}
	decimal := sum.value.String()
	return &decimal
}
