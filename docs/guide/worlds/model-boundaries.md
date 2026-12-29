# Interpret a model check

Distinguish archived replay, conserved inventories, numerical convergence and physical validation before deciding what an Earth or solar result supports.

## Ask what the run actually checks

| Result | What it supports | What it does not show |
| --- | --- | --- |
| Same replay root and committed state | The compatible rule reproduced the stored decision or history on the same inputs | That the measurements are true, or that the model generalizes |
| Closed water or heat budget | The tracked payments and stocks balance | Correct local flows, realistic weather, or the right physical recipe |
| Smaller solver residual or finer reference steps | Improved agreement with the chosen equations on that fixture | That those equations describe observations, or a corrected production model |
| Lower field error against a reference | Closeness in the specific grid, month, metric and weighting | Forecast skill, statistical significance, or causality |

For archived results keep the inputs or their independently retained identity, recipe, interval and boundary. For a model comparison keep the reference scale, units, time convention, metric and tolerance. A failure on one equation does not invalidate an unrelated component, and a new component result does not erase a failed historical comparison.

## Reproduce a discrepancy without replaying a globe

Use `profile.ForcingRelativeTo` from `github.com/origin-realm/origin/world/earth/heat/profile`. Save the following as `forcing.go` in a scratch directory and set `work` to its absolute path.

```go
package main

import (
    "fmt"
    "log"

    "github.com/origin-realm/origin/world/earth/heat/profile"
)

func main() {
    now := profile.Gases{CO2MilliPPM: 399000, CH4MilliPPB: 1834000, N2OMilliPPB: 328000}
    base := profile.Gases{CO2MilliPPM: 278000, CH4MilliPPB: 722000, N2OMilliPPB: 270000}
    forcing, err := profile.ForcingRelativeTo(now, base)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("%.4f W/m^2\n", forcing.CO2WPerM2)
}
```

From the source root in Bash:

```bash
go run -mod=readonly "$work/forcing.go"
```

Concentrations are thousandths of ppm for CO₂ and thousandths of ppb for methane and nitrous oxide. The printed inputs return about `1.9443 W/m^2` for the CO₂ anomaly. This is a successful calculation, but the published example's 1.95 W/m² target differs by more than its 0.005 W/m² tolerance. The result is global-mean net forcing relative to the baseline, not downwelling surface radiation. Do not tune the inputs to the target and call it a reproduction.

Other separately reproducible comparisons are documented in the source at `docs/reference/earth-equation-findings.md`:

- **Latitude-band radiation:** use `profile.NewCalendar` and `profile.NewLatitudeCalendar` on the same 36-band equinox fixture. The latter falls within 0.00100001 W/m² of the specified floored analytic reference; the former does not. The two recipes should remain distinguishable in the record.
- **Wet pressure:** compare the same two boxes and timestep using the default and tight pressure solvers. Against the specified discrete solution, the recorded paid errors changed from −3 kg and −6 J to 0 kg and 0 J. This says nothing about the continuous-time error or the geometry of a particular coast. The `numerics-v2` birth recipe combines tighter pressure and latitude quadrature, so a whole-archive difference does not isolate either.
- **Cloud fallout:** `cloud.ForecastFalloutV3` makes a daily offer, not a paid transfer. On the supplied frozen-rate comparison, the one-step reference and the continuous solution differ by more than five percentage points for both phases; eight reference steps are within that threshold for that fixture. Refining the reference is not changing the production rule.
- **Seawater freezing:** `go doc ./world/earth/ocean/wetstep SalineFreezingMK` shows the fixed 271,350 mK. This is 119 mK warmer than the 271,231 mK standard-ocean surface reference used in the comparison, outside its 2 mK tolerance. It says nothing about local salinity or pressure dependence.

## Keep dry atmospheric diagnostics separate

### Compare two short HS94 runs

Use the Held–Suarez short case to compare repeatability or isolate one change in a dry dynamical core. This is not a globe archive or the [prescribed transport ledger](transport.md). For a repeatability check, run twice with the same initial bytes, step count, source, build options, Go toolchain and architecture. To test a change, vary only the condition under test. Keep the outputs from both runs separately.

If you do not already have both sets of files, supply your own short-case `T.init`. It must contain exactly 327,680 bytes: 128 × 64 × 5 finite big-endian float64 potential temperatures in K, ordered by layer, then latitude row, with longitude fastest. The input reader refuses short or trailing data; the comparison tool cannot create a missing initialization. Set `initial` to its absolute path and `work` to an existing scratch directory with these four output paths unused. From the source root in Bash:

```bash
go run -mod=readonly ./world/earth/weather/dyn/cmd/hs94 -initial "$initial" -steps 10 \
  -summaries "$work/left.jsonl" -hourly-seals "$work/left-seals.jsonl" &&
go run -mod=readonly ./world/earth/weather/dyn/cmd/hs94 -initial "$initial" -steps 10 \
  -summaries "$work/right.jsonl" -hourly-seals "$work/right-seals.jsonl"
```

For a Go caller, use the `summaries` and optional `seals` writers from `dyn.RunHS94`. Do not pass the monitor on stdout, field dumps, or the climate command's `-days` outputs. If either run fails, its files may be empty or partial: rerun into new paths and compare only successful runs.

