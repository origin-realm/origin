package nextgate

import "math/big"

// WaterMonth does not turn cloud offers into paid rain. Climate source P/E,
// accepted old-cloud credits, and accepted extra fallout stay separate.
// Missing split receipts produce nil values, never inferred zeros.
type WaterMonth struct {
	Year, Month                                                              int
	ClimateRequestedRainKg, ClimateRequestedSnowKg, ClimateRequestedEvapKg   string
	ClimatePaidRainKg, ClimatePaidSnowKg, ClimatePaidEvapKg                  string
	CloudRainCreditKg, CloudSnowCreditKg, ExtraCloudRainKg, ExtraCloudSnowKg *string
	SplitAvailable                                                           bool
	OrdinaryAvailable                                                        bool
}

func (o *Observer) waterMonths() []WaterMonth {
	n := len(o.plan.Grid.Cells)
	var result []WaterMonth
	for _, y := range o.years {
		for month, length := range months {
			row := WaterMonth{Year: y.year, Month: month + 1, SplitAvailable: true, OrdinaryAvailable: true}
			var credit, extra [2]big.Int
			var ordinary [6]big.Int
			for cell := 0; cell < n; cell++ {
				if y.cloudSplitDays[month*n+cell] != uint16(length) {
					row.SplitAvailable = false
				}
				if y.requestDays[month*n+cell] != uint16(length) {
					row.OrdinaryAvailable = false
				}
				for component := 0; component < 6; component++ {
					ordinary[component].Add(&ordinary[component], y.monthlyRequests[component][month*n+cell].integer())
				}
				for phase := 0; phase < 2; phase++ {
					credit[phase].Add(&credit[phase], y.cloudCredit[phase][month*n+cell].integer())
					extra[phase].Add(&extra[phase], y.extraCloud[phase][month*n+cell].integer())
				}
			}
			if row.OrdinaryAvailable {
				row.ClimateRequestedRainKg = ordinary[0].String()
				row.ClimatePaidRainKg = ordinary[1].String()
				row.ClimateRequestedSnowKg = ordinary[2].String()
				row.ClimatePaidSnowKg = ordinary[3].String()
				row.ClimateRequestedEvapKg = ordinary[4].String()
				row.ClimatePaidEvapKg = ordinary[5].String()
			}
			if row.SplitAvailable {
				row.CloudRainCreditKg = copyString(credit[0].String())
				row.CloudSnowCreditKg = copyString(credit[1].String())
				row.ExtraCloudRainKg = copyString(extra[0].String())
				row.ExtraCloudSnowKg = copyString(extra[1].String())
			}
			result = append(result, row)
		}
	}
	return result
}
