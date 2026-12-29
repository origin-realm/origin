# Run Earth with your own climate inputs

Supply an English-format pack of your own global grid and seven forcing
fields, each with twelve months. This input route does not need an old archive, a reconstructed
opening, or a synthetic fixture. Use the [file contract](#manifest-and-payloads)
for either supported resolution, or [write a 5-degree pack from your own
arrays](#write-a-5-degree-pack-from-your-own-arrays).

## Open, advance, and read a new archive

Use the `soliii-globe` executable built from this checkout
(`go build -o soliii-globe ./cmd/soliii-globe` from the source root; use
`soliii-globe.exe` on Windows). Run it with a valid input pack and a **new**
archive path in an existing parent directory. Here `soliii-globe` denotes
the path to that executable:

```text
soliii-globe new -input ./my-5deg-pack -out ./my-earth-v1 -workers 1
soliii-globe advance -out ./my-earth-v1 -from 0 -until 1 -workers 1
soliii-globe read -out ./my-earth-v1 -day 1 -workers 1 > day1.json
soliii-globe verify -out ./my-earth-v1 -workers 1 > verified.json
```

- `new` validates the pack before making the archive, copies and rechecks its
  materials, and computes day 0. It never opens an existing archive in place.
  `advance` takes the last committed day, not the day you want it to compute.
  If the most recent write failed or was interrupted, use `verify` to find the
  committed head before choosing `-from`. A nonzero exit can occur after a day
  committed, for example if writing its optional checkpoint failed.
- `new` and `advance` return JSON with `day`, `state_sha256`, and `budget`.
  `read` returns a committed cut and its cell records: for example,
  `temperature.air_mk` is absolute air temperature in millikelvin;
  `sea_surface_anomaly_mm` is change since initialization in local
  freshwater-equivalent millimetres, **not** observed sea level.
  `verify` reports the replayed `final`, `verified_archive_head`, and `source`;
  check `source.manifest_sha256` against the input manifest and
  `final.state_sha256` against the last receipt for the same day.
  Reopening uses the archived sources, not the original input directory.
- This is **v1**. One model day is 86,400 s; twelve monthly rates repeat on a
  365-day calendar, not a Gregorian timeline. On a cell of area `A`, a water
  rate encoded as `n` represents `n/1e9 kg/(m^2 s)`, or `n*A*86400/1e9 kg`
  over a full day before integer accounting and physical limits. For example,
  `100000` represents `8.64 kg/m^2` per day, not `0.0001 kg/m^2` per month.
  `read` and `verify` replay the inspected history; start with a short run at
  5 degrees when checking your pipeline.
- Without `-joint-mask` the loader labels ice partition
  `raw_min_land_ice_upper_bound`. It uses `min(land, ice)` as an overlap upper
  bound, not measured co-occurrence. V1 also sends land runoff to the nearest
  grid cell with ocean area, not along a surveyed river or a certified coast.
  A base pack alone is not sufficient for V2, V3, or Stable Earth. Those
  commands require their own matching support packs and, where specified,
  a separately verified opening. To use your own certified wet graph without
  an Earth archive, see [free-surface pressure on a wet graph](free_surface/README.md).

For a read-only Go consumer, [`ocean.Load(dir)`](inputs.go) reads the base pack
without creating an archive. Check the error first. The zero-based cell ID is
`row*Grid.Cols+col`; `Inputs.At(cellID, month)` takes January = 0 and
December = 11 and returns the stored integers. At 0.5 degrees it follows the
declared nearest native cell; this is not statistical downscaling.

## Prepare your physical inputs

Use complete grids with matching spatial registration and a stated source,
calendar, and missing-data policy. For a new 5-degree pack, target cell centres
are `-87.5+5*row` and `2.5+5*col` degrees. Renumber longitudes eastward from
the zero meridian and write latitude south to north. Remap upstream if
necessary: for cell-mean fractions and rates use area-overlap weighting on
complete coverage to preserve the integral; calculate land-only elevation
over land support with a consistent vertical datum. Use the declared duration
to turn any accumulated water amount (**kg/m^2**) into a mean rate
(**kg/(m^2 s)**); do not treat a monthly total as a per-second rate. Document
any calendar conversion or missing coverage; the reader cannot infer either.

Preserve the sign of evaporation: positive is upward loss from the surface,
negative denotes a downward water flux. Precipitation includes snow; snowfall
is a separate amount in the same units, not an extra amount to add. The reader
counts negative evaporation and snow above total precipitation without changing
the input bytes. Inspect those diagnostics instead of silently clipping your
source fields.

## Manifest and payloads

The directory contains `manifest.json` and 12 binary payloads for the chosen
resolution. Each binary is a contiguous C-order array (last axis fastest);
`<i4` and `<i8` mean signed little-endian 32- and 64-bit integers. No header,
padding, or trailing bytes. World dimensions `R,C` are 36,72 for 5 degrees
and 360,720 for 0.5 degrees. Monthly source dimensions `r,c` are 36,72 and
120,180 respectively; axis 0 of every monthly file is January through December.

The manifest keys are:

- `order`: exactly `Latitude south to north, longitude eastward from 0 degrees`.
- `files`: object keyed by the exact basenames below. Each entry has `shape`
  (positive integer axis lengths), `dtype`, `unit`, and `sha256` over the
  entire file (64 lowercase hexadecimal characters).
- `climate_grid`: for 0.5 degrees only, `latitude` =
  `[-89.25+1.5*i for i=0..119]` and `longitude` = `[2*i for i=0..179]`
  in degrees. The 0.5-degree world centres are `-89.75+0.5*row` and
  `0.25+0.5*col`. Use the nearest native latitude and circular longitude
  separately; in a tie the lowest axis index wins. The reader checks the
  supplied map. Fine cells with land use whole-cell elevation as a proxy.

| Payload | Type | Shape | Exact unit token | Encoding from physical input |
| --- | --- | --- | --- | --- |
| `cell_area_m2.i8` | `<i8` | `[R,C]` at 5 degrees; `[R]` at 0.5 degrees | `m2` | Spherical cell area in whole m^2 |
| `elevation_dm.i4` | `<i4` | `[R,C]` | `dm` | Whole-cell elevation in m x 10 |
| `land_ppm.i4` | `<i4` | `[R,C]` | `ppm` | Land fraction of whole cell x 1e6 |
| `ice_ppm.i4` | `<i4` | `[R,C]` | `ppm` | Raw ice fraction of whole cell x 1e6; not sea ice or joint area |
| `land_elevation_dm.i4` (5 degrees) | `<i4` | `[R,C]` | `dm` | Land-only elevation in m x 10; zero where stored land is zero |
| `climate_cell_index.i4` (0.5 degrees) | `<i4` | `[R,C]` | `index` | `native_row*180+native_col` |
| `monthly_tas.i4` | `<i4` | `[12,r,c]` | `mK` | Absolute air temperature in K x 1000 |
| `monthly_pr.i4` | `<i4` | `[12,r,c]` | `kg m-2 s-1 *1e9` | Total precipitation in kg/(m^2 s) x 1e9 |
| `monthly_prsn.i4` | `<i4` | `[12,r,c]` | `kg m-2 s-1 *1e9` | Snowfall in kg/(m^2 s) x 1e9 |
| `monthly_evspsbl.i4` | `<i4` | `[12,r,c]` | `kg m-2 s-1 *1e9` | Signed evaporation in kg/(m^2 s) x 1e9 |
| `monthly_rsds.i4` | `<i4` | `[12,r,c]` | `mW m-2` | Downwelling surface shortwave in W/m^2 x 1000 |
| `monthly_sfcWind.i4` | `<i4` | `[12,r,c]` | `mm s-1` | Scalar surface wind speed in m/s x 1000 |
| `monthly_huss.i4` | `<i4` | `[12,r,c]` | `kg/kg *1e7` | Specific humidity in kg/kg x 1e7, not relative humidity |

Area is `6371000^2 * delta_lon * (sin(lat_north) - sin(lat_south))` with
angles in radians. The loader compares the stored integer with this area;
5-degree tolerance is 50.001 m^2 (which allows summing 100 rounded fine
cells); 0.5-degree tolerance is 0.501 m^2. Keep the manifest for the exact
output bytes. The reader checks declared shapes, units, lengths, hashes,
geometry, and [integer ranges](inputs.go), **not** source provenance or
the reliability of an observation.

## Write a 5-degree pack from your own arrays

Use Python 3.10+ and NumPy. Export an `.npz` with the array names below:
three coordinate arrays (`latitude`, `longitude`, `month` = 1 through 12)
and eleven value arrays in the table's **unscaled physical units**, with the
geometry and month axes already aligned. The exporter rounds to nearest integer, ties to even.
`huss` and both mask fractions are
fractions, not percentages. Do not fill missing data merely to pass the
shape check. This exporter builds the prescribed spherical areas and does no
regridding, unit inference, time aggregation, or climate generation.

Save the following as `prepare_5degree.py` and run
`python prepare_5degree.py my-monthly-arrays.npz ./my-5deg-pack`.
The target directory must not exist. Then pass it to `soliii-globe new`
above; the production reader is the final format check.

```python
import json
import sys
from hashlib import sha256
from pathlib import Path

import numpy as np

GRID = (36, 72)
MONTHLY = (12, *GRID)
WATER_UNIT = "kg m-2 s-1 *1e9"
FIELDS = [
    ("elevation_m", "elevation_dm.i4", GRID, "dm", 10, -200_000, 200_000),
    ("land_fraction", "land_ppm.i4", GRID, "ppm", 10**6, 0, 10**6),
    ("ice_fraction", "ice_ppm.i4", GRID, "ppm", 10**6, 0, 10**6),
    ("land_elevation_m", "land_elevation_dm.i4", GRID, "dm", 10, -200_000, 200_000),
    ("tas", "monthly_tas.i4", MONTHLY, "mK", 10**3, 100_000, 400_000),
    ("pr", "monthly_pr.i4", MONTHLY, WATER_UNIT, 10**9, 0, 10**7),
    ("prsn", "monthly_prsn.i4", MONTHLY, WATER_UNIT, 10**9, 0, 10**7),
    ("evspsbl", "monthly_evspsbl.i4", MONTHLY, WATER_UNIT, 10**9, -10**7, 10**7),
    ("rsds", "monthly_rsds.i4", MONTHLY, "mW m-2", 10**3, 0, 1_500_000),
    ("sfcWind", "monthly_sfcWind.i4", MONTHLY, "mm s-1", 10**3, 0, 200_000),
    ("huss", "monthly_huss.i4", MONTHLY, "kg/kg *1e7", 10**7, 0, 10**7),
]


def pack(source, output):
    axes = {
        "latitude": -87.5 + 5 * np.arange(36),
        "longitude": 2.5 + 5 * np.arange(72),
        "month": np.arange(1, 13),
    }
    edges = np.deg2rad(np.arange(-90, 91, 5, dtype=np.float64))
    row_areas = (6_371_000**2 * np.deg2rad(5)) * np.diff(np.sin(edges))
    encoded = {
        "cell_area_m2.i8": (np.broadcast_to(np.rint(row_areas[:, None]), GRID).astype("<i8"), "m2"),
    }
    with np.load(source, allow_pickle=False) as data:
        for key, expected in axes.items():
            if not np.array_equal(data[key], expected):
                raise ValueError(f"{key} must match the documented axis in order")
        for key, name, shape, unit, scale, low, high in FIELDS:
            values = data[key]
            if values.shape != shape or values.dtype.kind not in "fiu":
                raise ValueError(f"{key}: expected a numeric array of shape {shape}")
            values = values.astype(np.float64)
            if not np.isfinite(values).all() or ((values < low / scale) | (values > high / scale)).any():
                raise ValueError(f"{key}: missing, nonfinite, or out-of-range input")
            encoded[name] = (np.rint(values * scale).astype("<i4"), unit)

    land = encoded["land_ppm.i4"][0]
    land_z = encoded["land_elevation_dm.i4"][0]
    if ((land == 0) & (land_z != 0)).any():
        raise ValueError("land_elevation_m must encode to zero where land_ppm encodes to zero")
    if not (land < 1_000_000).any():
        raise ValueError("at least one cell must have ocean area")

    manifest = {"order": "Latitude south to north, longitude eastward from 0 degrees", "files": {}}
    output.mkdir()  # No overwrite; the parent must already exist.
    for name, (array, unit) in encoded.items():
        payload = array.tobytes(order="C")
        (output / name).write_bytes(payload)
        manifest["files"][name] = {
            "shape": list(array.shape), "dtype": array.dtype.str,
            "unit": unit, "sha256": sha256(payload).hexdigest(),
        }
    (output / "manifest.json").write_text(
        json.dumps(manifest, indent=2, sort_keys=True) + "\n",
        encoding="utf-8", newline="\n",
    )


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("usage: prepare_5degree.py INPUT.npz NEW_DIRECTORY")
    pack(Path(sys.argv[1]), Path(sys.argv[2]))
```

## Identity and compatibility

The manifest's SHA-256 is over its exact UTF-8 bytes. A localized historical
pack or a renamed derivative does not keep the historical manifest identity.
Keep your raw inputs, conversion parameters, provenance and file digests
explicitly. Do not edit an archived source or reuse a seal to bless a new pack.
A [joint mask](joint.go) requires four area classes tied to actual matching
source geometry and to the selected base manifest digest; giving an invalid
mask is an error, not a fallback to the overlap upper bound.

## Format-only diagnostic

`go run ./world/earth/ocean/cmd/climate-fixture -resolution 5 ./synthetic-five`
(or `-resolution 0.5 ./synthetic-half`) is still available to check the reader's
file contract. It makes synthetic forcing with deliberate snow and evaporation
edge cases. Do not use it to fill missing forcing or satisfy a native profile's
data requirements.

