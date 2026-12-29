# Follow up a red Earth equation

These IDs identify recorded model–reference comparisons, not commands or recipe names. A red result means that comparison was outside its threshold on the named fixture. An improvement on a separate route does not change the historical row, retest a saved world, or select a new world recipe. Other IDs have no follow-up evidence recorded here.

| Recorded ID | What can you check separately? |
| --- | --- |
| `ray_toa_band` | [Same fixture: latitude integration in `numerics-v2`](#latitude-band-radiation) |
| `sea_pressure` | [Same two-box problem: tighter pressure solve](#free-surface-pressure) |
| `sea_pressure_mass` | [Same two-box problem: paid mass](#free-surface-pressure) |
| `sea_pressure_advect` | [Same two-box problem: sensible heat carried by paid mass](#free-surface-pressure) |
| `ray_rf_co2_published` | [Reproduce the printed-input discrepancy](#printed-co2-forcing) |
| `cloud_liq_fall_continuous` | [Compare the daily rule and a continuous reference](#cloud-fallout) |
| `cloud_ice_fall_continuous` | [Compare the daily rule and a continuous reference](#cloud-fallout) |
| `sea_standard_freezing` | [Compare the fixed model value with the reference](#standard-seawater-freezing) |

Each fenced Go block is a standalone program using the production packages. Save it to a new scratch file outside the checkout and run its command from the root of the [full source checkout](../../README.md) with the specified Go toolchain. Replace the path placeholder with the absolute path to the saved file; quote paths containing spaces. These runs need no archive, equation checker, or fixture files.

## Latitude-band radiation

The old and latitude-coordinate quadratures compute area-weighted daily top-of-atmosphere flux. At the equinox the old rule under-resolves the polar endpoint in its integration variable. Compare both [calendar constructors](../../world/earth/heat/profile/solar.go) with the same analytic integral on 36 bands of 5°. The latitude rule keeps area weighting; it does not merely swap in an unweighted latitude average.

Save as `radiation.go`:

~~~go
package main

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/heat/profile"
)

func main() {
	const rows = 36
	const radians = math.Pi / 180
	cfg := profile.PMIP4LGM()
	legacy, err := profile.NewCalendar(cfg, rows)
	if err != nil {
		panic(err)
	}
	latitude, err := profile.NewLatitudeCalendar(cfg, rows)
	if err != nil {
		panic(err)
	}

	// At the equinox, integrate cos²(latitude) and divide by the band's area weight.
	const eccentricity = 0.018994
	distance := (1 - eccentricity*eccentricity) / (1 + eccentricity*math.Cos(294.42*radians))
	normal := 1360.747 / (distance * distance)
	primitive := func(phi float64) float64 { return phi/2 + math.Sin(2*phi)/4 }

	for _, recipe := range []struct {
		name string
		cal  *profile.Calendar
	}{{"old", legacy}, {"latitude", latitude}} {
		var maxError float64
		for row := 0; row < rows; row++ {
			lo := (-90 + 5*float64(row)) * radians
			hi := lo + 5*radians
			exact := normal / math.Pi * (primitive(hi) - primitive(lo)) / (math.Sin(hi) - math.Sin(lo))
			want := math.Floor(1000*exact) / 1000
			band, err := recipe.cal.Lookup(row, 79, 0)
			if err != nil {
				panic(err)
			}
			maxError = math.Max(maxError, math.Abs(float64(band.TOAMWPerM2)/1000-want))
		}
		fmt.Printf("%s: largest absolute equinox error %.9f W/m^2\n", recipe.name, maxError)
	}
}
~~~

~~~sh
go run -p 1 -mod=readonly PATH_TO_RADIATION_GO
~~~

The reference is floored to the production reading's 1 mW/m² resolution. In this fixture the old maximum error is outside `0.00100001 W/m²`; the latitude result is within that same threshold. The alternate reading corresponds to `ray_toa_band_latitude_quadrature`, not a replacement for `ray_toa_band`. The existing comparison also checked the circular-orbit global mean against `1360.747 / 4 W/m²` within 0.001 W/m² and checked the analytic fully lit and dark polar cases. The program above repeats only the equinox comparison.

For new Earth archives, `numerics-v2` selects this radiation rule **and** the tighter pressure solve. The [birth and reopening instructions](../../world/earth/ocean/free_surface/README.md#choose-at-birth-not-when-reopening) describe the required inputs. A difference between whole archives cannot be assigned to radiation alone. These synthetic comparisons are not validation against observed radiation or a global replay.

## Free-surface pressure

Keep the geometry, opening heads, and timestep fixed; change only the relative pressure stopping tolerance, from 1e-11 to 1e-13. The 50 m case uses box areas of 100 and 200 million m², 2 billion kg of extra floating load on the first box, zero opening carry, an ample donor with 2 J/kg of sensible enthalpy, and a 10,800-second step. With opening head difference `d`, conductance `G`, areas `A` and `B`, and step length `dt`, the discrete backward-Euler reference is `Q = G*d / (1 + dt*G*(1/A + 1/B))`. The reference below evaluates the equivalent transferred mass exactly before whole-kg settlement.

Save as `pressure.go`:

~~~go
package main

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	surface "github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

func main() {
	const a, b, seconds, load, density = 100_000_000, 200_000_000, 10_800, 2_000_000_000, 1_000
	const stockA, stockB = 50_000 * a, 50_000 * b
	nodes := []surface.Node{
		{AreaM2: a, ReferenceLoadKg: stockA, OpenOcean: true},
		{AreaM2: b, ReferenceLoadKg: stockB, OpenOcean: true},
	}
	faces := []surface.Face{{From: 0, To: 1, WetLengthM: 10_000, DistanceM: 20_000}}
	opening := []surface.NodeState{
		{LiquidKg: stockA, FloatingKg: load, LiquidSensibleJ: model.WideJ{Low: 2 * stockA}},
		{LiquidKg: stockB, LiquidSensibleJ: model.WideJ{Low: 3 * stockB}},
	}

	// G = (9.80665 / 0.0003) * depth² * wet-length/distance.
	g := big.NewRat(196_133*50*50, 12)
	theta := new(big.Rat).Mul(g, big.NewRat(seconds*(a+b), a*b))
	exactMass := new(big.Rat).Mul(big.NewRat(load*b, a+b), theta)
	exactMass.Quo(exactMass, new(big.Rat).Add(big.NewRat(1, 1), theta))
	exactFlow := new(big.Rat).Quo(exactMass, big.NewRat(seconds*density, 1))
	wholeKg := new(big.Int).Quo(exactMass.Num(), exactMass.Denom()).Int64()

	for _, recipe := range []struct {
		name string
		bind func([]surface.Node, []surface.Face, string) (*surface.Solver, error)
	}{{"default", surface.NewBound}, {"tight", surface.NewBoundWithTightPressure}} {
		solver, err := recipe.bind(nodes, faces, "")
		if err != nil {
			panic(err)
		}
		state, err := solver.InitialState(opening)
		if err != nil {
			panic(err)
		}
		result, err := solver.Step(state, seconds)
		if err != nil {
			panic(err)
		}
		paid := result.Faces[0]
		requested := new(big.Rat).SetFloat64(paid.RequestedVolumeM3PerS)
		flowError, _ := new(big.Rat).Sub(requested, exactFlow).Float64()
		heatError := paid.LiquidSensibleJ.BigInt().Int64() - 2*wholeKg
		fmt.Printf("%s: iterations=%d residual=%.9g m, requested error=%+.9g m^3/s, paid errors=%+d kg / %+d J, carry=%.9f kg\n",
			recipe.name, result.PressureIterations, result.PressureResidualM, flowError,
			paid.LiquidKg-wholeKg, heatError, result.State.FaceRemainderKg[0])
	}
}
~~~

~~~sh
go run -p 1 -mod=readonly PATH_TO_PRESSURE_GO
~~~

The recorded Windows/amd64 Go 1.26.7 50 m readings were:

| Recipe | Iterations | Signed requested-flow error (m³/s) | Paid mass error (kg) | Paid sensible-heat error (J) |
| --- | ---: | ---: | ---: | ---: |
| Default | 2 | −2.49e−7 | −3 | −6 |
| Tight | 3 | +2.00e−11 | 0 | 0 |

These are reference readings for this fixture, not a claim that you have just run it. A head residual in metres is not a flow error. Before settlement, the flow difference contributes `1000 * seconds * (model flow - reference flow)` kg. Settlement truncates the signed request (including opening carry) toward zero; fractional carry is not stored water, and denied demand is not carry. Heat follows the actual paid kg, not the unrounded pressure request. The [recorded two-box budget](../../world/earth/ocean/free_surface/README.md#compare-like-with-like) also separates a 6 m sill, donor limitation, and the error against a continuous-time integral.

Whole-basin closure does not prove the pressure flux or the physical graph is correct. The tighter solve does not remove timestep error or establish coastal or circulation accuracy. Choose `numerics-v2` at birth; do not change the recipe of a saved archive. The historical pressure rows still refer to the old solve.

## Printed CO2 forcing

The printed concentrations and the printed simplified-fit coefficients give about `1.9443 W/m^2`, not the printed target of `1.95 W/m^2` within the original `0.005 W/m^2` tolerance. Use [`profile.ForcingRelativeTo`](../../world/earth/heat/profile/gases.go) with the printed inputs to check that discrepancy directly.

Save as `forcing.go`:

~~~go
package main

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/heat/profile"
)

func main() {
	current := profile.Gases{CO2MilliPPM: 399000, CH4MilliPPB: 1834000, N2OMilliPPB: 328000}
	baseline := profile.Gases{CO2MilliPPM: 278000, CH4MilliPPB: 722000, N2OMilliPPB: 270000}
	forcing, err := profile.ForcingRelativeTo(current, baseline)
	if err != nil {
		panic(err)
	}
	fmt.Printf("%.4f W/m^2\n", forcing.CO2WPerM2)
}
~~~

~~~sh
go run -p 1 -mod=readonly PATH_TO_FORCING_GO
~~~

This is a forcing anomaly relative to the baseline, not absolute surface radiation. A successful command can still reproduce a discrepancy. Display rounding might explain it, but the exact inputs behind the printed example have not been verified. No corrected fit or verified alternative recipe is identified here.

## Cloud fallout

The historical daily backward-Euler estimate and the continuous reference start from the same frozen removal rate. For a removal rate `lambda` over `86400` seconds, let `x = lambda * 86400`. The continuous fraction removed is `1 - exp(-x)`; the backward-Euler reference with `n` steps removes `1 - (1 + x/n)^(-n)`. Only the reference is refined. The production [`ForecastFalloutV3`](../../world/earth/water/cloud/fallout.go) yields a daily offer, not a paid transfer.

Save as `fallout.go`:

~~~go
package main

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

func main() {
	const temperature = 268.0
	geometry, err := cloud.V3BGeometry(1000, 100000, 9_000_000)
	if err != nil {
		panic(err)
	}
	heat := geometry.SensibleCapacityJm2K * temperature
	whole := math.Floor(heat)
	remainder := int64(math.Round((heat - whole) * float64(geometry.AreaM2)))
	if remainder == geometry.AreaM2 {
		whole++
		remainder = 0
	}
	opening := cloud.FalloutOpeningV3{
		OpeningCut: "physics-finite-cut", Geometry: geometry, DryMassKg: 9_000_000, LandAreaM2: 250,
		Old: cloud.ColumnState{
			VaporKg: 13, LiquidCloudKg: 2200, IceCloudKg: 100,
			Sensible: model.Energy{Jm2: int64(whole), RemJ: remainder},
		},
		Requests: []cloud.FalloutRequestV3{
			{SiteID: "land", RainKg: 50, SnowKg: 4}, {SiteID: "sea", RainKg: 17, SnowKg: 3},
		},
		Carry: cloud.FalloutCarryV3{
			Liquid: cloud.DyadicFractionV3{NumeratorHex: "3", Shift: 2},
			Ice:    cloud.DyadicFractionV3{NumeratorHex: "1", Shift: 3},
		},
	}
	plan, err := cloud.ForecastFalloutV3(opening, true)
	if err != nil {
		panic(err)
	}
	schedule := plan.Schedule()
	if !schedule.Available || !schedule.LiquidRateAvailable {
		panic("finite-rate fixture unavailable")
	}
	land := float64(opening.LandAreaM2) / float64(geometry.AreaM2)
	qcrit := (1-land)*0.00025 + land*0.00055
	ratio := float64(opening.Old.LiquidCloudKg) / (opening.DryMassKg * qcrit)
	for _, phase := range []struct {
		name        string
		rate, offer float64
	}{
		{"liquid", 0.000167 * (1 - math.Exp(-ratio*ratio)), schedule.LiquidFraction},
		{"ice", 0.13 / (287.05 * temperature / 9.80665), schedule.IceFraction},
	} {
		x := phase.rate * 86400
		exact := 1 - math.Exp(-x)
		fmt.Printf("%s: daily offer %.9f, continuous %.9f\n", phase.name, phase.offer, exact)
		for _, n := range []int{1, 2, 4, 8, 256, 512} {
			fallen := 1 - math.Pow(1+x/float64(n), -float64(n))
			fmt.Printf("  %3d reference steps: %.9f, gap %.9f\n", n, fallen, exact-fallen)
		}
	}
}
~~~

~~~sh
go run -p 1 -mod=readonly PATH_TO_FALLOUT_GO
~~~

For both phases the recorded one-step reference agrees with the daily offer, but the gap to the continuous result exceeds the original five-percentage-point threshold. With eight reference steps the gap is within that threshold on this fixture. At 256 and 512 steps the smaller gap is about half the larger, consistent with first-order convergence. This does not change the production daily recipe. Neither reference refinement nor exact stock settlement and carry accounting establishes observed cloud fallout or a corrected atmospheric model.

## Standard seawater freezing

From the checkout root, read the [production constant](../../world/earth/ocean/wetstep/state.go):

~~~sh
go doc ./world/earth/ocean/wetstep SalineFreezingMK
~~~

In the historical `sea_standard_freezing` comparison, the fixed recipe threshold of 271,350 mK was 119 mK warmer than the surface reference of 271,231 mK, outside the 2 mK tolerance. The radiation and pressure changes in `numerics-v2` do not correct this discrepancy. No alternative world recipe has been verified here to meet this freezing tolerance.

To isolate the effect of the threshold, start both runs with the same ice-free column: 50,000 kg of liquid at 271,300 mK, with up to 50,000 kg allowed to freeze and 0 kg allowed to melt. `Equilibrate` settled 30 kg of ice at 271,350 mK and 0 kg at 271,231 mK. These are modeled outcomes, not observations.

The 271,231 mK input is precomputed with GSW-Python 3.6.23 ([TEOS-10 `gsw_t_freezing`](https://www.teos-10.org/pubs/gsw/html/gsw_t_freezing.html)) for Absolute Salinity 35.16504 g/kg, sea pressure 0 dbar, and dissolved air saturation fraction 0. Convert its ITS-90 in-situ result of −1.919114315441292 °C by adding 273.15, multiplying by 1,000, and rounding to integer mK. Do not substitute Conservative Temperature or assume this reference fits your conditions.

In your own Go module, use a full ORIGIN checkout as the `github.com/origin-realm/origin` dependency (for a local checkout, point a `replace` directive at its module root). Import `github.com/origin-realm/origin/world/earth/heat/dynamicsea` and `github.com/origin-realm/origin/world/earth/ocean/wetstep`. Give [`dynamicsea.Equilibrate`](../../world/earth/heat/dynamicsea/phase.go) your `dynamicsea.Column`, `dynamicsea.PhaseLimits`, and a separately supplied in-situ freezing point `freezingMK` of type `int64` in mK.

For the fixture above, set `column.LiquidKg` to `50_000`, leave the ice fields at zero, and set `column.LiquidSensibleJ` from [`freesurface.SensibleAtTemperature(50_000, 271_300)`](../../world/earth/ocean/free_surface/enthalpy.go) after checking its error. Import that package from `github.com/origin-realm/origin/world/earth/ocean/free_surface` as `freesurface`. Set `limits := dynamicsea.PhaseLimits{FreezeKg: 50_000}` and `freezingMK := int64(271_231)`.

Use this fragment inside a function returning `(int64, error)`:

    baseline, err := dynamicsea.Equilibrate(column, wetstep.SalineFreezingMK, limits)
    if err != nil {
        return 0, err
    }
    alternate, err := dynamicsea.Equilibrate(column, freezingMK, limits)
    if err != nil {
        return 0, err
    }
    return alternate.FrozenKg - baseline.FrozenKg, nil

The fragment returns −30 kg for the fixture. Use the original `column` and `limits` both times, not `baseline.State` for the second run. Equal frozen masses do not validate either threshold; for example, both runs may reach the same freeze limit. This call does not compute local salinity- or pressure-dependent freezing points, require GSW at runtime, or change a world recipe. The comparison leaves the historical finding unchanged.
