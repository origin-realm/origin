# How much band reweighting would change the winner?

Use [weight_sensitivity.py](weight_sensitivity.py) to compare two candidates
against the same reference when only the area and area-weighted absolute error
total for each band are available. It gives the exact range of the difference
in weighted mean absolute error (MAE), not just a comparison at two selected
weighting rules. It needs Python 3.8+ and the standard library; no ORIGIN
installation, account, source data, or network connection is needed.

From the source distribution root, run the saved NOAA CORe case:

```sh
python -B cmd/temperature-history/weight_sensitivity.py cmd/temperature-history/real-case/case.json --ratio 2
```

With a bound of 2, the saved 36 bands favor A (January 2020) over B (January
2021) for every allowed weighting. The area-only difference is about
252.677 mK; the attainable range is about 124.112 to 409.280 mK. The first
possible tie is at `20606496690724481/4496277600154932`. This concerns those
two candidates and the retained measurements, not January temperatures in
general.

### Two changes can reverse a result that survives either change alone

Re-run the command above with `--ratio 4`. The intact table still favors A
for every allowed weighting: its minimum B minus A is about +18.673 mK.
Deleting any single band without reweighting also leaves A ahead. But
deleting one band **and** allowing coefficients up to 4 permits B to win
for three of the 36 deletions: bands 30, 31, and 32 (55–60°, 60–65°, and
65–70° N, respectively).

For example, after dropping band 31, the area-only difference is still
about +212.510 mK. Take P and N from that row's `remaining.critical`:
`142181149600310201 / 35970220801239456` is the exact tie threshold, below
4. To check a reversal directly, give every **remaining** band with B
error less than A error coefficient 4, and every other remaining band
coefficient 1. The numerator is `P - 4*N = -1699733604647623` mK·m²,
so with positive weighted area, B wins. This is a sign witness, not
necessarily the most negative normalized difference. As a cross-check,
copy the retained band array to a custom top-level `bands` table and remove
the named row before running with `--ratio 4`. The minimum B minus A after
each of those three deletions is approximately −0.764, −1.600, and
−0.952 mK, respectively. Each reversal is less than 0.002 K and holds for
the retained integer totals only; these results do not establish a reversal
with temperatures before millikelvin rounding. This is a post hoc stress
test, not part of the original NOAA comparison or a claim that any band
should be omitted.

## Use your own data

Save a UTF-8 file named `bands.json`:

```json
{
  "bands": [
    {"area_m2": 10, "a_absolute_error_mk_m2": "0", "b_absolute_error_mk_m2": "20"},
    {"area_m2": "10", "a_absolute_error_mk_m2": 10, "b_absolute_error_mk_m2": "0"}
  ]
}
```

```sh
python -B cmd/temperature-history/weight_sensitivity.py bands.json --ratio 2
```

This table has an area-only lead of 1/2 mK for A. At `--ratio 2`, a tie is
possible but B cannot win. Try `--ratio 199/100` to keep A strictly ahead and
`--ratio 201/100` to allow B to win. Use `-` in place of the filename to read
UTF-8 JSON from standard input. Successful runs print one JSON object;
malformed input produces a diagnostic on stderr and exits with status 2.

- Each row is one band in the order you want to reference it. Use a positive
  area in square metres and nonnegative sums in millikelvin times square
  metres. An error sum is the sum of each cell's area times its absolute
  error, **not** the band's MAE. A and B need to use the same cells, areas,
  reference, and units. A custom table may cover any number of bands, down to
  one; it does not need a global grid. Use JSON integers or quoted decimal
  integers, not floats, exponents, or booleans. Use strings if your JSON
  producer would round large integers.
- The custom object has only the top-level `bands` key. Every row has the three
  fields above; optionally include both `south_millideg` and
  `north_millideg` on every row. Bounds must be valid and ordered south to
  north, with no overlaps. Custom tables can have gaps: the tool cannot
  determine whether you intended to cover a missing region.
