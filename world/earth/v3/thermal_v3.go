package v3

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
)

// ThermalV3 binds surface evolution and every dry diagnostic to one thermal
// implementation. Its atmosphere must use the same dry-column mass as this
// implementation; selecting/building that mesh remains the host's job.
type ThermalV3 interface {
	SurfaceV3(model.Cell, model.Forcing, model.V2Drivers, heat.DryOpeningV3, []heat.WetSurfaceV3) (heat.SurfaceResultV3, error)
	DiagnoseDryV3(model.Cell, model.HeatState) (model.Temperatures, model.WaterHeatBounds, error)
}

// legacyThermalV3 preserves A's existing calls without changing its physics.
// In particular its diagnostic remains the original A free function.
type legacyThermalV3 struct {
	radiation *heat.V2Radiation
}

func (a legacyThermalV3) SurfaceV3(cell model.Cell, forcing model.Forcing, drivers model.V2Drivers, opening heat.DryOpeningV3, wet []heat.WetSurfaceV3) (heat.SurfaceResultV3, error) {
	return a.radiation.SurfaceV3(cell, forcing, drivers, opening, wet)
}

func (a legacyThermalV3) DiagnoseDryV3(cell model.Cell, state model.HeatState) (model.Temperatures, model.WaterHeatBounds, error) {
	return heat.DiagnoseDryV3(cell, state)
}

func selectThermalV3(c PhysicalConfig) (ThermalV3, error) {
	if c.Radiation != nil && c.Thermal != nil {
		return nil, fmt.Errorf("v3 physical: both legacy Radiation and explicit Thermal were supplied")
	}
	if c.Thermal != nil {
		return c.Thermal, nil
	}
	if c.Radiation != nil {
		return legacyThermalV3{radiation: c.Radiation}, nil
	}
	return nil, fmt.Errorf("v3 physical: missing actual surface/diagnostic thermal binding")
}
