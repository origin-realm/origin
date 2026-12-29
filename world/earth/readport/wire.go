package readport

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"

	"github.com/origin-realm/origin/world/earth"
)

const (
	fieldHeaderSize = 92
	fieldLayerSize  = 48
	fieldReplayed   = 1
	noData32        = math.MinInt32
	noData16        = math.MaxUint16
)

// Flux is produced by the same committed day's model step, not by the reader.
// A nil flux on the genesis cut means no interval has elapsed.
type Flux = earth.CellFlux

type layerMeta struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Unit      string   `json:"unit"`
	DType     string   `json:"dtype"`
	Scale     float64  `json:"scale"`
	Offset    float64  `json:"offset"`
	NoData    *int32   `json:"nodata"`
	Kind      string   `json:"kind"`
	Grids     []string `json:"grids"`
	CellField string   `json:"cell_field"`
}

type cellMeta struct {
	Unit   string `json:"unit"`
	Kind   string `json:"kind"`
	Source string `json:"source"`
}

type fieldType struct {
	id   uint8
	name string
	size int
}

var (
	u16 = fieldType{2, "u16", 2}
	i32 = fieldType{4, "i32", 4}
	i64 = fieldType{5, "i64", 8}
)

type layer struct {
	meta     layerMeta
	exact    cellMeta
	encoding fieldType
	readCell func(*earth.CellRead) (int64, bool)
	readFlux func(*Flux) int64
	quantize func(int64, int64) (int64, error) // exact value and whole-cell area
	joint    bool
}

func measure(id, name, unit, cellID, cellUnit string, encoding fieldType, scale float64, nodata *int32, read func(*earth.CellRead) (int64, bool)) layer {
	return layer{
		meta: layerMeta{ID: id, Name: name, Unit: unit, DType: encoding.name,
			Scale: scale, NoData: nodata, Kind: "computed", CellField: cellID},
		exact:    cellMeta{Unit: cellUnit, Kind: "computed", Source: "native-earth-step"},
		encoding: encoding, readCell: read,
	}
}

func integer32(get func(*earth.CellRead) int32) func(*earth.CellRead) (int64, bool) {
	return func(c *earth.CellRead) (int64, bool) { return int64(get(c)), true }
}

func optional32(get func(*earth.CellRead) *int32) func(*earth.CellRead) (int64, bool) {
	return func(c *earth.CellRead) (int64, bool) {
		value := get(c)
		if value == nil {
			return 0, false
		}
		return int64(*value), true
	}
}

func integer64(get func(*earth.CellRead) int64) func(*earth.CellRead) (int64, bool) {
	return func(c *earth.CellRead) (int64, bool) { return get(c), true }
}

func int32ptr(value int32) *int32 { return &value }

func (l layer) value(c *earth.CellRead, flux *Flux) (int64, bool) {
	if l.readFlux == nil {
		return l.readCell(c)
	}
	if flux == nil {
		return 0, false
	}
	return l.readFlux(flux), true
}

func temperature(id, name, cellID string, get func(*earth.CellRead) int32) layer {
	l := measure(id, name, "K", cellID, "mK", u16, .01, int32ptr(noData16), func(c *earth.CellRead) (int64, bool) {
		value := get(c)
		return int64(value), value != 0 // the native read marks an absent surface as zero mK
	})
	l.quantize = func(value, _ int64) (int64, error) { return scaled(value, 1, 10) }
	return l
}

func density(id, name, unit, cellID, cellUnit string, get func(*earth.CellRead) int64) layer {
	l := measure(id, name, unit, cellID, cellUnit, i32, .001, nil, integer64(get))
	l.quantize = func(value, area int64) (int64, error) { return scaled(value, 1000, area) }
	return l
}

func material(id, name, unit, cellID, cellUnit string, scale float64, get func(*earth.CellRead) int32) layer {
	l := measure(id, name, unit, cellID, cellUnit, i32, scale, nil, integer32(get))
	l.meta.Kind, l.exact.Kind, l.exact.Source = "input", "input", "archived-sources"
	return l
}

