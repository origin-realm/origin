package model

const (
	PartsPerMillion    int32 = 1_000_000
	SecondsPerDay      int64 = 86_400
	FusionJPerKg       int64 = 334_000
	VaporizationJPerKg int64 = 2_500_000
)

// Cell describes a fixed row-major cell. The mask fractions refer to the
// whole cell. The original land and ice masks are intentionally kept intact.
type Cell struct {
	Row, Col, GridRows int
	LatitudeMilliDeg   int32
	AreaM2             int64
	ElevationDM        int32
	LandElevationDM    int32
	LandPPM, IcePPM    int32
	RunoffTo           int

	// The optional joint reconstruction is four mutually exclusive areas.
	// Non-land ice is fixed coverage, not modeled floating sea ice.
	JointKnown                                      bool
	LandIceM2, LandNoIceM2, NonLandIceM2, OpenSeaM2 int64
}

func (c Cell) LandIcePPM() int32 {
	if c.JointKnown {
		return c.areaPPM(c.LandIceM2)
	}
	return min(c.LandPPM, c.IcePPM)
}

func (c Cell) UncoveredLandPPM() int32 {
	if c.JointKnown {
		return c.areaPPM(c.LandNoIceM2)
	}
	return c.LandPPM - c.LandIcePPM()
}

func (c Cell) FixedNonLandIcePPM() int32 {
	if c.JointKnown {
		return c.areaPPM(c.NonLandIceM2)
	}
	return 0
}

func (c Cell) IceSurfacePPM() int32 {
	return c.LandIcePPM() + c.FixedNonLandIcePPM()
}

// OpenSeaPPM is the uncovered surface used in the heat budget. The residual
// from rounding the other cover fractions belongs to the total cover sum;
// a fully covered cell is never assigned a spurious open-water surface.
func (c Cell) OpenSeaPPM() int32 {
	if c.JointKnown && c.OpenSeaM2 == 0 {
		return 0
	}
	return PartsPerMillion - c.UncoveredLandPPM() - c.IceSurfacePPM()
}

// SeaPPM includes the modeled mixed layer beneath fixed non-land cover.
func (c Cell) SeaPPM() int32 {
	if c.JointKnown {
		return c.areaPPM(c.OceanAreaM2())
	}
	return PartsPerMillion - c.LandPPM
}

func (c Cell) BareLandAreaM2() int64 {
	if c.JointKnown {
		return c.LandNoIceM2
	}
	return c.LandAreaM2() - c.IceSurfaceAreaM2()
}

func (c Cell) LandAreaM2() int64 {
	if c.JointKnown {
		return c.LandNoIceM2 + c.LandIceM2
	}
	return c.areaOfPPM(c.LandPPM)
}

func (c Cell) OceanAreaM2() int64 {
	return c.AreaM2 - c.LandAreaM2()
}

func (c Cell) IceSurfaceAreaM2() int64 {
	if c.JointKnown {
		return c.LandIceM2 + c.NonLandIceM2
	}
	return c.areaOfPPM(c.LandIcePPM())
}

// The two supported earth grids have a maximum cell area below 2^39 m².
func (c Cell) areaPPM(area int64) int32 {
	if c.AreaM2 <= 0 {
		return 0
	}
	return int32(area * int64(PartsPerMillion) / c.AreaM2)
}

func (c Cell) areaOfPPM(fraction int32) int64 {
	return c.AreaM2 * int64(fraction) / int64(PartsPerMillion)
}

type Grid struct {
	Rows, Cols int
	Cells      []Cell
}

// Forcing is the original monthly forcing or comparison input: mK, water
// rates in 10⁻⁹ kg/(m² s), mW/m², mm/s, and 10⁻⁷ kg/kg respectively.
type Forcing struct {
	TASMk, PR, PRSN, Evap, RSDSMwM2, WindMmS, Huss1e7 int32
}

// Energy is exact whole-cell energy in joules: Jm2*cellAreaM2 + RemJ, with
// 0 <= RemJ < cellAreaM2 even for negative store or transfer values.
type Energy struct {
	Jm2  int64 `json:"j_m2"`
	RemJ int64 `json:"remainder_j"`
}

type HeatState struct {
	Air  Energy `json:"air"`
	Land Energy `json:"bare_land"`
	Ice  Energy `json:"fixed_ice_surface"`
	Sea  Energy `json:"sea_mixed_layer"`
}

type Temperatures struct {
	AirMK  int32 `json:"air_mk"`
	LandMK int32 `json:"bare_land_mk"`
	IceMK  int32 `json:"fixed_ice_surface_mk"`
	SeaMK  int32 `json:"sea_mixed_layer_mk"`
}

// HeatCover fractions are measured within the named surface, not the cell.
type HeatCover struct {
	LandSnowPPM, IceSnowPPM, NonLandSnowPPM, SeaIcePPM int32
}

