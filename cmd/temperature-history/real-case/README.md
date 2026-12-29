# Compare January temperature analogues from NOAA CORe

**Use January 2020 rather than January 2021 as the closer of these two analogues for January 2022.** We fixed the first month of the first three years of the 2020s before reading the fields. Global area was the primary rule, and equally weighted latitude bands were the sensitivity check.

| Weighting | A: January 2020 | B: January 2021 |
| --- | ---: | ---: |
| Global area | 0.971687 K MAE | 1.224364 K MAE |
| Equal 5-degree bands | 1.212639 K MAE | 1.493188 K MAE |

Both rules favor A. Its lead is 0.252677 K by global area and 0.280549 K by equal bands. The agreement is the result of the sensitivity check, not a requirement that the two choices differ.

## Check the saved comparison offline

From the ORIGIN source distribution root, run this with Python 3 and its standard library:

```sh
python -B cmd/temperature-history/real-case/check.py
```

That recalculates both MAEs as exact ratios from the 36 retained area/error totals in [case.json](case.json) and checks the supplied history files byte for byte. No ORIGIN world installation, account, temperature CSV, or network access is needed.

To replay the **original native histories**, set `$tool` to a trusted `temperature-history` executable. Use the [command build](../README.md#build-the-command) or the [offline handoff build](../README.md#build-an-independent-consumer-offline). An offline checkout build requires a local toolchain and dependencies with `GOWORK=off`, `GOTOOLCHAIN=local`, `GOPROXY=off`, and `GOSUMDB=off`.

In PowerShell, this directly replays the equal-band fork against its original area-weighted parent. It works without Python:

```powershell
& $tool replay (Resolve-Path 'cmd/temperature-history/real-case/histories/equal-bands').Path area
```

To also compare the CLI output with the saved receipt, run:

```sh
python -B cmd/temperature-history/real-case/check.py --tool "$tool"
```

The checker calls `replay` on the fork and its exact named parent, then checks both roots, the shared measurement prefix, both decisions, and the retained evidence. It checks the replay result, not the executable's file hash.

To move the case, copy both sibling folders from [histories/](histories/) without renaming them. Keep each `cut.json`, `history.jsonl` and empty `owner.lock`. Preserve the bytes, including line endings. The histories contain 36 area/error totals and CSV fingerprints, not the 2,592 temperature cells of each input. The shared prefix and replay check that the fork scored the same measurements. They cannot recover input cells, validate absent CSV bytes against their fingerprints, or certify the source or conversion.

## Source and scope

The source is the [NOAA Climate Prediction Center Conventional Observation Reanalysis](https://www.cpc.ncep.noaa.gov/products/CORe/index.html), using the [NODD monthly FLX archive](https://www.cpc.ncep.noaa.gov/products/CORe/archive.html). Each field is the archived ensemble mean of 2 m air temperature in absolute K, with 248 three-hourly analyses for the named January. The receipt pins the exact three GRIB2 messages and the four derived CSV inputs; source grid cells are not included.

The 256 × 512 Gaussian source grid is not directly compatible with the tool. The conversion represents each source value as constant over its patch, with latitude belts sized by Gaussian quadrature in sine latitude and longitudes bounded by cell midpoints. It averages patch overlaps into a 36 × 72 spherical 5-degree grid, with latitude from south to north and longitude starting at 0 degrees. The conversion covers both polar belts and wraps at the longitude seam. It does not fill missing cells. Temperatures are rounded once to millikelvin; spherical areas (radius 6,371,008.8 m) are rounded to square metres. The area rule divides the summed error by total area. The sensitivity rule averages the 36 within-band area-weighted MAEs.

This comparison uses a shared reanalysis target, not independently observed truth. The 5-degree remap smooths local variation before absolute differences are taken, so these are not native-grid MAEs. This does not estimate forecast skill or establish the same ranking for other months, resolutions, or weights.

## Optional: explicitly refetch the three source messages

Only this command contacts the official public archive, without an account. Nothing is uploaded; neither raw fields nor derived input CSVs are kept. The saved six history files and receipt are not changed.

```sh
python -B cmd/temperature-history/real-case/refetch.py --fetch
```

The three selected ranges and indexes totaled 443,188 bytes in the reference run. An index or byte-range change alone can coexist with identical message bytes. The refetch reports those transport checks separately from message hashes, derived CSV hashes, retained totals, and exact scores. An upstream revision or any derived mismatch is reported as drift (exit 3), even if A still wins. An unavailable source or missing cell is an error, not a substitute field. The offline verdict on the fixed saved comparison does not depend on this optional check.