func stock(id, name, unit string, get func(*earth.CellRead) int64) layer {
	return measure(id, name, unit, id, unit, i64, 1, nil, integer64(get))
}

func jointFraction(id, name, cellID string, get func(*earth.CellRead) int64) layer {
	l := measure(id, name, "1", cellID, "m2", i32, 1e-6, nil, integer64(get))
	l.quantize = func(value, area int64) (int64, error) { return scaled(value, 1_000_000, area) }
	l.joint = true
	return l
}

func fluxField(id, name, unit string, get func(*Flux) int64) layer {
	l := measure(id, name, unit, id, unit, i64, 1, int32ptr(noData32), nil)
	l.readFlux = get
	l.exact.Source = "native-earth-day-interval"
	return l
}

func layersFor(s Snapshot, gridID string) []layer {
	all := []layer{
		temperature("t_air", "Air temperature", "air_mk", func(c *earth.CellRead) int32 { return c.Temperature.AirMK }),
		temperature("t_land", "Bare land temperature", "bare_land_mk", func(c *earth.CellRead) int32 { return c.Temperature.LandMK }),
		temperature("t_fixed_ice", "Fixed ice surface temperature", "fixed_ice_mk", func(c *earth.CellRead) int32 { return c.Temperature.IceMK }),
		temperature("t_sea", "Sea mixed layer temperature", "sea_mk", func(c *earth.CellRead) int32 { return c.Temperature.SeaMK }),
		material("elevation", "Cell elevation", "m", "elevation_dm", "dm", .1, func(c *earth.CellRead) int32 { return c.ElevationDM }),
		material("land_elevation", "Land elevation input", "m", "land_elev_dm", "dm", .1, func(c *earth.CellRead) int32 { return c.LandElevationDM }),
		material("land_frac", "Raw land fraction", "1", "raw_land_ppm", "1e-6", 1e-6, func(c *earth.CellRead) int32 { return c.RawLandPPM }),
		material("ice_frac", "Raw fixed ice fraction", "1", "raw_ice_ppm", "1e-6", 1e-6, func(c *earth.CellRead) int32 { return c.RawIcePPM }),
		jointFraction("land_ice_frac", "Fixed land ice fraction", "land_ice_m2", func(c *earth.CellRead) int64 { return c.LandIceM2 }),
		jointFraction("bare_land_frac", "Uncovered land fraction", "bare_land_m2", func(c *earth.CellRead) int64 { return c.UncoveredLandM2 }),
		jointFraction("fixed_ice_frac", "Non-land fixed ice fraction", "fixed_ice_m2", func(c *earth.CellRead) int64 { return c.NonLandFixedIceM2 }),
		jointFraction("open_sea_frac", "Open sea fraction", "open_sea_m2", func(c *earth.CellRead) int64 { return c.OpenSeaM2 }),
		measure("sw_surface", "Surface shortwave", "W/m2", "surface_sw_mw", "mW/m2", i32, .001, int32ptr(noData32), optional32(func(c *earth.CellRead) *int32 { return c.SurfaceSWMilliWPerM2 })),
		measure("sw_toa", "Top-of-atmosphere shortwave", "W/m2", "toa_sw_mw", "mW/m2", i32, .001, int32ptr(noData32), optional32(func(c *earth.CellRead) *int32 { return c.TOASWMilliWPerM2 })),
		measure("sea_surface", "Sea surface anomaly", "m", "sea_surface_mm", "mm", i32, .001, nil, integer64(func(c *earth.CellRead) int64 { return c.SeaSurfaceMM })),
		density("land_snow", "Land snow mass per cell area", "kg/m2", "land_snow_kg", "kg", func(c *earth.CellRead) int64 { return c.Water.SnowKg }),
		density("fixed_snow", "Snow mass on non-land fixed ice per cell area", "kg/m2", "fixed_snow_kg", "kg", func(c *earth.CellRead) int64 { return c.Water.NonLandSnowKg }),
		density("sea_ice", "Floating sea ice mass per cell area", "kg/m2", "sea_ice_kg", "kg", func(c *earth.CellRead) int64 { return c.Water.SeaIceKg }),
		density("land_water", "Land liquid water mass per cell area", "kg/m2", "land_water_kg", "kg", func(c *earth.CellRead) int64 { return c.Water.LandLiquidKg }),
		density("plant_live", "Live plant carbon mass per cell area", "kg C/m2", "plant_live_kgc", "kg C", func(c *earth.CellRead) int64 { return c.Flora.LiveKgC }),
		density("plant_litter", "Detrital carbon mass per cell area", "kg C/m2", "plant_lit_kgc", "kg C", func(c *earth.CellRead) int64 { return c.Flora.DetritusKgC }),
		stock("area_m2", "Whole cell area", "m2", func(c *earth.CellRead) int64 { return c.AreaM2 }),
		stock("land_ice_m2", "Fixed land ice area", "m2", func(c *earth.CellRead) int64 { return c.LandIceM2 }),
		stock("bare_land_m2", "Uncovered land area", "m2", func(c *earth.CellRead) int64 { return c.UncoveredLandM2 }),
		stock("fixed_ice_m2", "Non-land fixed ice area", "m2", func(c *earth.CellRead) int64 { return c.NonLandFixedIceM2 }),
		stock("open_sea_m2", "Open sea area", "m2", func(c *earth.CellRead) int64 { return c.OpenSeaM2 }),
		stock("air_jm2", "Air sensible heat quotient", "J/m2", func(c *earth.CellRead) int64 { return c.Heat.Air.Jm2 }),
		stock("air_rem_j", "Air sensible heat remainder", "J", func(c *earth.CellRead) int64 { return c.Heat.Air.RemJ }),
		stock("land_jm2", "Bare land sensible heat quotient", "J/m2", func(c *earth.CellRead) int64 { return c.Heat.Land.Jm2 }),
		stock("land_rem_j", "Bare land sensible heat remainder", "J", func(c *earth.CellRead) int64 { return c.Heat.Land.RemJ }),
		stock("fixed_ice_jm2", "Fixed ice sensible heat quotient", "J/m2", func(c *earth.CellRead) int64 { return c.Heat.Ice.Jm2 }),
		stock("fixed_ice_rem_j", "Fixed ice sensible heat remainder", "J", func(c *earth.CellRead) int64 { return c.Heat.Ice.RemJ }),
		stock("sea_jm2", "Sea mixed layer sensible heat quotient", "J/m2", func(c *earth.CellRead) int64 { return c.Heat.Sea.Jm2 }),
		stock("sea_rem_j", "Sea mixed layer sensible heat remainder", "J", func(c *earth.CellRead) int64 { return c.Heat.Sea.RemJ }),
		stock("vapor_kg", "Water vapor stock", "kg", func(c *earth.CellRead) int64 { return c.Water.VaporKg }),
		stock("land_snow_kg", "Land snow stock", "kg", func(c *earth.CellRead) int64 { return c.Water.SnowKg }),
		stock("fixed_snow_kg", "Snow stock on fixed non-land ice", "kg", func(c *earth.CellRead) int64 { return c.Water.NonLandSnowKg }),
		stock("land_water_kg", "Land liquid water stock", "kg", func(c *earth.CellRead) int64 { return c.Water.LandLiquidKg }),
		stock("ocean_water_kg", "Mixed layer liquid water stock", "kg", func(c *earth.CellRead) int64 { return c.Water.OceanLiquidKg }),
		stock("sea_ice_kg", "Floating sea ice stock", "kg", func(c *earth.CellRead) int64 { return c.Water.SeaIceKg }),
		stock("precip_rem", "Precipitation quantization remainder", "1e-9 kg", func(c *earth.CellRead) int64 { return c.Water.PrecipRem }),
		stock("snowfall_rem", "Snowfall quantization remainder", "1e-9 kg", func(c *earth.CellRead) int64 { return c.Water.SnowfallRem }),
		stock("evap_rem", "Evaporation quantization remainder", "1e-9 kg", func(c *earth.CellRead) int64 { return c.Water.EvapRem }),
		stock("plant_live_kgc", "Live plant carbon stock", "kg C", func(c *earth.CellRead) int64 { return c.Flora.LiveKgC }),
		stock("plant_lit_kgc", "Detrital carbon stock", "kg C", func(c *earth.CellRead) int64 { return c.Flora.DetritusKgC }),
	}
	all = append(all, fluxLayers...)
	for i := range all {
		l := &all[i]
		l.meta.Grids = []string{gridID}
		switch {
		case l.joint || l.meta.ID == "land_ice_m2" || l.meta.ID == "bare_land_m2" || l.meta.ID == "fixed_ice_m2" || l.meta.ID == "open_sea_m2":
			if s.Source.IcePartition == "ice6gc_joint_point_mask" {
				l.meta.Kind, l.exact.Kind, l.exact.Source = "input", "input", "archived-joint-mask"
			} else {
				l.meta.Kind, l.exact.Kind, l.exact.Source = "assumed", "assumed", "legacy-mask-partition"
			}
		case l.meta.ID == "area_m2":
			l.meta.Kind, l.exact.Kind, l.exact.Source = "input", "input", "archived-sources"
		}
	}
	return all
}

