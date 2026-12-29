// Package heat advances a column with one atmosphere and separate ground,
// permanent land ice and seawater mixed-layer heat stores. It does not advect
// heat between cells or predict clouds. Water advances latent stores separately.
package heat

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/heat/profile"
	"github.com/origin-realm/origin/world/earth/model"
)

const (
	air = iota
	land
	ice
	sea
	reservoirCount
)

const (
	perMillion = 1_000_000
	seaLevelPa = 101_325
	gravity    = 9.80665
	airCp      = 1004   // J/(kg K), constant dry-air heat capacity.
	airGas     = 287.05 // J/(kg K).
	scaleM     = 8400   // Hydrostatic scale height for the column mass.
	lapseKPerM = 0.0065 // Reference tropospheric lapse rate; no simulated profile.

	groundCapacity = 1_800_000        // J/(m² K), a 1 m active soil layer.
	iceCapacity    = 917 * 2050       // J/(m² K), a 1 m active ice layer.
	seaCapacity    = 1025 * 3990 * 50 // J/(m² K), a 50 m mixed layer without deep exchange.

	baseLandAlbedo = 0.20
	landIceAlbedo  = 0.65
	snowAlbedo     = 0.80
	seaAlbedo      = 0.06
	seaIceAlbedo   = 0.60
	// Broadband reference values, not fit against the target tas. CLIMBER-X
	// Appendix C uses 0.06 diffuse seawater albedo and 0.98 LW emissivity;
	// here a single 0.98 surface emissivity covers all tiles.
	// https://gmd.copernicus.org/articles/15/5905/2022/#appendixC
	surfaceEmissivity = 0.98
	stefanBoltzmann   = 5.670374419e-8 // W/(m² K⁴).
	// Fixed grey-atmosphere closure, not LGM atmospheric observations. The
	// window and shortwave partition are simple approximations to the scales
	// in Trenberth et al. (2009), doi:10.1175/2008BAMS2634.1, Fig. 1. Use the
	// air near the surface for downward IR; emit upward at 5.5 km above it.
	airEmissivity         = 0.90
	airShortwaveShare     = 0.50 // Of TOA that does not arrive at the ground.
	emissionHeightM       = 5500
	bulkTransfer          = 0.0012  // Neutral dimensionless sensible heat transfer coefficient.
	minimumCoolingMK      = 150_000 // Bound evaporation in the coupled water step, not a daily heat clamp.
	freshwaterFreezingMK  = 273_150
	seawaterFreezingMK    = 271_350 // −1.8 °C; salinity is not a simulated field.
	physicsSubsteps       = 2
	secondsPerPhysicsStep = secondsPerDay / physicsSubsteps
	maxSupportedRadiation = 1_500_000 // mW/m²; also bounds daily integer disaggregation.
)

type geometry struct {
	area        int64
	pressurePa  float64
	heightMeanM float64
	iceLandArea int64
	fraction    [reservoirCount]float64
	tileArea    [reservoirCount]int64   // Thermal mass footprint, including sea under fixed cover.
	capacity    [reservoirCount]float64 // Per m² of whole cell; no area for a missing tile.
	airOffsetsK [reservoirCount]float64 // Local air temperature relative to the column value.
}

