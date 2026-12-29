# Point shortwave dose

Use this package when the timing of light inside an interval matters. For a
daily zonal average or a prescribed monthly ground-flux allocation, use the
existing calendar instead.

A signed sample is horizontal top-of-atmosphere irradiance in W/m² before
horizon clipping. A negative value is below the geometric horizon, not a
physical negative power. `Integrate` returns incident J/m² and the same dose
weighted at the interval end by exponential cooling. Incident and retained
energy are separate: the retained term is not the total heat of a body. A body
model must separately account for its opening heat, exposure area, absorptance,
heat sinks and chemical reserve.

For a point on the idealized 365-day mean-solar clock, use `orbit.PointSun`
from `world/solar/orbit` as the signed sampler and curvature source. For example:

```go
point, err := orbit.NewPointSun(orbit.Result{
    Eccentricity: 0.018994, ObliquityDeg: 22.949,
    PerihelionDeg: 114.42, SemiMajorAxisAU: 1,
}, 1361, 62.083, -176.333)
if err != nil {
    return shortwave.Dose{}, err
}
const modelSecond = 0 // January 1 midnight at longitude zero.
return shortwave.Integrate(120, point.CurvatureBound(), 0.0005, 0.001,
    func(elapsed float64) float64 { return point.SignedFlux(modelSecond + elapsed) })
```

The point clock accepts eccentricities from 0 through 0.10, including the
present-day-like and glacial Earth profiles used here. It rejects very
elongated orbits rather than extrapolating the numerical model toward
parabolic trajectories. The existing daily orbital calculation is unchanged.

This uses the historical nominal irradiance at 1 AU; the library does not
choose a solar constant for the caller. The clock is neither UTC nor a
reconstructed calendar. No rays are traced through atmosphere or terrain.
There is no diffuse light, cloud, shade, measured surface flux, or organism
calibration.

For a different sampler, the caller must supply a valid upper bound on the
absolute second derivative across the entire interval. Do not pass a clipped
or discontinuous sampler with a curvature bound for its unclipped curve. With
a valid bound `M`, the interpolation error on a panel of width `h` is at most
`M*h*h*h/12` in each integral. The nonnegative cooling weight is at most one.
A panel can be skipped only when its chord and the maximum interpolation
departure prove darkness. The error contract does not include floating-point
rounding, uncertainty of the sampler, or error in a caller's units.

