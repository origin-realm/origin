# Run Earth from a climate pack

Validate your own monthly climate inputs and commit an Earth model day, or test the file path with a synthetic pack.

## Pick the input route

- For a **new base archive**, supply your own complete global forcing and geometry in the climate-pack format. The unversioned `soliii-globe` subcommands run the v1 model. They do not require an older archive.
- For a **historical or later-family archive**, keep the original generation, saved history, and bound inputs together. A base pack alone cannot start V2, V3, or Stable Earth. The source includes the implementation, not the historical bundle of global forcing, masks, terrain and opening states.
- For **temperature CSVs**, use [temperature comparisons](temperature-history.md). They are not convertible to a climate pack without additional physical inputs.

## Check a new pipeline at five degrees

Set `work` to an existing absolute output directory outside the checkout, and run from the source root in Bash. All output names below should be new. Run each line only after the previous one succeeds.

```bash
go run -mod=readonly ./world/earth/ocean/cmd/climate-fixture -resolution 5 "$work/synthetic-pack"
go build -mod=readonly -o "$work/soliii-globe" ./cmd/soliii-globe
"$work/soliii-globe" new -input "$work/synthetic-pack" -out "$work/earth" -workers 1
"$work/soliii-globe" advance -out "$work/earth" -from 0 -until 1 -workers 1
"$work/soliii-globe" read -out "$work/earth" -day 1 -workers 1 > "$work/day1.json"
"$work/soliii-globe" verify -out "$work/earth" -workers 1 > "$work/verify.json"
```

The generator checks its own pack with the production reader and reports a 36 × 72 grid, 12 payloads and a manifest SHA-256. It deliberately includes edge cases, not observations. Use your validated pack in place of `synthetic-pack` to start a **different new archive** from your own data.

Expect `day: 0` at birth and `day: 1` in the advance receipt and committed read. Compare `verify.json`'s `final.state_sha256` with the day-1 receipt and `source.manifest_sha256` with the exact input manifest bytes. `temperature.air_mk` is an absolute temperature; `sea_surface_anomaly_mm` is local freshwater-equivalent change since initialization, not observed sea level. A successful `verify` reproduces the archived calculation from the retained inputs. It does not validate the model against observations.

If an advance is interrupted or returns an error, verify the committed head before selecting `-from`; a day may have committed even if writing an optional checkpoint failed. Do not overwrite a prior result or manually edit a manifest to get a replay to pass.

## Prepare your own forcing

The full format and a 5-degree NumPy exporter are in `world/earth/ocean/README.md` in the source tree. The pack includes one `manifest.json` plus signed little-endian integer payloads with shapes, units, and exact-byte SHA-256 values. Use the exact file contract rather than renaming files from an older pack.

- At 5°, the geometry is 36 × 72, south to north, eastward from 0°. Centres are −87.5° + 5° × row and 2.5° + 5° × column. Geometry includes cell area, elevation, land fraction, raw ice fraction, and land-only elevation.
- At 0.5°, the world geometry is 360 × 720; monthly source fields are 120 × 180. The supplied climate-cell mapping must match the specified nearest native cells. It is not statistical downscaling.
- Supply all 12 months of temperature, precipitation, snowfall, evaporation, shortwave, wind speed and specific humidity. Encodings are mK, three water rates in kg/(m²·s) × 10⁹, mW/m², mm/s and kg/kg × 10⁷ respectively. Precipitation includes snowfall; evaporation retains its sign, positive for upward water loss. Convert accumulated water to a rate using its actual source duration. The v1 model repeats monthly forcing on a 365-day calendar; one model day is 86,400 s.
- Remap upstream with documented coverage, coordinates and units. The loader checks what the format can establish, not source provenance. Do not treat a missing observation as a zero or a passing manifest as evidence that your remap was correct.

Go readers can call `ocean.Load(dir)` from `github.com/origin-realm/origin/world/earth/ocean` without creating an archive. Use cell ID `row*Grid.Cols+col` and zero-based month for `Inputs.At(cellID, month)`. These are stored integer values. Without a bound joint mask, v1's `raw_min_land_ice_upper_bound` is an upper bound, not measured overlap; its nearest-ocean runoff rule is not a river network.

## Reopen only the matching archive family

Use `go run -mod=readonly ./cmd/soliii-globe -help` at the source root to identify your generation's verbs and flags. For V2, `new-v2` requires `-joint-mask`, `-coast`, and `-ice-support` as well as the base `-input` and `-out`. V3 adds terrain and, depending on the command, matching birth material and exact state digests. Stable recipes may also require separately pinned drainage material. Select a recipe at birth; do not change it when reopening an archive. If a required input or trusted digest is absent, use a new v1 pack or an independent component rather than claiming the historical run has been reproduced.

