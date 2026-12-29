# Use solar evolution and orbital light

Replay a short stellar evolution, compare reaction models, or calculate top-of-atmosphere light for your own model.

## Run one stellar step and verify it

From the source root in Bash, set `work` to an existing absolute directory outside the checkout with no `sun` child.

```bash
go run -mod=readonly ./hosts/solar/cmd/sun run -out "$work/sun" -until 1 -json
go run -mod=readonly ./hosts/solar/cmd/sun verify -out "$work/sun" -json
```

Expect `step: 1`, two frames including step 0, and the same `origin_root` in both reports. The archive and `solar.json` must agree on replay. The default new model is SF-III; use `-model v1` on a new run only if you want the earlier stellar recipe. For a resumed ledger, keep its recorded recipe. Each solar step represents 45.7 million years. A short run does not reach the calibrated endpoint, reproduce the orbital study, or compare the whole structure against the sky.

Three independent ways to read the result:

- **History:** verify the ledger and export. A missing or changed export is not a new physical result.
- **Scale:** the initial model luminosity in this run is about 0.7213 times the nominal solar luminosity, `3.828e26` W. The model value is not a measurement of the young Sun.
- **Internal consistency:** set R to the model radius in metres, T to the effective temperature in K, and L to the luminosity in W. The relative residual `abs(4*pi*R^2*5.670374419e-8*T^4/L - 1)` is expected within `3e-9` on the recorded fixture. Doubling R and quadrupling L would still satisfy this same relation. It cannot validate the scale.

For a CNO-off experiment, `sun fork -from A -at N -out B` inherits through step N and switches CNO off for subsequent steps; use a fresh B. `sun calibrate` is a separate refit, not a verification step. To run the orbit host, first complete the stellar model through step 100; `sun orbit -out A -until N` advances the separate 100-Julian-year steps up to 210 and writes `insolation.json`. Verify both with `sun verify -out A -orbit`. Here `sun` denotes the same source command as above.

## Use or compare the embedded reference data

```bash
go run -mod=readonly ./hosts/solar/cmd/sun pep -json
```

No ledger is needed. `sf_iii_eq20_full_profile_pep_flux` is about 1.084 × 10⁸ cm⁻² s⁻¹ versus `b23_pep_model_flux` of 1.447 × 10⁸. B23 is a model prediction. The SF-III calculation weights local pep/pp ratios by pp production and uses equation (20)'s `1 + 0.02*(T6 - 16)`, where T6 is in millions of kelvin. The alternate bracket moves closer to B23 but is a sensitivity check, not a correction to the printed equation. The strict interval `10 < T6 < 16` accounts for about 0.8765 of the full-profile pp weight, not a new normalization.

Call `sf3.Load()` from `github.com/origin-realm/origin/world/solar/sf3` to use the bundled AAG21 profiles and fluxes (`Points`, `Flux`) and BiSON inversions (`Sound`, `Density`) independently. Match inversion samples by radius, not row number. Reuse the credits and terms in `world/solar/sf3/data/README.md` with the archived tables and S-factors. Shared reaction inputs make B23 agreement a model comparison, not independent observational validation. The source does not ship opacity or equation-of-state tables.

## Calculate light for a separate model

Import `github.com/origin-realm/origin/world/solar/orbit`. For a daily mean at one latitude, `orbit.Daily(elements, orbit.NominalLuminosityW, latitudeDeg, modelDay)` returns W/m² including night. For modern opening elements use `orbit.Elements(orbit.Initial())`. The idealized year is 365 days, day 0 is January 1 midnight, and the equinox is at 79.5. Use signed north-positive latitude in degrees. A valid result is finite and nonnegative, and zero can mean polar night. It is not surface irradiance or an ephemeris.

For light over an interval rather than a daily mean, combine `orbit.NewPointSun` with `github.com/origin-realm/origin/world/earth/heat/shortwave`. For example, using a circular orbit for a simple equatorial check:

```go
point, err := orbit.NewPointSun(orbit.Result{
    ObliquityDeg: 23.44, SemiMajorAxisAU: 1,
}, 1361, 0, 0)
if err != nil {
    return err
}
const start = 12 * 3600 // Model noon at longitude zero.
dose, err := shortwave.Integrate(120, point.CurvatureBound(), 0.1, 0.001,
    func(elapsed float64) float64 { return point.SignedFlux(start + elapsed) })
if err != nil {
    return err
}
fmt.Println(dose.IncidentJPerM2, dose.RetainedJPerM2)
```