// WaterHeatBounds provides nonnegative energy allowances at the water phase
// thresholds and the modeled lower limit of each evaporating surface.
type WaterHeatBounds struct {
	LandMelt, IceMelt, SeaMelt, SeaFreeze Energy
	LandCooling, IceCooling, SeaCooling   Energy
	NonLandIceMelt, NonLandIceCooling     Energy
}

type HeatDay struct {
	State                       HeatState
	Temp                        Temperatures
	Bounds                      WaterHeatBounds
	AbsorbedSW, OutgoingLW      Energy
	SurfaceSWMilliWPerM2        int32
	TOASWMilliWPerM2            int32
	UnrealizedRSDSSWMilliWPerM2 int32
}

// Water stores are whole-cell kilograms. The three remainders are of daily
// rate-to-mass quantization (10⁻⁹ kg), not extra modeled reservoirs.
type WaterState struct {
	VaporKg       int64 `json:"vapor_kg,string"`
	SnowKg        int64 `json:"land_snow_kg,string"`
	NonLandSnowKg int64 `json:"nonland_snow_kg,string"`
	LandLiquidKg  int64 `json:"land_liquid_kg,string"`
	OceanLiquidKg int64 `json:"ocean_liquid_kg,string"`
	SeaIceKg      int64 `json:"sea_ice_kg,string"`
	PrecipRem     int64 `json:"rain_remainder_1e9th_kg"`
	SnowfallRem   int64 `json:"snow_remainder_1e9th_kg"`
	EvapRem       int64 `json:"evap_remainder_1e9th_kg"`
}

type WaterFlux struct {
	PrecipKg, SnowfallKg, EvaporationKg, RunoffKg, MeltKg int64
	SeaFreezeKg, SeaMeltKg, ImportVaporKg, ExportVaporKg  int64
	LandRainKg, SeaRainKg, LandSnowfallKg, SeaSnowfallKg  int64
	LandLiquidEvapKg, SnowEvapKg, OceanLiquidEvapKg       int64
	SeaIceEvapKg                                          int64
	NonLandRainKg, NonLandSnowfallKg, NonLandSnowEvapKg   int64
	NonLandLiquidEvapKg, NonLandMeltKg, NonLandDrainKg    int64
	RequestedEvapKg                                       int64
	SnowExcessRate                                        int32
}

type WaterDay struct {
	State          WaterState
	Flux           WaterFlux
	LandCapacityKg int64
	Latent         HeatState
}

type FloraState struct {
	LiveKgC     int64 `json:"live_kg_c,string"`
	DetritusKgC int64 `json:"detritus_kg_c,string"`
}

type FloraFlux struct {
	AssimilationKgC, TurnoverKgC, RespirationKgC      int64
	AutotrophicRespirationKgC, DetritusRespirationKgC int64
}

type FloraDay struct {
	State FloraState
	Flux  FloraFlux
}

// CellState is the complete dynamic state needed for the next day. Weather
// inputs, temperature and sea-surface diagnostics do not duplicate a store.
type CellState struct {
	Heat  HeatState
	Water WaterState
	Flora FloraState
}

type CellDay struct {
	Heat         HeatDay
	Water        WaterDay
	Flora        FloraDay
	SeaSurfaceMM int64
}

// Ledger values are decimal integers (kg for water, J for heat, kg C for
// flora). Strings avoid overflow and lossy reads of large JSON numbers.
type Ledger struct {
	Opening  string `json:"opening"`
	Closing  string `json:"closing"`
	In       string `json:"in"`
	Out      string `json:"out"`
	Residual string `json:"residual"`
}

type Budget struct {
	Water   Ledger            `json:"water_kg"`
	Heat    Ledger            `json:"heat_j"`
	Flora   Ledger            `json:"flora_kg_c"`
	Process map[string]string `json:"process"`
}

// Band is the area/time-weighted temperature comparison with monthly inputs.
// Month 0 is the aggregate over the days actually visited.
type Band struct {
	Year          int     `json:"year"`
	SouthMilliDeg int32   `json:"south_millideg"`
	NorthMilliDeg int32   `json:"north_millideg"`
	Month         int     `json:"month"`
	Days          int     `json:"days"`
	AreaM2        int64   `json:"area_m2"`
	SimAirMK      float64 `json:"sim_air_mk"`
	InputAirMK    float64 `json:"input_air_mk"`
	BiasMK        float64 `json:"bias_mk"`
	MAEMK         float64 `json:"mae_mk"`
	RMSEMK        float64 `json:"rmse_mk"`
	MaxAbsErrorMK float64 `json:"max_abs_error_mk"`
	MaxDay        int     `json:"max_day"`
	MaxRow        int     `json:"max_row"`
	MaxCol        int     `json:"max_col"`
}

// DayReceipt is the compact value written by the one native globe driver.
// Day 0 is the initial state; day 1 follows one settled 86,400-second step.
type DayReceipt struct {
	Day         int    `json:"day"`
	StateSHA256 string `json:"state_sha256"`
	Budget      Budget `json:"budget"`
}
