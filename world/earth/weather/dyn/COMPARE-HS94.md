# Compare two short HS94 runs

Use the original files from two successful `dyn.RunHS94` runs. For a
repeatability check, use the same initial bytes, number of steps, source,
build options, and toolchain and architecture. When testing a change, vary
only that condition. The short case reads `T.init` as exactly 327,680 bytes:
128 x 64 x 5 finite big-endian float64 potential temperatures, stored by
layer, then latitude row, with longitude varying fastest.

## Choose the two pairs of files

In [`RunHS94(input, output, summaries, seals, steps, dump)`](run.go), save the
`summaries` writer for each run and, if wanted, the `seals` writer separately.
The [existing HS94 command](cmd/hs94/main.go) names these outputs `-summaries`
and `-hourly-seals` in short-case mode. Do not use the monitor (the `output`
writer or command stdout), a dump, or any climate (`-days`) output.

### Optional: generate the files

If you have a valid local `T.init` but not the comparison files, run these
commands from the source root. Replace `T.init` with the path to your input
if needed.

~~~sh
go run ./world/earth/weather/dyn/cmd/hs94 -initial T.init -steps 10 -summaries left-summaries.jsonl -hourly-seals left-seals.jsonl
go run ./world/earth/weather/dyn/cmd/hs94 -initial T.init -steps 10 -summaries right-summaries.jsonl -hourly-seals right-seals.jsonl
~~~

All output paths must be new. A failed run can leave empty or partial files.
Do not compare files from a failed run; rerun it with new names and use those
names in the comparison.

## Compare the files

From the source root, run the comparison with Python 3.9 or later. This
example uses the four files from the two 10-step runs above:

~~~sh
python scripts/compare-hs94.py --steps 10 left-summaries.jsonl right-summaries.jsonl --left-seals left-seals.jsonl --right-seals right-seals.jsonl
~~~

Use `--steps N` with the actual run length, 1 through 10. Summaries contain
one JSON record per step, starting at 1. Pass both seal options or omit both
to compare summaries only. The seal files are empty for 1 through 7 steps;
for 8 through 10, they each contain the step-8 record, the first complete hour.

Each step advances 450 seconds. `t_us` and `sealed_t_us` are decimal strings
in microseconds: the last sealed time stays at `"0"` through step 7 and is
`"3600000000"` from step 8 onward. `mass_kg` is a positive decimal integer
string: it must stay constant within each run and is compared exactly
between runs. There is no reference mass to substitute.

## Read the result

The script emits one JSON line. Use the process exit code and its `status`:

| Exit | Status | What to do |
| --- | --- | --- |
| 0 | `byte_equal` | All supplied streams match byte for byte. |
| 1 | `serialization_only` | Records agree but file bytes differ. Check original files for changes such as line endings, spacing, or key order. Do not normalize them to claim an exact repeat. |
| 1 | `sha256_mismatch` | A stored state digest differs. Check the first differing step against the exact initial input, build, toolchain, and architecture before attributing the difference to the model change. |
| 1 | `record_mismatch` | A record value other than the digest differs. Inspect the reported field and confirm you paired the intended runs. |
| 2 | `invalid_input` | Read `errors` for the side, stream, and code, and line, step, or field when present. Check the writer, step count, and whether the file is complete before comparing again. |

For unequal valid inputs, `first_difference` prefers the first record
difference (step, field, and kind) over the first byte difference.
`streams.summaries` and optional `streams.hourly_seals` report
`first_record_difference` and `first_byte_difference` separately. Byte
locations use a one-based line and a zero-based byte offset.

A `sha256` match compares recorded digests. It does not recompute simulated
state, authenticate the files, or establish physical accuracy.

Use untouched outputs from two independent runs. `byte_equal` compares only
the supplied bytes; it cannot tell whether they came from separate runs or
are unchanged from what the writer produced.

## Long climate runs

Compare saved `RunClimate` results without rerunning the model. The short-case
script above does not accept `-days` output. In Go, open each run's final JSON
(the command's stdout in `-days` mode) and pass its reader as `Final` in a
`dyn.ClimateComparisonInput`. Pass the two inputs, left then right, to
[`dyn.CompareClimate`](climate_compare.go). Each final JSON is limited to
1 MiB; both runs must end on the same model day.

If you saved `-summaries` or `-hourly-seals`, pass their JSONL readers in
`Daily` or `Hourly`, respectively. Supply the same cadences on both sides.
List each stream's segments in order, including the original prefix before
a resumed suffix. Each supplied stream must cover the whole cadence from
the first model day or hour through the final day. Gaps, overlaps, and
records on the wrong clock or cadence cause an error, not a partial report.
If both cadences are supplied, each daily close must also match its run's
same-clock hourly seal. The caller owns all readers.

`FirstSealDifference`, when present, locates the earliest differing retained
seal by step and time and gives the differing `mass_kg` or `sha256` and
both values. It does not locate the earliest physical divergence. With
final JSON alone no seal is compared: read the two mass and maximum wind
values and any `ZonalDifferences`. The latter locate changed sample means by
field and zero-based layer and latitude row, not longitude or final state.
The first zonal sample is on day 210; before then there are no zonal means
to compare.

`Equal` covers only the supplied records at the reported coverage.
The comparison does not establish identical input fields, prove that resumed
segments came from a particular checkpoint, authenticate files, or validate
the physics. Keep your own record of which files belong to each run.
