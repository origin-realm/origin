# Compare gridded temperatures

Use your own gridded CSVs to compare two candidates against one reference, or replay a saved NOAA reanalysis decision without the original CSVs.

## Prepare aligned exports

Use a complete equal-angle latitude–longitude grid: positive rows divisible by 36, positive columns, poles on boundaries, and zero-based indices from south to north and eastward from 0°. Register the same cells, variable and sampling period before exporting. Input coordinates are indices; neither the command nor the Go library regrids your data or verifies its geography.

| CSV | Exact header | Value |
| --- | --- | --- |
| Areas | `row,col,area_m2` | Positive integer square metres |
| Reference, candidate A, candidate B | `row,col,temperature_mk` | Nonnegative integer absolute millikelvin, fitting signed 32 bits |

Every file must contain each cell exactly once and may be independently shuffled. Fix missing, duplicate, out-of-grid or negative-sentinel records upstream; do not fill them with zero to make the shape pass. The CLI month is 1–12 and labels one supplied field from each export, not a time series.

## Keep the choice and test another weighting

With Go from the source root, use these Bash commands. Set `work` to an existing absolute directory outside the checkout, `areas`, `reference`, `a_csv` and `b_csv` to absolute CSV paths, and `rows`, `cols`, and `month` to the actual input dimensions and month. Use fresh destinations. Replace the two example labels as needed; they must differ.

```bash
go build -mod=readonly -o "$work/temperature-history" ./cmd/temperature-history
"$work/temperature-history" record "$work/primary" area "$rows" "$cols" "$month" "$areas" "$reference" run-a "$a_csv" run-b "$b_csv"
"$work/temperature-history" reweight "$work/primary" "$work/equal-bands" equal-bands
"$work/temperature-history" replay "$work/equal-bands" primary
```

Continue only after each command exits successfully. On Windows PowerShell the built executable needs an `.exe` suffix; invoke its path with `&`.

Choose your primary method before looking at scores. `area` divides total area-weighted absolute error by total area. `equal-bands` averages the 36 area-weighted band MAEs, one vote each. To start with that rule, swap the two method arguments. `record` commits the measurements at step 1 and the decision at step 2; `reweight` forks at step 1 and changes only the rule.

Read the decision under `original.decision` and, for a fork, `alternative.decision`. Lower MAE wins. A positive `b_minus_a_mae_mk_exact` (an exact ratio in mK) favors A; the approximate fields are for display. Divide mK differences by 1,000 for K. The pair report has `fork_step: 1` and `common_prefix_root`, plus `choice_change` of `winner_reversed`, `tie_changed`, or `unchanged`. Verify the original alone with `replay "$work/primary"`.

A failed write can leave an incomplete new directory. Retain it for diagnosis and retry under a fresh name. For cold replay, preserve `cut.json`, `history.jsonl`, and `owner.lock` from each closed history, their directory names, and their sibling relationship. Keep the original CSVs separately to remeasure or verify file fingerprints. The history stores the 36 band areas and exact sums of area × absolute error in mK·m², not cell readings.

## Replay the included reanalysis decision

From the source root, check the retained evidence with Python 3, or also replay the actual native history using the executable built above:

```bash
python -B cmd/temperature-history/real-case/check.py
"$work/temperature-history" replay cmd/temperature-history/real-case/histories/equal-bands area
python -B cmd/temperature-history/real-case/check.py --tool "$work/temperature-history"
```

Both rules favor January 2020 over January 2021 when compared with January 2022. The area MAEs are about 0.971687 K and 1.224364 K respectively; the equal-band MAEs are 1.212639 K and 1.493188 K. Expect `choice_change: "unchanged"`. The case uses NOAA CORe monthly 2 m air-temperature ensemble means remapped onto a 36 × 72 grid before taking absolute errors. That remap smooths variation; these are not native-grid MAEs or comparisons with independently observed truth.

The source ships the receipt and histories, not raw GRIB2 or the four derived CSVs. The offline checks cannot recreate absent cells. The optional source tool `cmd/temperature-history/real-case/refetch.py --fetch` contacts the archive: it separately checks message bytes, CSV fingerprints and measured evidence without replacing the saved comparison. Exit 3 means drift, even if the winner remains the same. This is not required for replay.

## Use SOLIII as a library

If you need one simulated/reference pair rather than a choice or a history, import `github.com/origin-realm/origin/world/earth/grid`. Parse the three CSVs as indexed records, not as parallel row lists. This Go function accepts the parsed records and returns the rows for one supplied month:

```go
func compare(rows, cols, month int, areas []grid.CellArea,
    simulated, reference []grid.CellTemperature) ([]model.Band, error) {
    bands, err := grid.NewIndexedBands(rows, cols, areas)
    if err != nil {
        return nil, err
    }
    if err := bands.Add(month-1, simulated, reference); err != nil {
        return nil, err
    }
    var result []model.Band
    for _, band := range bands.Report() {
        if band.Month == month {
            result = append(result, band)
        }
    }
    return result, nil
}
```

Import `github.com/origin-realm/origin/world/earth/model` for `Band`. Read areas into `CellArea{Row, Col, AreaM2}` with `int64` values and temperatures into `CellTemperature{Row, Col, TemperatureMK}` with `int32` values. For a complete CSV consumer, see the decoder and local-module setup in the source guide `docs/soliii-sdk.md`. For a single valid pair the filtered result has 36 rows with `Days == 1`; unfiltered `Report` also includes the annual summary at month 0. Use `MAEMK` for mean absolute error and `BiasMK` for the signed simulated-minus-reference mean. As a check, errors of 0 and +4000 mK over two cells with areas in a 1:3 ratio yield 3000 mK within that band. The library's summary fields are floating-point, unlike the exact decision arithmetic of `temperature-history`. A lower MAE here is not a forecast-skill, causal, or significance result.