The later `-read-out` publication options are not ordinary advance: v3-a and v3-b require a clean revision-stamped executable for that export. A source-only build can lack the stamp. A valid pack, a successful advance, and a published read artifact are separate checks. The native history and bound materials are the reopenable record; display cells and budget summaries are not checkpoints. For v1, `world/earth.Runner.Read` returns a verified committed `Frame`, and `Runner.Verify` replays the native archive. `world/earth/checkpoint` accelerates some reads; a checkpoint file alone cannot authorize a cut. `world/earth/readport` serves engineering frame views, and `world/earth/gridscale` is for grid display and sampling, not temperature-band validation.

## Locate and read a Gridscale patch in JavaScript

Use Gridscale for rendering or sampling a local surface reconstructed from minute-cell means. It is not the [analysis grid for temperature fields](temperature-history.md), and neither grid substitutes for the other. The shipped ES modules in `world/earth/gridscale/js` need Node 22 or later but no npm packages, network, or globe archive for coordinate lookup.

From the source root in Bash, locate the same longitude on either side of the wrap:

```bash
node --input-type=module -e "import { locate } from './world/earth/gridscale/js/core.mjs'; console.log(locate(0, 180), locate(0, -180))"
```

Both addresses have `Row: 5399, Col: 0, X: 0, Y: 12145655808`. Arguments are latitude then longitude in degrees, both finite JavaScript numbers: latitude −90 to 90, longitude −540 to 540. If the values arrive as form or URL strings, reject missing or blank fields before converting them; `locate` does not coerce strings. Rows increase south, columns east, and `X` and `Y` are local integer ticks. An exact latitude boundary belongs to the minute north of it; a longitude boundary belongs to the minute east of it. Do not pass the south-to-north CSV row index here.

To read actual surface values, use the Go package `github.com/origin-realm/origin/world/earth/gridscale` with an existing compatible snapshot. Call `world.Patch(row, col)` on the `*gridscale.World` and, after checking its error, write the returned patch with `encoding/json`. Go needs the complete neighborhood and, at a polar row, the full longitude ring. JavaScript cannot generate the patch from a height file or fetch missing neighbors. Set `patch_json` to the absolute path of your exported patch, then run this from the source root in Bash:

```bash
node --input-type=module - "$patch_json" <<'NODE'
import { readFile } from 'node:fs/promises'
import { camera, locate, query } from './world/earth/gridscale/js/core.mjs'

const patch = JSON.parse(await readFile(process.argv[2], 'utf8'))
const lat = 90 - (patch.Row + 0.5) / 60
const lon = (patch.Col + 0.5) / 60 - 180
const sample = query(patch, lat, lon, 0.1)
console.log(sample.Ground, sample.Levels.length, sample.Levels[sample.Selected])

const unproject = camera(lat, lon, patch.Version)
const nearby = unproject(0.1, 0)
if (nearby) console.log(locate(...nearby))
NODE
```

Expect a point value and 12 levels; `Selected` chooses a level for the requested 0.1 m scale, not a different point value. `H` is elevation in m, `S` is snow water equivalent in kg/m², and `P` is live plant carbon in kgC/m². `camera` maps east/north metres to coordinates on the visible hemisphere, or returns `null` beyond the projected disk. If a coordinate falls in another minute, obtain that minute's patch before querying it. Finer reconstructed spacing does not supply finer observational accuracy.

`query` reads `patch.Version` and verifies the parent geometry. Preserve that ID when moving patches between Go and JS: `kedu/grid/2` and `kedu/grid/1` use different sphere radii, and `camera` and `cellArea` default to version 2 if you omit it. The caller chooses the snapshot; the library does not advance time or infer a current state from an archive day. Keep opening-seal `t_us` as a decimal string and use Go for archive days outside JavaScript's safe integer range.

## Inspect independently pinned clock capsule bytes

Use `earth.VerifyV3ClockCapsule` from `github.com/origin-realm/origin/world/earth` to check a V3 clock capsule in memory without opening an archive. Supply the exact capsule bytes and a 64-character lowercase hexadecimal SHA-256 pin obtained independently from a trusted source. Computing the pin from the bytes you just received would not check them against an independent expectation. In a Go function returning `error`, with `fmt` and the Earth package imported as `earth`:

```go
info, err := earth.VerifyV3ClockCapsule(capsuleBytes, expectedSHA256)
if err != nil {
    return err
}
fmt.Printf("day=%d elapsed_us=%d bytes=%d\n",
    info.PhysicalDay, info.ElapsedMicroseconds, info.SizeBytes)
```

On success, `V3ClockCapsuleInfo` also gives the schema, exact capsule digest, closing `StateSHA256`, and the digests and decoded sizes of the `Aion`, `World`, and `Moments` books. Elapsed microseconds are measured from the checked physical epoch, not UTC. The verifier rejects invalid pins, out-of-bounds bodies, pin mismatches, and malformed contents; there is no partial result to use on error.

Success checks the capsule's canonical form, daily position, embedded book byte digests, and closing state against the compact receipt. It does not authenticate the sender, validate the books as journals, or check their binding to external static inputs. A metadata result is not evidence that the run can be replayed or resumed.