- A saved `real-case/case.json` or the JSON report printed by
  `temperature-history replay` is read from `evidence.bands`. This format
  requires all 36 native 5-degree bands in their original south-to-north
  order, not a subset. Choose a format explicitly: a document with both
  `evidence` and top-level `bands` is an error. Duplicate JSON object keys
  are errors in either format. Native metadata other than the bands is not
  checked.
- Set `--ratio` to a number at least 1, written as an integer, a finite
  decimal, or a fraction such as `17/5`. This bound allows an arbitrary real
  coefficient between 1 and that value for each band, with the **same**
  coefficient applied to A and B in that band.

## Read the result

- `baseline` sets all coefficients to 1, giving the area-weighted MAEs. The
  reported difference is **B minus A**: positive favors A, negative favors B,
  and zero is a tie. `minimum` and `maximum` are exact bounds in mK;
  divide by 1000 for K. Exact values are reduced ratios or integers encoded as
  strings. The `_approx` strings are for display, not tie decisions.
- To reproduce either endpoint, use coefficient `ratio_exact` on the
  one-based `high_weight_band_indices` and 1 elsewhere. Indices are in input
  order, regardless of the ordering used internally. Multiply each row's
  `b_absolute_error_mk_m2 - a_absolute_error_mk_m2` and `area_m2` by its
  coefficient, sum each column, and divide the difference sum by the area
  sum to get the stated exact endpoint. Other weightings can attain the same
  endpoint; these lists provide one witness each.
- `possible_winners` lists every attainable outcome at the requested bound.
  `strict` means the area winner always wins; `tie_possible` means the area
  winner can be tied but not beaten; `flip_possible` means the other
  candidate can strictly win. `always_tied` means every allowed weighting
  ties at this bound. `baseline_tie_breakable` means the area baseline ties
  but weighting can break it in either direction.
- `critical` gives P (the sum of positive per-band error differences), N (the
  sum of the magnitudes of negative differences), and the symmetric bound
  at which an area winner can first tie. When P and N are both nonzero this
  is `max(P,N)/min(P,N)`, independent of which candidate is A. At equality
  there is a tie, not a strict reversal. If P = N > 0, the critical value is 1
  and either candidate can win for any larger bound. If one sign is absent,
  `ratio_exact` is null: there is no tradeoff between opposing signs (and
  if both sums vanish, every weighting ties).
- `leave_one_out` removes each band in turn while keeping all the other data
  and the requested bound fixed. Each `remaining` reports the new area
  baseline and its signed change in B minus A (new minus original), the
  attainable rankings, and the new critical values. It does not repeat the
  normalized endpoint search. A one-band table has no remaining denominator
  after that deletion, so `remaining` is null.

## Why these are exact bounds

Write each band's difference as `d_i = B_i - A_i`, its area as `s_i > 0`,
and its coefficient as `1 <= c_i <= r`. The score difference is
`sum(c_i*d_i) / sum(c_i*s_i)`. Its denominator stays positive.

At the true maximum `x`, the linear expression
`sum(c_i*(d_i - x*s_i))` has maximum zero. Giving coefficient `r` to
bands with `d_i/s_i > x` and 1 to the others maximizes that expression,
so it also attains `x`. For the minimum, assign coefficient `r` below
the threshold instead. Bands on the threshold can use either bound. Thus
each endpoint can be found by sorting local differences per unit area and
checking prefixes (ascending for the minimum, descending for the maximum),
including the empty prefix. This takes O(n log n) arithmetic operations
with exact integers and ratios.

To determine which candidate can win, only the sign of the numerator
matters. Its exact bounds are `P - r*N` and `r*P - N`; a continuous change
of weights can reach every intermediate sign. Giving the high coefficient
to every band of one sign finds a numerator bound, **not necessarily a
normalized endpoint**: weighting also changes the denominator.

## What this does not check

The tool tests sensitivity to a specified *band-level* change in weights.
It cannot recover raw cell data, reverify the source or conversion, replay
or authenticate a history, change weighting within a band, or establish
forecast skill or generalize to another month, resolution, or reference.
Deleting a band is a diagnostic on the supplied table, not an estimate of
sampling uncertainty. See the [saved comparison](real-case/README.md) for the
separate measurement, source, and history checks.
