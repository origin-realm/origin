// Package sf3 exposes the original solar example's reference data API.
package sf3

import model "github.com/origin-realm/origin/world/solar/sf3"

type (
	Measurement = model.Measurement
	Model       = model.Model
	Point       = model.Point
)

func Load() (Model, error)                { return model.Load() }
func Factor(id string) (s, d, dd float64) { return model.Factor(id) }
