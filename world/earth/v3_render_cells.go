package earth

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
)

// V3ARenderCell is the globe's scalar stock view, not a second physical
// state. Nullable fields distinguish absence of support or of a completed
// diagnostic from a legitimate zero. Integer JSON is decimal text.
type V3ARenderCell struct {
	Row, Col              int
	AreaM2                int64         `json:"area_m2,string"`
	BareLandM2            int64         `json:"bare_land_m2,string"`
	AirMK                 *int32        `json:"air_mk"`
	BareLandMK            *int32        `json:"bare_land_mk"`
	FixedIceMK            *int32        `json:"fixed_ice_mk"`
	NativeSurfaceSWMilliW *int32        `json:"surface_sw_mw_m2"`
	VaporKg               int64         `json:"vapor_kg,string"`
	SoilLiquidKg          *int64        `json:"soil_liquid_kg,string"`
	LivePlantKgC          *int64        `json:"live_plant_kg_c,string"`
	BareSnowKg            *int64        `json:"bare_snow_kg,string"`
	Grounded              *V3AFixedSnow `json:"grounded_ice_support"`
	ShelfTop              *V3AFixedSnow `json:"shelf_top_support"`
	OpenWater             *V3AWetStocks `json:"certified_open"`
	ShelfCavity           *V3AWetStocks `json:"under_fixed_shelf"`
	UnknownClosed         *V3AWetStocks `json:"unknown_closed"`
}

type V3AFixedSnow struct {
	SupportM2 int64 `json:"support_m2,string"`
	SnowKg    int64 `json:"snow_kg,string"`
	SMBKg     int64 `json:"smb_kg,string"`
}

type V3AWetStocks struct {
	SupportM2   int64 `json:"support_m2,string"`
	LiquidKg    int64 `json:"liquid_kg,string"`
	SalineIceKg int64 `json:"modeled_saline_ice_kg,string"`
	FloatSnowKg int64 `json:"floating_snow_kg,string"`
	IcebergKg   int64 `json:"iceberg_kg,string"`
}

