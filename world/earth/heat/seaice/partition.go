package seaice

import "fmt"

// SeaInput partitions the actually exposed sea domain, excluding a fixed
// nonland ice shelf. IceAreaM2 is the area occupied by evolving floating ice;
// the complement is open water. Thicknesses apply within IceAreaM2.
type SeaInput struct {
	ExposedSeaAreaM2 int64
	IceAreaM2        int64
	Ice              Input
	OpenWater        Input
}

// Boundary reports both skin temperatures rather than presenting a mixed
// temperature as either sea-surface or ice-surface temperature. Aggregated
// fluxes are per m² of exposed sea, not the whole mixed grid cell.
type Boundary struct {
	Ice, OpenWater         Flux
	IceFraction            float64
	AbsorbedShortwaveWM2   float64
	AbsorbedLongwaveWM2    float64
	OutgoingLongwaveWM2    float64
	SensibleUpWM2          float64
	LatentUpWM2            float64
	OceanSensibleChangeWM2 float64
	IceSurfaceMeltWM2      float64
	IceBasalFreezeWM2      float64
	SurfaceBalanceErrorWM2 float64
}

// Sea excludes the ocean mixed layer from direct radiation and turbulent
// exchange on the ice-covered fraction. Covered-ocean sensible heat changes
// only by the specified, payable OceanUpWM2; bottom phase energy is separate.
func Sea(in SeaInput, p Parameters) (Boundary, error) {
	if in.ExposedSeaAreaM2 < 0 || in.IceAreaM2 < 0 || in.IceAreaM2 > in.ExposedSeaAreaM2 {
		return Boundary{}, fmt.Errorf("seaice: invalid exposed sea and ice areas")
	}
	if in.ExposedSeaAreaM2 == 0 {
		return Boundary{}, nil
	}
	fraction := float64(in.IceAreaM2) / float64(in.ExposedSeaAreaM2)
	var ice, water Flux
	var err error
	if in.IceAreaM2 > 0 {
		ice, err = Ice(in.Ice, p)
		if err != nil {
			return Boundary{}, err
		}
	}
	if in.IceAreaM2 < in.ExposedSeaAreaM2 {
		water, err = Water(in.OpenWater, p)
		if err != nil {
			return Boundary{}, err
		}
	}
	open := 1 - fraction
	return Boundary{
		Ice: ice, OpenWater: water, IceFraction: fraction,
		AbsorbedShortwaveWM2:   fraction*ice.AbsorbedShortwaveWM2 + open*water.AbsorbedShortwaveWM2,
		AbsorbedLongwaveWM2:    fraction*ice.AbsorbedLongwaveWM2 + open*water.AbsorbedLongwaveWM2,
		OutgoingLongwaveWM2:    fraction*ice.OutgoingLongwaveWM2 + open*water.OutgoingLongwaveWM2,
		SensibleUpWM2:          fraction*ice.SensibleUpWM2 + open*water.SensibleUpWM2,
		LatentUpWM2:            fraction*ice.LatentUpWM2 + open*water.LatentUpWM2,
		OceanSensibleChangeWM2: open*water.NetAtmosphericWM2() - fraction*ice.OceanUpWM2,
		IceSurfaceMeltWM2:      fraction * ice.SurfaceMeltWM2,
		IceBasalFreezeWM2:      fraction * ice.BasalFreezeWM2,
		SurfaceBalanceErrorWM2: fraction * ice.SurfaceBalanceErrorWM2,
	}, nil
}
