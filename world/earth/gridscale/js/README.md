# Gridscale for JavaScript

Read a Gridscale minute patch from JSON and query its spherical grid locally. The ES modules need no npm packages, network, datasets, or user interface.

## Locate a point

From the repository root, using Node 22 or later:

```sh
node --input-type=module -e "import assert from 'node:assert/strict'; import { locate } from './world/earth/gridscale/js/core.mjs'; const address = locate(0, 180); assert.deepEqual(address, { Row: 5399, Col: 0, X: 0, Y: 12145655808 }); assert.deepEqual(locate(0, -180), address); console.log(address)"
```

The result is `{ Row: 5399, Col: 0, X: 0, Y: 12145655808 }`. Geographic arguments are **latitude, then longitude**, in degrees, and must be finite JavaScript numbers. If you read coordinates from a form or URL, check for missing or blank values before converting the strings to numbers. `Row` increases southward and `Col` eastward from the northwest corner. `X` and `Y` are local integer ticks, increasing east and south. An exact latitude boundary belongs to the minute immediately north of it; an exact longitude boundary belongs to the minute immediately east. `-180°` and `180°` share one address, and longitude does not affect the address at either pole. Valid latitudes are −90° to 90° and valid longitudes are −540° to 540°.

## Read a patch from Go

Use the corresponding Gridscale Go package to call `world.Patch(row, col)` on your existing world snapshot. Check the error, then encode the returned patch directly with Go's `encoding/json` and save it as `patch.json`. Go needs a complete neighborhood to build a patch; at either polar row it also needs the full longitude ring. JavaScript does not build a patch from raw terrain or load adjacent cells on demand.

Save this as an `.mjs` script at the repository root and run it with Node:

```js
import { readFile } from 'node:fs/promises'
import { camera, locate, query } from './world/earth/gridscale/js/core.mjs'

const patch = JSON.parse(await readFile('./patch.json', 'utf8'))
const lat = 90 - (patch.Row + 0.5) / 60
const lon = (patch.Col + 0.5) / 60 - 180
const result = query(patch, lat, lon, 0.1)
console.log(result.Ground, result.Levels[result.Selected])

const unproject = camera(lat, lon, patch.Version)
const nearby = unproject(0.1, 0) // metres east, metres north
if (nearby) console.log(locate(...nearby))
```

- `query` returns the point value `Ground`, the 12-level path of area-weighted means, and the selected level index `Selected`. The requested scale (0.01 to 600,000 m inclusive; default 0.01 m) chooses a level by its north–south spacing. The ground value does not change with the scale. Only coordinates inside the supplied minute patch can be queried. The result echoes the input longitude even when several longitudes map to one address.
- Values are `H` (surface elevation in metres), `S` (snow water equivalent in kg/m² of the whole footprint), and `P` (live plant carbon in kgC/m² of the whole footprint). The grid reconstructs a continuous surface from minute means. Centimetre grid spacing is not new observational accuracy.
- `mean(patch, n, i, j)` computes the area-weighted mean for one angular subcell: `i` is the eastward index, `j` southward, and both run from zero to `n - 1`. `field(patch, x, y)` takes an eastward fraction and a cumulative spherical area fraction, not a latitude fraction; convert the southward angular fraction with `areaY(patch.Row, t)`.
- `cellArea(row, span, version)` returns m². The starting global row and side span are in arcminutes, including fractional rows or sides for subcells. `camera(lat, lon, version)` converts relative metres to a coordinate pair on the visible hemisphere and returns `null` for an offset outside the projected disk. Neither function selects or mutates a snapshot.
- The serialized version IDs are unchanged: `kedu/grid/2` uses a spherical radius of **6,371,008.4 m**, and `kedu/grid/1` uses **6,371,000 m**. `query` takes the version from the patch and checks its four parent levels against that geometry. For old patches, pass `patch.Version` explicitly to `camera` and `cellArea`; those functions default to version 2.
- The caller chooses the snapshot. A patch can carry an archive reference, a seal, or both. The archive day is not converted to a physical time; use Go for archive days outside JavaScript's safe integer range. A seal's `t_us` is a decimal string, not a JSON number. `sealDayParts(seal)` returns the zero-based global day and the microseconds since its start. `requireOpenSeal(source, open)` checks an exact opening seal and throws on mismatch. The library does not select a nearby state or simulate time, material flow, or climate.
- `Level.Source` is explanatory text, not a version discriminator. Parent labels are passed through from the supplied patch; new interpolation results use the English label also emitted by the current Go package. Readers comparing old JSON should compare geometry, means, and identity rather than require the old interpolation text.
