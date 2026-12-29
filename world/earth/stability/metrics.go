package stability

import (
	"errors"
	"fmt"
)

func (o *Observer) buildMetrics(extra []ExtraPool) error {
	n := len(o.layout.Cells)
	areas := make([][]int64, 6)
	for group := range areas {
		areas[group] = make([]int64, n)
	}
	for index, cell := range o.layout.Cells {
		areas[0][index], areas[1][index] = cell.AreaM2, cell.BareLandAreaM2()
		areas[2][index], areas[3][index] = cell.OceanAreaM2(), cell.IceSurfaceAreaM2()
		areas[4][index], areas[5][index] = cell.LandAreaM2(), cell.NonLandIceM2
	}
	for index, name := range []string{"air-temperature", "land-temperature", "sea-temperature", "ice-temperature"} {
		o.metrics = append(o.metrics, metric{name: name, unit: "K", kind: "temperature", area: areas[index]})
	}
	waterAreas := []int{0, 1, 4, 5, 2, 2}
	for index, name := range []string{"vapor", "soil-liquid", "land-snow", "fixed-cover-snow", "sea-ice", "sea-liquid"} {
		area := areas[waterAreas[index]]
		if name == "sea-ice" {
			area = make([]int64, n)
			for cell, geometry := range o.layout.Cells {
				area[cell] = geometry.OceanAreaM2() - geometry.NonLandIceM2
			}
		}
		o.metrics = append(o.metrics, metric{name: name, unit: "mm", kind: "water", area: area})
	}
	for _, name := range []string{"live-carbon", "litter-carbon"} {
		o.metrics = append(o.metrics, metric{name: name, unit: "gC/m2", kind: "carbon", area: areas[1]})
	}
	seen := make(map[string]bool)
	for _, pool := range extra {
		if pool.Name == "" || seen[pool.Name] || len(pool.AreaM2) != n || len(pool.Initial) != n || pool.Kind != "water" && pool.Kind != "carbon" {
			return fmt.Errorf("stability: invalid extra inventory descriptor %q", pool.Name)
		}
		seen[pool.Name] = true
		unit := "mm"
		if pool.Kind == "carbon" {
			unit = "gC/m2"
		}
		area := append([]int64(nil), pool.AreaM2...)
		for index, value := range area {
			if value < 0 || pool.Initial[index] < 0 || value == 0 && pool.Initial[index] != 0 {
				return errors.New("stability: invalid fixed area or initial extra inventory")
			}
		}
		o.initialExtra[pool.Name] = append([]int64(nil), pool.Initial...)
		o.metrics = append(o.metrics, metric{name: pool.Name, unit: unit, kind: pool.Kind, area: area})
	}
	return nil
}

func (o *Observer) cellValues(day Day, cell int) []float64 {
	state, temperature := day.After[cell], day.Trace[cell].Temperature
	result := make([]float64, len(o.metrics))
	for pool, mk := range [...]int32{temperature.AirMK, temperature.LandMK, temperature.SeaMK, temperature.IceMK} {
		result[pool] = float64(mk) / 1000
	}
	kg := [...]int64{state.Water.VaporKg, state.Water.LandLiquidKg, state.Water.SnowKg, state.Water.NonLandSnowKg, state.Water.SeaIceKg, state.Water.OceanLiquidKg, state.Flora.LiveKgC, state.Flora.DetritusKgC}
	if o.v2 {
		kg[2] -= day.AfterIce[cell].LandIceSnowKg
	}
	for index, inventory := range kg {
		pool := index + 4
		result[pool] = float64(inventory) / float64(max(1, o.metrics[pool].area[cell]))
		if o.metrics[pool].kind == "carbon" {
			result[pool] *= 1000
		}
	}
	for index, pool := range o.config.ExtraPools {
		metricIndex := index + 12
		result[metricIndex] = float64(day.ExtraPools[pool.Name][cell]) / float64(max(1, pool.AreaM2[cell]))
		if pool.Kind == "carbon" {
			result[metricIndex] *= 1000
		}
	}
	return result
}

func (o *Observer) values(day Day) []float64 {
	n := len(o.layout.Cells)
	result := make([]float64, len(o.metrics)*n)
	for cell := range o.layout.Cells {
		for pool, value := range o.cellValues(day, cell) {
			result[pool*n+cell] = value
		}
	}
	return result
}