func geometryFor(cell model.Cell) (geometry, error) {
	if cell.AreaM2 < 1 || cell.AreaM2 > 1<<39 || cell.LatitudeMilliDeg < -90_000 || cell.LatitudeMilliDeg > 90_000 ||
		!validPPM(cell.LandPPM) || !validPPM(cell.IcePPM) || cell.LandElevationDM < -100_000 || cell.LandElevationDM > 100_000 {
		return geometry{}, fmt.Errorf("invalid heat geometry at row %d col %d", cell.Row, cell.Col)
	}
	if cell.JointKnown && (cell.LandIceM2 < 0 || cell.LandIceM2 > cell.AreaM2 ||
		cell.LandNoIceM2 < 0 || cell.LandNoIceM2 > cell.AreaM2 ||
		cell.NonLandIceM2 < 0 || cell.NonLandIceM2 > cell.AreaM2 ||
		cell.OpenSeaM2 < 0 || cell.OpenSeaM2 > cell.AreaM2 ||
		cell.LandIceM2+cell.LandNoIceM2+cell.NonLandIceM2+cell.OpenSeaM2 != cell.AreaM2) {
		return geometry{}, fmt.Errorf("invalid joint heat areas at row %d col %d", cell.Row, cell.Col)
	}
	landBare, iceSurface, ocean := cell.BareLandAreaM2(), cell.IceSurfaceAreaM2(), cell.OceanAreaM2()
	openSea := cell.OpenSeaM2
	if !cell.JointKnown {
		// With no nonland-cover information, the whole sea is exposed.
		openSea = ocean
		landBare = cell.LandAreaM2() - iceSurface
	}
	area := float64(cell.AreaM2)
	fraction := [reservoirCount]float64{
		air:  1,
		land: float64(landBare) / area,
		ice:  float64(iceSurface) / area,
		sea:  float64(openSea) / area,
	}
	iceLandArea := cell.LandAreaM2() - landBare
	var iceLandShare float64
	if iceSurface > 0 {
		iceLandShare = float64(iceLandArea) / float64(iceSurface)
	}
	// Do not use cell.ElevationDM, which includes sea floor. Treat negative
	// land heights in the coarse reconstruction as coastal reference height.
	landHeight := max(0, float64(cell.LandElevationDM)/10)
	heightMean := landHeight * float64(cell.LandAreaM2()) / area
	pressure := seaLevelPa * math.Exp(-heightMean/scaleM)
	return geometry{
		area: cell.AreaM2, fraction: fraction, pressurePa: pressure, heightMeanM: heightMean, iceLandArea: iceLandArea,
		tileArea: [reservoirCount]int64{air: cell.AreaM2, land: landBare, ice: iceSurface, sea: ocean},
		capacity: [reservoirCount]float64{
			air: airCp * pressure / gravity, land: fraction[land] * groundCapacity,
			ice: fraction[ice] * iceCapacity, sea: float64(ocean) / area * seaCapacity,
		},
		airOffsetsK: [reservoirCount]float64{
			land: (heightMean - landHeight) * lapseKPerM,
			ice:  (heightMean - landHeight*iceLandShare) * lapseKPerM,
			sea:  heightMean * lapseKPerM,
		},
	}, nil
}

func validPPM(value int32) bool { return value >= 0 && value <= perMillion }

// Initialize uses a smooth, latitude/elevation-dependent starting guess; it
// neither reads the January tas nor prescribes later temperatures. The first
// year is a transient from this explicit, non-equilibrated initial condition.
func Initialize(cell model.Cell, _ model.Forcing) (model.HeatState, error) {
	g, err := geometryFor(cell)
	if err != nil {
		return model.HeatState{}, err
	}
	sinLat := math.Sin(float64(cell.LatitudeMilliDeg) * degrees / 1000)
	sinLat2 := sinLat * sinLat
	airK := 288 - 42*sinLat2 - lapseKPerM*g.heightMeanM
	landK := airK + g.airOffsetsK[land]
	seaMK := max(seawaterFreezingMK, int64(math.Round(295_000-25_000*sinLat2)))
	iceMK := min(freshwaterFreezingMK, int64(math.Round((airK+g.airOffsetsK[ice]-4)*1000)))
	return model.HeatState{
		Air: amount(g.capacity[air]*airK, g.area), Land: amount(g.capacity[land]*landK, g.area),
		Ice: amountAtMK(g.tileArea[ice], iceCapacity, iceMK, g.area),
		Sea: amountAtMK(g.tileArea[sea], seaCapacity, seaMK, g.area),
	}, nil
}

