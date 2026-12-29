package sensory

import (
	"fmt"
	"strings"
)

// summaryColumns is the one declared column order for every printed table.
var summaryColumns = []string{
	"scenario", "policy", "sensor", "motor", "adapt",
	"start", "final", "net", "path", "d0", "dmin",
	"drawn", "intake", "energy", "eint", "alive", "collapse",
	"run+", "run-", "tum+", "tum-", "feed+", "feed-", "hold+", "hold-", "bands",
}

// SummaryHeader is the header line of the comparison table.
func SummaryHeader() string { return strings.Join(summaryColumns, "\t") }

// SummaryRow renders one measured trial. Displacement, approach, uptake,
// energy and survival stay in separate columns: a policy that merely slows
// down cannot borrow credit from one of the others.
func SummaryRow(summary Summary) string {
	fields := []string{
		string(summary.Scenario), string(summary.Policy), string(summary.Sensor),
		yesNo(summary.Motor), yesNo(summary.Adaptation),
		fmt.Sprint(summary.StartSite), fmt.Sprint(summary.FinalSite),
		fmt.Sprint(summary.NetDisplacement), fmt.Sprint(summary.PathLength),
		fmt.Sprint(summary.StartDistance), fmt.Sprint(summary.ClosestApproach),
		fmt.Sprint(summary.Drawn), fmt.Sprint(summary.IntakeEnergy),
		fmt.Sprint(summary.FinalEnergy), fmt.Sprint(summary.EnergyIntegral),
		fmt.Sprint(summary.MomentsSurvived), yesNo(summary.Collapsed),
		fmt.Sprint(summary.Counts.RunGranted), fmt.Sprint(summary.Counts.RunDenied),
		fmt.Sprint(summary.Counts.TumbleGranted), fmt.Sprint(summary.Counts.TumbleDenied),
		fmt.Sprint(summary.Counts.FeedGranted), fmt.Sprint(summary.Counts.FeedDenied),
		fmt.Sprint(summary.Counts.HoldGranted), fmt.Sprint(summary.Counts.HoldDenied),
		fmt.Sprint(summary.DistinctSignals),
	}
	return strings.Join(fields, "\t")
}

func yesNo(value bool) string {
	if value {
		return "y"
	}
	return "n"
}