// RenderCells accepts an entire observed globe; the eight-point native
// diagnostic and incomplete material must not masquerade as a field.
func (frame V3AReadFrame) RenderCells() ([]V3ARenderCell, error) {
	count := frame.Coordinates.Rows * frame.Coordinates.Cols
	if count <= 0 || len(frame.Geometry) != count || len(frame.Dry) != count || len(frame.SampledCells) != count {
		return nil, fmt.Errorf("earth V3-A globe: whole-grid projection is required")
	}
	iceGeometry := make(map[int]V3AReadIceSupport, len(frame.FixedIce))
	for _, support := range frame.FixedIce {
		if _, duplicate := iceGeometry[support.ID]; duplicate || support.AreaM2 <= 0 {
			return nil, fmt.Errorf("earth V3-A globe: invalid fixed ice support %d", support.ID)
		}
		iceGeometry[support.ID] = support
	}
	cells := make([]V3ARenderCell, count)
	for i, dry := range frame.Dry {
		geometry := frame.Geometry[i]
		if dry.Cell != i || frame.SampledCells[i] != i || !geometry.JointKnown ||
			geometry.Row != i/frame.Coordinates.Cols || geometry.Col != i%frame.Coordinates.Cols || dry.BareLandM2 != geometry.BareLandAreaM2() {
			return nil, fmt.Errorf("earth V3-A globe: dry material is not the same cell at index %d", i)
		}
		cell := &cells[i]
		cell.Row, cell.Col, cell.AreaM2, cell.BareLandM2 = geometry.Row, geometry.Col, geometry.AreaM2, dry.BareLandM2
		cell.VaporKg = dry.After.VaporKg
		if cell.BareLandM2 > 0 {
			cell.SoilLiquidKg, cell.LivePlantKgC, cell.BareSnowKg = &dry.After.Water.SoilLiquidKg, &dry.After.Flora.LiveKgC, &dry.After.Water.Snow.Kg
		}
		for _, ice := range dry.FixedIce {
			support, present := iceGeometry[ice.SupportID]
			if !present || support.Cell != i || support.AreaM2 != ice.SupportAreaM2 {
				return nil, fmt.Errorf("earth V3-A globe: fixed support %d is not bound to cell %d", ice.SupportID, i)
			}
			var destination **V3AFixedSnow
			switch support.Kind {
			case water.GroundedIceSupport:
				destination = &cell.Grounded
			case water.ShelfIceSupport:
				destination = &cell.ShelfTop
			default:
				return nil, fmt.Errorf("earth V3-A globe: unsupported fixed ice class at support %d", support.ID)
			}
			if *destination == nil {
				*destination = &V3AFixedSnow{}
			}
			snow := *destination
			if !addV3RenderStock(&snow.SupportM2, support.AreaM2) || !addV3RenderStock(&snow.SnowKg, ice.After.Snow.Kg) || !addV3RenderStock(&snow.SMBKg, ice.After.SMB.Kg) {
				return nil, fmt.Errorf("earth V3-A globe: invalid fixed stock at support %d", support.ID)
			}
			delete(iceGeometry, ice.SupportID)
		}
		if dry.Temperature != nil {
			temperature := *dry.Temperature
			cell.AirMK = &temperature.AirMK
			if cell.BareLandM2 > 0 && temperature.LandMK != 0 {
				cell.BareLandMK = &temperature.LandMK
			}
			if (cell.Grounded != nil || cell.ShelfTop != nil) && temperature.IceMK != 0 {
				cell.FixedIceMK = &temperature.IceMK
			}
		}
		if drivers := dry.FloraDrivers; drivers != nil {
			shortwave := drivers.SurfaceSWMilliWPerM2
			cell.NativeSurfaceSWMilliW = &shortwave
		}
	}
	if len(iceGeometry) != 0 {
		return nil, fmt.Errorf("earth V3-A globe: fixed geometry has missing stock support")
	}
	seen := make([]bool, len(frame.Wet))
	for index, node := range frame.Wet {
		if node.Cell < 0 || node.Cell >= count || node.Cell != node.Support.Cell || node.Support.AreaM2 <= 0 ||
			node.Node < 0 || node.Node >= len(seen) || seen[node.Node] {
			return nil, fmt.Errorf("earth V3-A globe: invalid wet support at index %d", index)
		}
		seen[node.Node] = true
		cell := &cells[node.Cell]
		var destination **V3AWetStocks
		switch node.Support.Class {
		case wetstep.CertifiedOpen:
			destination = &cell.OpenWater
		case wetstep.UnderFixedShelf:
			destination = &cell.ShelfCavity
		case wetstep.UnknownClosed:
			destination = &cell.UnknownClosed
		default:
			return nil, fmt.Errorf("earth V3-A globe: unsupported wet class at node %d", node.Node)
		}
		if *destination == nil {
			*destination = &V3AWetStocks{}
		}
		stock := *destination
		if !addV3RenderStock(&stock.SupportM2, node.Support.AreaM2) || !addV3RenderStock(&stock.LiquidKg, node.After.Column.LiquidKg) ||
			!addV3RenderStock(&stock.SalineIceKg, node.After.Column.IceKg) || !addV3RenderStock(&stock.FloatSnowKg, node.After.FloatingSnowKg) ||
			!addV3RenderStock(&stock.IcebergKg, node.After.IcebergKg) {
			return nil, fmt.Errorf("earth V3-A globe: invalid stock at wet node %d", node.Node)
		}
	}
	for i, cell := range cells {
		geometry := frame.Geometry[i]
		var openM2, closedM2, shelfM2, groundedM2, shelfTopM2 int64
		if cell.OpenWater != nil {
			openM2 = cell.OpenWater.SupportM2
		}
		if cell.UnknownClosed != nil {
			closedM2 = cell.UnknownClosed.SupportM2
		}
		if cell.ShelfCavity != nil {
			shelfM2 = cell.ShelfCavity.SupportM2
		}
		if cell.Grounded != nil {
			groundedM2 = cell.Grounded.SupportM2
		}
		if cell.ShelfTop != nil {
			shelfTopM2 = cell.ShelfTop.SupportM2
		}
		if openM2 > geometry.OpenSeaM2 || closedM2 != geometry.OpenSeaM2-openM2 || shelfM2 != geometry.NonLandIceM2 ||
			groundedM2 != geometry.LandIceM2 || shelfTopM2 != geometry.NonLandIceM2 {
			return nil, fmt.Errorf("earth V3-A globe: incomplete wet or fixed support for cell %d", i)
		}
	}
	return cells, nil
}

func addV3RenderStock(destination *int64, increment int64) bool {
	if increment < 0 || *destination > math.MaxInt64-increment {
		return false
	}
	*destination += increment
	return true
}