var fluxLayers = []layer{
	fluxField("abs_sw_jm2", "Absorbed shortwave quotient", "J/m2", func(f *Flux) int64 { return f.AbsorbedSW.Jm2 }),
	fluxField("abs_sw_rem_j", "Absorbed shortwave remainder", "J", func(f *Flux) int64 { return f.AbsorbedSW.RemJ }),
	fluxField("out_lw_jm2", "Outgoing longwave quotient", "J/m2", func(f *Flux) int64 { return f.OutgoingLW.Jm2 }),
	fluxField("out_lw_rem_j", "Outgoing longwave remainder", "J", func(f *Flux) int64 { return f.OutgoingLW.RemJ }),
	fluxField("precip_kg", "Total precipitation", "kg", func(f *Flux) int64 { return f.Water.PrecipKg }),
	fluxField("snowfall_kg", "Snowfall", "kg", func(f *Flux) int64 { return f.Water.SnowfallKg }),
	fluxField("evap_kg", "Evaporation", "kg", func(f *Flux) int64 { return f.Water.EvaporationKg }),
	fluxField("runoff_out_kg", "Runoff exported", "kg", func(f *Flux) int64 { return f.Water.RunoffKg }),
	fluxField("runoff_in_kg", "Runoff received", "kg", func(f *Flux) int64 { return f.RunoffInKg }),
	fluxField("snow_melt_kg", "Land snow melt", "kg", func(f *Flux) int64 { return f.Water.MeltKg }),
	fluxField("sea_freeze_kg", "Sea ice formation", "kg", func(f *Flux) int64 { return f.Water.SeaFreezeKg }),
	fluxField("sea_melt_kg", "Sea ice melt", "kg", func(f *Flux) int64 { return f.Water.SeaMeltKg }),
	fluxField("vapor_in_kg", "Imported vapor", "kg", func(f *Flux) int64 { return f.Water.ImportVaporKg }),
	fluxField("vapor_out_kg", "Exported vapor", "kg", func(f *Flux) int64 { return f.Water.ExportVaporKg }),
	fluxField("land_rain_kg", "Land rain", "kg", func(f *Flux) int64 { return f.Water.LandRainKg }),
	fluxField("sea_rain_kg", "Sea rain", "kg", func(f *Flux) int64 { return f.Water.SeaRainKg }),
	fluxField("land_snowfall_kg", "Land snowfall", "kg", func(f *Flux) int64 { return f.Water.LandSnowfallKg }),
	fluxField("sea_snowfall_kg", "Sea snowfall", "kg", func(f *Flux) int64 { return f.Water.SeaSnowfallKg }),
	fluxField("land_liq_ev_kg", "Land liquid evaporation", "kg", func(f *Flux) int64 { return f.Water.LandLiquidEvapKg }),
	fluxField("snow_evap_kg", "Land snow sublimation", "kg", func(f *Flux) int64 { return f.Water.SnowEvapKg }),
	fluxField("ocean_liq_ev_kg", "Ocean liquid evaporation", "kg", func(f *Flux) int64 { return f.Water.OceanLiquidEvapKg }),
	fluxField("sea_ice_evap_kg", "Sea ice sublimation", "kg", func(f *Flux) int64 { return f.Water.SeaIceEvapKg }),
	fluxField("fixed_rain_kg", "Rain on non-land fixed ice", "kg", func(f *Flux) int64 { return f.Water.NonLandRainKg }),
	fluxField("fixed_sf_kg", "Snowfall on non-land fixed ice", "kg", func(f *Flux) int64 { return f.Water.NonLandSnowfallKg }),
	fluxField("fixed_snow_ev_kg", "Snow sublimation on non-land fixed ice", "kg", func(f *Flux) int64 { return f.Water.NonLandSnowEvapKg }),
	fluxField("fixed_liq_ev_kg", "Liquid evaporation on non-land fixed ice", "kg", func(f *Flux) int64 { return f.Water.NonLandLiquidEvapKg }),
	fluxField("fixed_melt_kg", "Snow melt on non-land fixed ice", "kg", func(f *Flux) int64 { return f.Water.NonLandMeltKg }),
	fluxField("fixed_drain_kg", "Drainage from non-land fixed ice", "kg", func(f *Flux) int64 { return f.Water.NonLandDrainKg }),
	fluxField("requested_ev_kg", "Requested evaporation", "kg", func(f *Flux) int64 { return f.Water.RequestedEvapKg }),
	fluxField("snow_x_rate", "Excess input snowfall rate over precipitation", "1e-9 kg/(m2 s)", func(f *Flux) int64 { return int64(f.Water.SnowExcessRate) }),
	fluxField("plant_assim_kgc", "Carbon assimilation", "kg C", func(f *Flux) int64 { return f.Flora.AssimilationKgC }),
	fluxField("plant_turn_kgc", "Live to detrital carbon transfer", "kg C", func(f *Flux) int64 { return f.Flora.TurnoverKgC }),
	fluxField("plant_resp_kgc", "Total respired carbon", "kg C", func(f *Flux) int64 { return f.Flora.RespirationKgC }),
	fluxField("auto_resp_kgc", "Autotrophic respiration", "kg C", func(f *Flux) int64 { return f.Flora.AutotrophicRespirationKgC }),
	fluxField("detrit_resp_kgc", "Detrital respiration", "kg C", func(f *Flux) int64 { return f.Flora.DetritusRespirationKgC }),
}