// Step uses same-day average radiative forcing throughout its two substeps.
// Snow/sea ice coverage comes from the previous water state. Sea ice changes
// the ocean tile's radiative boundary; its share of the net flux goes into
// the same mixed-layer sensible store before water's sea-ice phase settlement.
// No independent sea-ice skin temperature or conduction is implied.
func Step(cell model.Cell, day int, forcing model.Forcing, prior model.HeatState, cover model.HeatCover) (model.HeatDay, error) {
	g, err := geometryFor(cell)
	if err != nil {
		return model.HeatDay{}, err
	}
	if day < 0 || day >= daysPerYear || cell.Row < 0 || cell.Row >= cell.GridRows ||
		forcing.RSDSMwM2 < 0 || forcing.RSDSMwM2 > maxSupportedRadiation || forcing.WindMmS < 0 || forcing.WindMmS > 100_000 ||
		!validPPM(cover.LandSnowPPM) || !validPPM(cover.IceSnowPPM) || !validPPM(cover.NonLandSnowPPM) || !validPPM(cover.SeaIcePPM) {
		return model.HeatDay{}, fmt.Errorf("invalid heat forcing on day %d row %d col %d", day, cell.Row, cell.Col)
	}
	var calendar *profile.Calendar
	switch cell.GridRows {
	case 36:
		calendar, err = solar5()
	case 360:
		calendar, err = solar05()
	default:
		return model.HeatDay{}, fmt.Errorf("unsupported number of heat grid rows: %d", cell.GridRows)
	}
	if err != nil {
		return model.HeatDay{}, err
	}
	sun, err := calendar.Lookup(cell.Row, day, forcing.RSDSMwM2)
	if err != nil {
		return model.HeatDay{}, err
	}
	r := radiation{toaMW: sun.TOAMWPerM2, surfaceMW: sun.SurfaceMWPerM2, unrealizedMW: sun.UnrealizedMWPerM2}
	shortwave := absorbedShortwave(g, r, cover)
	var absorbed [reservoirCount]model.Energy
	for i, watts := range shortwave {
		absorbed[i] = amount(watts*secondsPerPhysicsStep, g.area)
	}
	ledger := dailyLedger{area: g.area, state: unpack(prior)}
	wind := float64(forcing.WindMmS) / 1000
	for range physicsSubsteps {
		temperature, err := g.temperatures(ledger.state)
		if err != nil {
			return model.HeatDay{}, err
		}
		applyRadiation(&ledger, g, temperature, absorbed)
		temperature, err = g.temperatures(ledger.state)
		if err != nil {
			return model.HeatDay{}, err
		}
		applySensible(&ledger, g, temperature, wind)
		if ledger.err != nil {
			return model.HeatDay{}, ledger.err
		}
	}
	temperature, err := g.temperatures(ledger.state)
	if err != nil {
		return model.HeatDay{}, err
	}
	bounds, err := g.waterBounds(ledger.state)
	if err != nil {
		return model.HeatDay{}, err
	}
	return model.HeatDay{
		State: pack(ledger.state), Temp: reported(temperature), Bounds: bounds,
		AbsorbedSW: ledger.absorbed, OutgoingLW: ledger.outgoing,
		SurfaceSWMilliWPerM2: r.surfaceMW, TOASWMilliWPerM2: r.toaMW,
		UnrealizedRSDSSWMilliWPerM2: r.unrealizedMW,
	}, nil
}

// Temperatures is also used after water transfers latent energy. An absent
// surface reports zero with its zero area fraction, not a physical Kelvin value.
func Temperatures(cell model.Cell, state model.HeatState) (model.Temperatures, error) {
	g, err := geometryFor(cell)
	if err != nil {
		return model.Temperatures{}, err
	}
	temperature, err := g.temperatures(unpack(state))
	return reported(temperature), err
}

func (g geometry) temperatures(state [reservoirCount]model.Energy) ([reservoirCount]float64, error) {
	var t [reservoirCount]float64
	for i, energy := range state {
		if energy.RemJ < 0 || energy.RemJ >= g.area || (g.capacity[i] == 0 && energy != (model.Energy{})) {
			return t, fmt.Errorf("noncanonical or absent heat store %d: %+v", i, energy)
		}
		if g.capacity[i] > 0 {
			t[i] = (float64(energy.Jm2) + float64(energy.RemJ)/float64(g.area)) / g.capacity[i]
			if t[i] <= 0 || t[i] > 1000 {
				return t, fmt.Errorf("nonphysical heat store %d temperature %g K", i, t[i])
			}
		}
	}
	return t, nil
}

