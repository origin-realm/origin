# Map solar eclipse visibility at your sites

Use `eclipse-map` to export modeled visibility windows as a GeoJSON point
layer. This is an **unsealed preview**, not an observation or a forecast with
verified error bounds.

## Build

From the complete ORIGIN source root, use the source guide's reference
toolchain, Go 1.26.7. The module declares Go 1.23; that declaration does not
establish that this command has been tested with Go 1.23.

```sh
go build -mod=readonly -buildvcs=false -trimpath -o eclipse-map ./cmd/eclipse-map
```

On Windows, set the output name to `eclipse-map.exe`. The command needs no
research tables, account, or network at runtime.

## Make a map

Save this as `sites.csv` in UTF-8 without a BOM. The example uses approximate
city-area points for planning, not surveyed observing stations. Zero means
zero metres above the WGS84 ellipsoid here; replace it and the coordinates
with those of your observing sites.

```csv
id,name,lat_deg,lon_deg,elevation_m
MDP,Mar del Plata,-38.0,-57.55,0
BUE,Buenos Aires,-34.6,-58.4,0
ACC,Accra,5.55,-0.20,0
LOS,Lagos,6.5,3.4,0
ADD,Addis Ababa,9.0,38.75,0
REK,Reykjavik,64.15,-21.9,0
```

Keep the exact header and at least one site. IDs must be unique and nonempty,
with no surrounding whitespace, and names cannot be blank. Quote a name
containing a comma. Use finite latitude (−90 to 90 degrees), longitude
(−180 to 180 degrees), and ellipsoid height (−500 to 10,000 metres).

Run in a shell with file redirection:

```sh
./eclipse-map -date 2027-02-06 -dut1 -0.15545 -dut1-next -0.15637 < sites.csv > eclipse.geojson
```

In Windows Command Prompt, replace `./eclipse-map` with `eclipse-map.exe`.
Check the exit status before opening the output file. Input errors and dates
with no central eclipse found exit nonzero and emit no GeoJSON. The search
does not evaluate non-central eclipses; that diagnostic does not rule out a
partial eclipse.

All three flags are required. `-date` is the UTC date of greatest eclipse,
not a site's local date. `-dut1` and `-dut1-next` are UT1−UTC seconds at
00:00 UTC on that date and the next, each in [−0.9, 0.9]. The sample values
are predictions from [IERS Bulletin A, Vol. XXXIX No. 051, 2026-12-17](https://datacenter.iers.org/data/6/bulletina-xxxix-051.txt)
for 2027-02-06 (MJD 61442) and 2027-02-07 (MJD 61443), not measurements.
Supply values for your date; the command does not look them up.

The model interpolates DUT1 and assumes TAI−UTC = 37 s, as given in
[IERS Bulletin C 72](https://datacenter.iers.org/data/html/bulletinc-072.html).
It does not handle leap seconds; use only when that offset applies throughout
the calculation. The preview date range is 2026-01-01 through 2027-06-30
inclusive, around the embedded 2026-12-22 orbit epoch. It includes 2026-08-12
and 2027-02-06; the date range is not an accuracy claim.

## Read the layer

Open the GeoJSON file in your GIS. Each Point uses WGS84 coordinates
`[longitude, latitude]`, although the CSV asks for latitude first. The
collection and individual points carry the UTC date, unsealed preview status,
and input time assumptions. `event_eclipse_type` labels the **whole event**
(annular, total, or hybrid). It does not say what is visible at any site.

Filter on `kind`:

- **`site`**: use `visibility` and the UTC interval
  `visible_start_utc` to `visible_end_utc` for the local view, not the
  event type. `none` means no modeled overlap of the Sun and Moon at the site;
  `below_horizon` means the modeled overlap is out of sight. A
  `_horizon_limited` suffix means the view is clipped; even
  `annular_horizon_limited` does not guarantee a visible ring. Available
  contact fields are `c1_utc`, `c2_utc`, `maximum_utc`, `c3_utc`, and
  `c4_utc`. A sunset can end the interval without a visible C4. Do not infer
  missing contacts or the overlap of a particular phase from a whole-eclipse
  visibility interval.
- **`centerline_sample`**: a point sampled along the centerline, not a path
  boundary or footprint.
- **`greatest`**: where the modeled shadow axis comes closest to Earth's
  center, not a site's local maximum. Both path point kinds carry a `utc`
  timestamp with `Z` and a separate `ut1` clock reading without a UTC suffix.
  Use `utc` for UTC time filters.

The model uses the Sun's upper limb and a flat geometric horizon. It omits
terrain, horizon dip, refraction, weather, and lunar limb relief. Near the
horizon or the shadow edge, the actual view may differ. Timestamp precision
is not an error bound; this preview is not a source of safety-critical timings.