// scaled rounds value*multiplier/divisor to nearest, with ties away from zero.
// Splitting off the integer quotient avoids overflow for large water stores.
func scaled(value, multiplier, divisor int64) (int64, error) {
	if divisor <= 0 {
		return 0, fmt.Errorf("nonpositive field divisor")
	}
	whole, remainder := value/divisor, value%divisor
	limit := math.MaxInt64 / multiplier
	if whole >= limit || whole <= -limit || remainder >= limit || remainder <= -limit {
		return 0, fmt.Errorf("field conversion overflows")
	}
	frac := remainder * multiplier
	rounded, extra := frac/divisor, frac%divisor
	half := divisor/2 + divisor%2
	if extra >= half {
		rounded++
	} else if extra <= -half {
		rounded--
	}
	return whole*multiplier + rounded, nil
}

func encodeField(frame earth.Frame, flux []Flux, gridID string, layers []layer) ([]byte, error) {
	if len(frame.Cells) != frame.Coordinates.Rows*frame.Coordinates.Cols {
		return nil, fmt.Errorf("field cell count does not match coordinates")
	}
	if len(flux) != 0 && len(flux) != len(frame.Cells) {
		return nil, fmt.Errorf("field flux and state dimensions disagree")
	}
	digest, err := hex.DecodeString(frame.StateSHA256)
	if err != nil || len(digest) != 32 {
		return nil, fmt.Errorf("invalid state digest")
	}
	headerLength := fieldHeaderSize + len(layers)*fieldLayerSize
	size := headerLength
	for _, l := range layers {
		size += len(frame.Cells) * l.encoding.size
	}
	data := make([]byte, size)
	copy(data, "ORGEFLD\x00")
	order := binary.LittleEndian
	order.PutUint32(data[8:], 1)
	order.PutUint32(data[12:], uint32(headerLength))
	order.PutUint64(data[16:], uint64(frame.Day))
	order.PutUint32(data[28:], fieldReplayed)
	copy(data[32:64], digest)
	copy(data[64:80], gridID)
	order.PutUint32(data[80:], uint32(frame.Coordinates.Rows))
	order.PutUint32(data[84:], uint32(frame.Coordinates.Cols))
	order.PutUint32(data[88:], uint32(len(layers)))
	next := headerLength
	for index, l := range layers {
		entry := data[fieldHeaderSize+index*fieldLayerSize:][:fieldLayerSize]
		if len(l.meta.ID) > 16 {
			return nil, fmt.Errorf("field layer ID exceeds 16 bytes: %s", l.meta.ID)
		}
		copy(entry[:16], l.meta.ID)
		entry[16] = l.encoding.id
		order.PutUint64(entry[20:], math.Float64bits(l.meta.Scale))
		order.PutUint64(entry[28:], math.Float64bits(l.meta.Offset))
		if l.meta.NoData != nil {
			order.PutUint32(entry[36:], uint32(*l.meta.NoData))
		}
		order.PutUint32(entry[40:], uint32(l.encoding.size*len(frame.Cells)))
		for i := range frame.Cells {
			var diagnostic *Flux
			if l.readFlux != nil && len(flux) != 0 {
				diagnostic = &flux[i]
			}
			cell := &frame.Cells[i]
			value, present := l.value(cell, diagnostic)
			if err := putValue(data[next:], l, cell.AreaM2, value, present); err != nil {
				return nil, fmt.Errorf("layer %s cell %d: %w", l.meta.ID, i, err)
			}
			next += l.encoding.size
		}
	}
	return data, nil
}