func reported(t [reservoirCount]float64) model.Temperatures {
	return model.Temperatures{
		AirMK: int32(math.Round(t[air] * 1000)), LandMK: int32(math.Round(t[land] * 1000)),
		IceMK: int32(math.Round(t[ice] * 1000)), SeaMK: int32(math.Round(t[sea] * 1000)),
	}
}

func absorbedShortwave(g geometry, r radiation, cover model.HeatCover) [reservoirCount]float64 {
	ground := float64(r.surfaceMW) / 1000
	landIce := float64(g.iceLandArea) / float64(g.area)
	nonLandIce := float64(g.tileArea[ice]-g.iceLandArea) / float64(g.area)
	iceAbsorption := landIce*(1-albedo(landIceAlbedo, snowAlbedo, cover.IceSnowPPM)) +
		nonLandIce*(1-albedo(landIceAlbedo, snowAlbedo, cover.NonLandSnowPPM))
	return [reservoirCount]float64{
		air:  airShortwaveShare * float64(r.toaMW-r.surfaceMW) / 1000,
		land: ground * g.fraction[land] * (1 - albedo(baseLandAlbedo, snowAlbedo, cover.LandSnowPPM)),
		ice:  ground * iceAbsorption,
		sea:  ground * g.fraction[sea] * (1 - albedo(seaAlbedo, seaIceAlbedo, cover.SeaIcePPM)),
	}
}

func albedo(clear, covered float64, ppm int32) float64 {
	return clear + (covered-clear)*float64(ppm)/perMillion
}

func blackbody(t float64) float64 {
	t = max(0, t)
	t2 := t * t
	return stefanBoltzmann * t2 * t2
}

func applyRadiation(ledger *dailyLedger, g geometry, t [reservoirCount]float64, absorbed [reservoirCount]model.Energy) {
	for i, gain := range absorbed {
		ledger.credit(i, gain)
	}
	ledger.escape(air, airEmissivity*blackbody(t[air]-emissionHeightM*lapseKPerM)*secondsPerPhysicsStep)
	for i := land; i < reservoirCount; i++ {
		// Permanent nonland ice has its own active layer. The underlying
		// seawater has no direct sky/turbulent contact there and no modeled
		// conductive coupling to that fixed cover in this first column.
		if g.fraction[i] == 0 {
			continue
		}
		areaEmissivity := g.fraction[i] * surfaceEmissivity
		up := areaEmissivity * blackbody(t[i])
		down := areaEmissivity * blackbody(t[air]+g.airOffsetsK[i])
		ledger.escape(i, (1-airEmissivity)*up*secondsPerPhysicsStep)
		ledger.exchange(i, air, airEmissivity*(up-down)*secondsPerPhysicsStep)
	}
}

// Backward-Euler energy exchange for a star of surfaces coupled to one air
// column. The simultaneously solved air value avoids overstepping equilibrium
// at large exchange rates. Positives are from a tile to the atmosphere.
func applySensible(ledger *dailyLedger, g geometry, t [reservoirCount]float64, wind float64) {
	density := g.pressurePa / (airGas * t[air])
	fullAreaExchange := density * airCp * bulkTransfer * wind * secondsPerPhysicsStep
	var effective [reservoirCount]float64
	demand, capacity := g.capacity[air]*t[air], g.capacity[air]
	for i := land; i < reservoirCount; i++ {
		if g.fraction[i] == 0 {
			continue
		}
		exchange := g.fraction[i] * fullAreaExchange
		effective[i] = exchange * g.capacity[i] / (exchange + g.capacity[i])
		demand += effective[i] * (t[i] - g.airOffsetsK[i])
		capacity += effective[i]
	}
	newAir := demand / capacity
	for i := land; i < reservoirCount; i++ {
		ledger.exchange(i, air, effective[i]*(t[i]-g.airOffsetsK[i]-newAir))
	}
}
