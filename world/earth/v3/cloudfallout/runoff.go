package cloudfallout

import (
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// MergeRunoffInputs combines both real sources before rounding parcels into
// terrain intake. The physical V3 planner uses the same per-origin operation.
func MergeRunoffInputs(cloudInput, ordinary []runoff.RunoffInput) ([]runoff.RunoffInput, error) {
	return v3.MergeCloudFalloutRunoff(cloudInput, ordinary)
}