If you already have the original files from two successful short runs, skip the Go commands. From the source root, use Python 3.9 or later and set `--steps` to the **actual** run length (1–10):

```bash
python -B scripts/compare-hs94.py --steps 10 "$work/left.jsonl" "$work/right.jsonl" \
  --left-seals "$work/left-seals.jsonl" --right-seals "$work/right-seals.jsonl"
```

Use ordinary local files. Supply both seal arguments or omit both for a summary-only comparison. There must be one summary for each 450-second step. Seal files are empty for steps 1–7 and have exactly the step-8 record for runs of 8–10 steps; it must agree with that side's step-8 summary. `t_us` and `sealed_t_us` are decimal microsecond strings. The latter is `"0"` through step 7 and `"3600000000"` from step 8 on. The decimal string `mass_kg` must remain constant within each run. Two identical nine-record files still fail a ten-step comparison. Use the real step count, not a lower count chosen to make a truncated export pass.

The comparator prints one JSON line. Use its exit code and `status`:

| Exit | Status | Meaning |
| --- | --- | --- |
| 0 | `byte_equal` | All supplied, complete streams match byte for byte. |
| 1 | `serialization_only` | Record values match, but the bytes differ. Check spacing, ordering, or line endings without rewriting the evidence. |
| 1 | `sha256_mismatch` or `record_mismatch` | The first differing record has only a different stored digest, or differs in other fields. Check the reported step and field against both runs' inputs. |
| 2 | `invalid_input` | No comparison verdict; inspect `errors` for incomplete, malformed, unreadable, or inconsistent input. |

`streams` distinguishes first byte and record differences, so a later state-digest difference need not be hidden by an earlier formatting change. The script does not rerun the model, recompute any state digest, or prove that the streams came from distinct runs. Passing synthetic validation fixtures is not running HS94; agreement on two real short traces still does not demonstrate long-run circulation statistics or forecast skill.

### Run a short terrain diagnostic

The terrain diagnostic can generate its own analytic mountain. Set `work` to an existing scratch directory and choose a fresh binary output path. From the source root in Bash:

```bash
go run -mod=readonly ./world/earth/weather/dyn/cmd/terrain -case mountain -grid 5 -dt 900 -seconds 1800 > "$work/terrain.bin.gz"
```

A successful run writes three snapshots at 0, 900, and 1800 seconds: gzip-compressed binary, not JSON. The little-endian snapshot field order is in `world/earth/weather/dyn/terrain_run.go`. The `real` route needs a matching little-endian float64 height file in metres (`-heights`), longitude fastest from 0° and latitude south to north. Its supported grids are 5° or 2.5° and runs last no more than 3600 seconds. A supplied real topography still does not turn this dry short diagnostic into an Earth archive or forecast.

## Diagnose gray radiation without stepping a column

Use `column.DiagnoseGrayRadiation` from `github.com/origin-realm/origin/world/earth/weather/moist/column` to budget an existing, valid `column.State` with an open ocean, land, or ice surface. Supply a positive interval in whole seconds, latitude in radians from −π/2 to π/2, and finite nonnegative shortwave already absorbed at the surface in W/m². Do not pass incoming top-of-atmosphere irradiance. Zero means no surface shortwave, not a request for a default.

```go
budget, err := column.DiagnoseGrayRadiation(snapshot, 600, 0, 0)
if err != nil {
    return err
}
fmt.Println(budget.SurfaceNetJ, budget.SpaceNetJ, budget.ClosureJ)
```

This example holds the equatorial opening fluxes fixed for 600 seconds with no shortwave. In a Go function returning `error`, use the report's `StartS` and `EndS` to check that interval. `Flux.UpWPerM2` and `Flux.DownWPerM2` give one entry per interface, bottom first. `AirNetJ`, `SurfaceNetJ`, and `SpaceNetJ` report energy in joules; their sum should close within floating-point rounding, not necessarily exactly. `Flux.NetTOAWPerM2` credits prescribed surface absorption against outgoing longwave; it is model bookkeeping, not measured top-of-atmosphere flux. The Frierson gray scaffold does not advance stocks, allocate the surface gain to warming or melting, or replace production radiation.

## Initialize a liquid or ice surface stock

Use `column.SurfaceStock` from `github.com/origin-realm/origin/world/earth/weather/moist/column` when preparing the liquid or ice stock for a moist-column opening. Supply whole kilograms (zero is allowed), a finite absolute temperature strictly between 123 and 332 K, and `ice` as `true` for ice or `false` for liquid. The caller selects the phase.

```go
stock, err := column.SurfaceStock(10, 273.15, true)
if err != nil {
    return err
}
fmt.Println(stock.WaterKG, stock.HeatJ.BigInt())
```

In a Go function returning `error`, this should print `10 -3335500`; for liquid at the same temperature it should print `10 0`. The mass is exact; `HeatJ` is a signed whole-joule value relative to liquid at 273.15 K, calculated with floating-point arithmetic before conversion. The negative ice enthalpy includes the fusion offset. This is a whole-stock total, not energy per square metre. The helper neither predicts freezing or melting nor creates or validates a whole column state.
