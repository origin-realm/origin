package model

// WideJ is a signed 128-bit whole-cell energy in two's-complement form. The
// wider representation is necessary when moving exact joules between cells
// of unlike areas; it is not an area-normalized Energy.
type WideJ struct {
	High int64
	Low  uint64
}

type AirColumnGeometry struct {
	MassKg    float64
	AltitudeM float64
	AreaM2    int64
}

type AirFaceGeometry struct {
	From, To      int
	FactorKgPerM2 float64
	EastWest      bool
}

type AirMesh struct {
	Rows, Cols int
	Cells      []AirColumnGeometry
	Faces      []AirFaceGeometry
}

// Face transfers use a canonical pair From < To. A positive value leaves
// From and enters To; water and sensible energy can move in either direction.
type FaceTransfer struct {
	From, To int
	VaporKg  int64
	DryAirJ  WideJ
}

type AirTransfer struct {
	Air      []Energy
	VaporKg  []int64
	Faces    []FaceTransfer
	Substeps int
}

type SeaFaceTransfer struct {
	From, To int
	LiquidKg int64
	J        WideJ
}

type SeaTransfer struct {
	Sea      []Energy
	LiquidKg []int64
	Faces    []SeaFaceTransfer
	Substeps int
}

// V2IceReservoir carries both solid-water mass and sensible energy relative
// to the model's melting reference, in addition to the mass's latent energy.
type V2IceReservoir struct {
	MassKg   int64
	Sensible Energy
}

// V2IceState is not part of CellState or the V1 checkpoint encoding. The
// land-ice snow field is a split of WaterState.SnowKg, not extra mass.
type V2IceState struct {
	LandIceSnowKg                             int64
	BareSnowSensible, LandIceSnowSensible     Energy
	NonLandSnowSensible                       Energy
	LandSMB, ShelfSMB, Iceberg                V2IceReservoir
	LandSMBRem, ShelfSMBRem                   int64
	LandOpeningSnowKg, LandPersistentSnowKg   int64
	ShelfOpeningSnowKg, ShelfPersistentSnowKg int64
}

type V2CellState struct {
	Physical CellState
	Ice      V2IceState
}

type WaterV2Demand struct {
	RainKg, SnowKg, DewKg, EvapKg int64
}

// MarinePhaseGrants contains the heat solver's payable phase amounts. Basal
// freeze may be negative (basal melt); the other fields are nonnegative.
type MarinePhaseGrants struct {
	OpenFreeze, OpenMelt, BasalFreeze, SurfaceMelt Energy
}

type V2MarinePhase struct {
	OpenFreezeKg, OpenMeltKg, BasalFreezeKg, BasalMeltKg, SurfaceMeltKg int64
}

// MarineEvapGrants splits the sea-surface request by its real exposed
// components. IceSkinCooling is paid only by the ice-surface energy window.
type MarineEvapGrants struct {
	IceAreaNumerator900              int64
	IceSkinCooling, OpenWaterCooling Energy
	IceSkinMK                        int32
}

type V2MarineEvap struct {
	IceAreaNumerator900                                                int64
	OpenRequestedKg, IceRequestedKg                                    int64
	OpenPaidKg, IcePaidKg                                              int64
	OpenUnmetWaterKg, IceUnmetWaterKg, OpenUnmetHeatKg, IceUnmetHeatKg int64
	OpenDewRequestedKg, IceDewRequestedKg, OpenDewPaidKg, IceDewPaidKg int64
	OpenFrostKg, IceFrostKg                                            int64
}

type WaterV2Prepared struct {
	SplitMarineEvap    bool
	MarineEvap         V2MarineEvap
	MarineEvapGrants   MarineEvapGrants
	MarineHandled      bool
	MarinePhase        V2MarinePhase
	IceFlux            V2IceFlux
	HasIce             bool
	Ice                V2IceState
	Day                WaterDay
	Requested, Paid    WaterV2Demand
	LandIceSnowKg      int64
	LandIceEvapHeat    Energy
	NonLandIceEvapHeat Energy
}

// V2WaterParams provides a separate integration point for the new water law;
// the legacy law takes no V2 parameters.
type V2WaterParams struct {
	DayOfYear                                   int // 1..365; used by the fixed annual solid-water release policy.
	LandCalvingConnected, ShelfCalvingConnected bool
	IcebergMelt                                 Energy
}

// V2SnowFlux distinguishes the actual water and signed cold-content transfer
// for each snow surface. Conduction is positive into the snow reservoir.
type V2SnowFlux struct {
	SnowfallKg, EvapKg, LiquidEvapKg, MeltKg int64
	EvapCold, MeltCold, Conduction           Energy
}

type V2IceFlux struct {
	Bare, Land, Shelf                  V2SnowFlux
	LandSMBIn, ShelfSMBIn, IcebergMelt V2IceReservoir
	IcebergWarming                     Energy
	LandStrandedKg, ShelfStrandedKg    int64
}

type WaterV2Result struct {
	MarineEvap                                 V2MarineEvap
	IceFlux                                    V2IceFlux
	Ice                                        V2IceState
	Day                                        WaterDay
	Requested, Paid, Unmet                     WaterV2Demand
	LandCalvingKg, FixedNonLandCalvingKg       int64
	LandCalvingHeatJ, FixedNonLandCalvingHeatJ WideJ
}

// PhysicalInputs uses explicit availability flags so a measured zero is
// visible as data and not confused with a missing forcing.
type PhysicalInputFlags uint16

const (
	HasDownwellingLongwave PhysicalInputFlags = 1 << iota
	HasSurfacePressure
	HasWindVector
	HasSeaIceFraction
)

type PhysicalInputs struct {
	Present                   PhysicalInputFlags
	DownwellingLongwaveMwM2   int32
	SurfacePressurePa         int32
	SurfacePressureDeciPa     int32
	WindEastMmS, WindNorthMmS int32
	SeaIcePPM                 int32
}

type V2Drivers struct {
	DayOfYear   int   // 1-based on the pinned 365-day calendar
	CO2MilliPPM int32 // active physiological forcing
	Physical    PhysicalInputs
}

// V2CellTrace belongs to the current day only. Receipts retain budgets and
// digests rather than placing this full trace inside a native journal.
type V2CellTrace struct {
	SettlementTemp                Temperatures
	WaterParams                   V2WaterParams
	LandCalvingTo, ShelfCalvingTo int
	Radiated                      HeatDay
	Emitted                       WaterV2Prepared
	AirAfter                      Energy
	VaporAfterKg                  int64
	SeaAfter                      Energy
	SeaLiquidAfterKg              int64
	Settled                       WaterV2Result
	Flora                         FloraDay
	Temperature                   Temperatures
	RunoffInKg                    int64
	CalvingInKg                   int64
	CalvingInHeatJ                WideJ
	CalvingTo                     int
}