func putValue(dst []byte, l layer, area, value int64, present bool) error {
	var sentinel int64
	if l.meta.NoData != nil {
		sentinel = int64(*l.meta.NoData)
		if l.encoding == i64 {
			sentinel = math.MinInt64
		}
	}
	if !present {
		if l.meta.NoData == nil {
			return fmt.Errorf("required field value is absent")
		}
		value = sentinel
	} else {
		if l.quantize != nil {
			var err error
			value, err = l.quantize(value, area)
			if err != nil {
				return err
			}
		}
		if l.meta.NoData != nil && value == sentinel {
			return fmt.Errorf("field value collides with nodata")
		}
	}
	switch l.encoding {
	case u16:
		if value < 0 || value > math.MaxUint16 {
			return fmt.Errorf("value %d outside u16", value)
		}
		binary.LittleEndian.PutUint16(dst, uint16(value))
	case i32:
		if value < math.MinInt32 || value > math.MaxInt32 {
			return fmt.Errorf("value %d outside i32", value)
		}
		binary.LittleEndian.PutUint32(dst, uint32(value))
	case i64:
		binary.LittleEndian.PutUint64(dst, uint64(value))
	}
	return nil
}

func exactValues(layers []layer, cell *earth.CellRead, flux *Flux) map[string]any {
	values := make(map[string]any, len(layers))
	for _, l := range layers {
		if _, exists := values[l.meta.CellField]; exists {
			continue
		}
		value, present := l.value(cell, flux)
		if present {
			values[l.meta.CellField] = strconv.FormatInt(value, 10)
		} else {
			values[l.meta.CellField] = nil
		}
	}
	return values
}