Use this inside a Go function that returns `error`, with `fmt` and the two imports above. Inputs here are 1-AU irradiance in W/m², coordinates in degrees, a 120-second interval, tolerance in J/m², and cooling in s⁻¹. Expect positive incident dose and a smaller positive retained dose. The sampler must stay signed below the geometric horizon; the integrator clips it. For a custom sampler, supply a valid curvature bound on the whole interval or the interpolation tolerance does not apply. Retained J/m² is not a body temperature: you still need the opening heat, exposed area, absorptance and sinks. No atmosphere, cloud, or terrain shade is calculated.

## Use the engineering commands only with matching inputs

- `go run -mod=readonly ./hosts/solar/cmd/sun eclipse help` shows geometry, hindcast and sealed-ledger operations. The original research inputs, ledgers, and reproduction script are not included. Hindcast references are predictions and are not the same as historical ground observations. Do not use this as a forecast service.
- `go run -mod=readonly ./hosts/solar/cmd/sky -history "$orbit_history"` expects the orbit's original `history.jsonl` through step 210 (set `orbit_history` to `A/orbit/history.jsonl` for the run above). In the report inspect `replay_209_to_210`, whose rows give angular distances and limits in degrees. Its optional independent comparison and archive modes need external data such as a local JPL reference and matching star rows/metadata; the short stellar smoke run does not produce those.
- `go run -mod=readonly ./hosts/solar/cmd/sky-audit -steps-per-day 2 < "$step_210_json" > "$work/sky-states.bin"` is a research utility. Supply the original orbit `State` JSON at step 210, not a history envelope or a stellar frame. It writes 731 little-endian daily rows with Cartesian positions and velocities and the spin vector, not a user-readable sky report or a separate observational reference. Choose an unused output path.

## Map eclipse visibility at your sites

Use `eclipse-map` to turn your station CSV into a GeoJSON point layer. Use UTF-8 without a BOM and the exact header `id,name,lat_deg,lon_deg,elevation_m`. Supply at least one site, with unique, nonempty IDs and no surrounding whitespace in IDs. Names cannot be blank; quote names containing commas. Use finite latitude in −90 to 90°, longitude in −180 to 180°, and WGS84 ellipsoid height in −500 to 10,000 m.

With the reference Go 1.26.7 toolchain, run from the source root in Bash. Set `work` to a scratch directory and `sites` to your CSV's absolute path. Choose unused output paths.

```bash
go build -mod=readonly -buildvcs=false -trimpath -o "$work/eclipse-map" ./cmd/eclipse-map &&
"$work/eclipse-map" -date 2027-02-06 -dut1 -0.15545 -dut1-next -0.15637 < "$sites" > "$work/eclipse.geojson"
```

All three flags are required. `-date` is the UTC date of greatest eclipse, not the local date at a station; supported dates are 2026-01-01 through 2027-06-30. `-dut1` and `-dut1-next` are UT1−UTC in seconds at 00:00 UTC that day and the next, each in −0.9 to 0.9. The sample uses published predictions for those specific midnights. Supply your own values for a different date; there is no lookup. The model interpolates DUT1, assumes TAI−UTC = 37 s, and does not handle leap seconds.

On exit 0, open the `FeatureCollection` in a GIS and check `status: "unsealed_preview"`. Coordinates are `[longitude, latitude]`. Filter `kind: "site"` and inspect `visibility` and, when present, `visible_start_utc` and `visible_end_utc`; `event_eclipse_type` applies to the whole event, not the site. `centerline_sample` points are not path edges, and `greatest` is not a local maximum. A horizon-limited interval may omit contacts; it does not guarantee a visible ring. If the command fails, do not use the output file. “No central eclipse found” does not rule out a partial eclipse: non-central events are not evaluated.

The preview does not seal a ledger or establish accuracy bounds. It uses a flat geometric horizon and omits terrain, horizon dip, refraction, weather, and lunar limb relief. Do not use its timings for safety-critical decisions.
