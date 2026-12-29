package seaice

import (
	"fmt"
	"math"
)

// EvaporationMinimumSkinK is the existing surface-evaporation payment range
// limit, not a temperature imposed on the ice solution. Ice still solves its
// actual balance and may be colder when no positive sublimation is paid.
const EvaporationMinimumSkinK = 150.0

const sublimationJPerKg = 2_834_000.0 // 2.5e6 vaporization + 334000 fusion.

// EvaporationLimit is an energy-admissibility ceiling for actual sublimation.
// Power terms are W/m² of the covered ice tile. MaximumLatentJ is whole-tile
// joules over Seconds and IceAreaM2, NOT joules per grid-cell square metre.
// Availability of ice, basal liquid, vapor capacity, and requested area shares
// must still be limited independently by the water/host settlement.
type EvaporationLimit struct {
	MinimumSkinK            float64
	NonLatentAtmosphericWM2 float64
	ConductionUpWM2         float64
	MaximumLatentWM2        float64
	MaximumLatentJ          float64
	MaximumSublimationKg    int64
}

// EvaporationWindow bounds a paid ice latent request using the same surface
// balance as Ice. Its monotone residual C(T)=N_noLE(T)+B(T) decreases with T,
// so LE <= max(0,C(150 K)) is necessary to keep positive-evaporation payments
// within the declared effective temperature range. It does not clamp Ts.
//
// The caller supplies the actual covered area and within-cover ice thickness.
// In the existing V1 coverage recipe: Ai=min(Awet,OpeningIceKg/900), and
// hi=OpeningIceKg/(917 Ai). Input.LatentUpWM2 is ignored when computing the
// no-LE boundary. OceanUpWM2 is not an atmospheric/skin heat source and is
// deliberately not added to this window.
func EvaporationWindow(in Input, p Parameters, seconds int64, iceAreaM2 float64) (EvaporationLimit, error) {
	if seconds < 0 || seconds > 1<<53 || !finite(iceAreaM2) || iceAreaM2 < 0 {
		return EvaporationLimit{}, fmt.Errorf("seaice: invalid evaporation window duration or ice area")
	}
	limit := EvaporationLimit{MinimumSkinK: EvaporationMinimumSkinK}
	if iceAreaM2 == 0 {
		return limit, nil
	}
	in.LatentUpWM2 = 0
	if err := validate(in, p); err != nil {
		return EvaporationLimit{}, err
	}
	if in.IceThicknessM <= 0 || p.SurfaceMeltingK < EvaporationMinimumSkinK {
		return EvaporationLimit{}, fmt.Errorf("seaice: invalid ice thickness or effective evaporation temperature range")
	}
	resistance := in.IceThicknessM/p.IceConductivityWMK + in.SnowThicknessM/p.SnowConductivityWMK
	if !finite(resistance) || resistance <= 0 {
		return EvaporationLimit{}, fmt.Errorf("seaice: evaporation resistance exceeds the supported range")
	}
	surface := surfaceFlux(in, p, EvaporationMinimumSkinK, p.IceEmissivity)
	limit.NonLatentAtmosphericWM2 = surface.NetAtmosphericWM2()
	limit.ConductionUpWM2 = (in.FreezingK - EvaporationMinimumSkinK) / resistance
	limit.MaximumLatentWM2 = math.Max(0, limit.NonLatentAtmosphericWM2+limit.ConductionUpWM2)
	limit.MaximumLatentJ = limit.MaximumLatentWM2 * float64(seconds) * iceAreaM2
	if !finite(limit.NonLatentAtmosphericWM2) || !finite(limit.ConductionUpWM2) || !finite(limit.MaximumLatentJ) {
		return EvaporationLimit{}, fmt.Errorf("seaice: evaporation energy exceeds the supported range")
	}
	// Move the represented energy down one ULP before floor-to-kilograms.
	// This is arithmetic conservatism, not an adjustable physical factor;
	// the exact paid wide-J chain remains the host's responsibility.
	kg := math.Floor(math.Nextafter(limit.MaximumLatentJ, 0) / sublimationJPerKg)
	if kg >= 0x1p63 {
		return EvaporationLimit{}, fmt.Errorf("seaice: evaporation allowance exceeds integer kilograms")
	}
	limit.MaximumSublimationKg = int64(kg)
	return limit, nil
}
