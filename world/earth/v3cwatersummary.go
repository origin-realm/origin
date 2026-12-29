package earth

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/model"
)

type v3CWaterSummary struct {
	v3CWaterDay
	CellCount                 int                          `json:"cell_count"`
	AirMinimumK               float64                      `json:"air_minimum_k"`
	AirMaximumK               float64                      `json:"air_maximum_k"`
	CapacityUnavailableCells  int                          `json:"capacity_unavailable_cells"`
	ExcessBeforeAdjustment    int                          `json:"excess_before_adjustment_cells"`
	ExcessAfterAdjustment     int                          `json:"excess_after_adjustment_cells"`
	UnresolvedSupersaturation string                       `json:"unresolved_supersaturation_kg"`
	PrecipitationShortages    map[string]map[string]string `json:"precipitation_shortages_kg"`
	Budget                    model.Budget                 `json:"native_budget"`
}

func v3CMonthEnd(day int) bool {
	date := calendarFor(day)
	return day > 0 && date.DayOfMonth == monthDays[date.Month-1]
}

func writeV3CWaterSummary(dir string, frame v3CWaterDay, budget model.Budget) V3CWaterPublication {
	publication := V3CWaterPublication{Day: frame.Day, Summary: true}
	summary, err := summarizeV3CWater(frame, budget)
	if err != nil {
		publication.Err = err
		return publication
	}
	stem := fmt.Sprintf("day-%09d-water-summary-", frame.Day)
	publication.Path, publication.SHA, publication.Err = writeV3Immutable(dir, stem, ".json", func(w io.Writer) error {
		return json.NewEncoder(w).Encode(summary)
	})
	if publication.Path != "" {
		publication.Path = filepath.Join(dir, publication.Path)
	}
	return publication
}

func summarizeV3CWater(frame v3CWaterDay, budget model.Budget) (v3CWaterSummary, error) {
	if len(frame.Cells) == 0 {
		return v3CWaterSummary{}, fmt.Errorf("earth V3-C read: D%d water summary requires its native cell trace", frame.Day)
	}
	summary := v3CWaterSummary{v3CWaterDay: frame, CellCount: len(frame.Cells), AirMinimumK: math.Inf(1), AirMaximumK: math.Inf(-1), Budget: budget}
	summary.Schema = "soliii.globe.v3-c-held.water-summary/1"
	summary.Cells = nil
	var unresolved, scratch big.Int
	var deficits [3][3]big.Int
	for _, row := range frame.Cells {
		if row.AfterAirK <= 0 || math.IsNaN(row.AfterAirK) || math.IsInf(row.AfterAirK, 0) {
			return v3CWaterSummary{}, fmt.Errorf("earth V3-C read: D%d cell %d has no actual temperature", frame.Day, row.Cell)
		}
		summary.AirMinimumK = min(summary.AirMinimumK, row.AfterAirK)
		summary.AirMaximumK = max(summary.AirMaximumK, row.AfterAirK)
		q := row.CloudAdjustment
		if q.CapacityAvailable {
			if row.PostBCandidate.VaporKg > q.InitialCapacityKg {
				summary.ExcessBeforeAdjustment++
			}
			if q.State.VaporKg > q.FinalCapacityKg {
				summary.ExcessAfterAdjustment++
			}
		} else {
			summary.CapacityUnavailableCells++
		}
		unresolved.Add(&unresolved, scratch.SetInt64(q.UnresolvedSupersaturationKg))
		for reason, limit := range [3]v3CPrecipitation{row.VaporLimited, row.ReceiverQuoteLimited, row.ReceiverFinalUnaccepted} {
			for phase, quantity := range [3]int64{limit.RainKg, limit.SnowKg, limit.DewKg} {
				deficits[reason][phase].Add(&deficits[reason][phase], scratch.SetInt64(quantity))
			}
		}
	}
	summary.PrecipitationShortages = make(map[string]map[string]string, len(deficits))
	for i, reason := range [...]string{"vapor_limited", "receiver_quote_limited", "receiver_final_unaccepted"} {
		amount := deficits[i]
		summary.PrecipitationShortages[reason] = map[string]string{"rain_kg": amount[0].String(), "snow_kg": amount[1].String(), "dew_kg": amount[2].String()}
	}
	summary.UnresolvedSupersaturation = unresolved.String()
	return summary, nil
}
