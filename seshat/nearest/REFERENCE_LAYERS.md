# Generate a layered binary64 reference block

From `seshat/nearest`, use Python 3.10 or later with the
[reference oracle](REFERENCE_ORACLE.md) and gmpy2 with MPFR to generate
or replay a block. Only the optional `reduce` layer also needs
`sincos_reduction.py`. Existing blocks can be verified and compared
with the Python standard library alone.

## Start with a small block

From a checkout with the tools, choose a new output path:

```sh
python -B reference_layers.py build edges smoke --start 0 --count 4
```

This writes `smoke/inputs.txt`, `smoke/answers.txt`, and finally
`smoke/receipt.json`. It produces 72 rows and 76 result words. The
measured receipt SHA-256 for this example is
`02018fc1c8714bd82c31a67abf69f00a2e290596e1cf20f7fdd0406514a3c8e3`.
Keep the receipt pin outside the block. Do not use an interrupted
directory without a complete, pinned receipt.

Run your other implementation on `smoke/inputs.txt`, write its separate
result file in the [existing format](REFERENCE_COMPARE.md), and compare:

```sh
python -B -S reference_compare.py smoke outside-results.txt --expect 02018fc1c8714bd82c31a67abf69f00a2e290596e1cf20f7fdd0406514a3c8e3
```

For verification without an outside result, run
`python -B -S reference_layers.py verify smoke --expect PIN`, replacing
`PIN` with the recorded receipt hash. To rebuild and require the same
pin, add `--expect PIN` to the original build command and use a new
destination.

If the comparison reports physical output line 35, this replays
`edges:1:sincos` into a new directory:

```sh
python -B reference_layers.py replay smoke one-row --expect 02018fc1c8714bd82c31a67abf69f00a2e290596e1cf20f7fdd0406514a3c8e3 --line 35
```

The header is line 1 and the first case is line 2. Neither the header
nor the completion line can be replayed.

## Choose more cases

A slot visits operations in the fixed layer order. Addresses are
`(layer, zero-based slot, operation)` in `nearest-reference-layers-v1`.
Use `--op` to select one operation without renumbering. A block contains
1 to 128 slots. To continue the smoke example, use
`python -B reference_layers.py build edges next-block --start 4 --count 2`
with the same layer and operation filter. Changing the number of slots
does not change their inputs or answers.

| Layer | Slots | Cases |
| --- | --- | --- |
| `edges` | 0..29 | All 18 operations, including domain edges and underflow, overflow, subnormal, and saturation transitions. |
| `wide` | 0..16367 | All 18, with complementary exponent pairs. Large trigonometric inputs use adjacent words across cycles of 2,046 slots. |
| `near` | 0..99999 | All 18; MPFR midpoint samples. Selection uses cosine for `sincos` and the product stage for `muladd`. |
| `deep` | 0..99999 | `atan2`, `fma`, `hypot`, `log1p`, `muladd`, and `pow`; exact integer constructions checked against MPFR. |
| `reduce` | 0..511 | Optional `sincos` samples near multiples of pi/2, checked against MPFR. They probe argument reduction rather than rounding midpoints. |

The `edges` threshold anchors bracket `log(2^-1075)` and
`log((2 - 2^-53)*2^1023)` for `exp`, `log(2^55 - 1)/2` for `tanh`, and
`-1075` for `pow(2,y)`. They include the immediate neighbors, a finite
fused result whose split product overflows, subnormal ratios and norms,
and neighbors of large trigonometric arguments.

These are finite test sets. The optional internal Go check, where
available, tests the ORIGIN implementation only. To compare externally
obtained result words, use the public Python comparison above.

