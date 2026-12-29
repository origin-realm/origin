# Recompute binary64 reference answers

`reference_oracle.py` computes all 18 nearest operations independently of the
Go implementation. It uses Python 3.10 or later and gmpy2 2.3.2 with MPFR
4.2.2 (the tested arithmetic versions). With these dependencies already
available, the commands below run offline and never modify the source corpus.

## Try it without a corpus

From `seshat/nearest`, certify one input or run the oracle tests:

```sh
python -B reference_oracle.py eval fma 3ff0000000000001 3ff8000000000000 8000000000000001
python -B -m unittest test_reference_oracle
```

To generate hard cases, choose a new output directory and a new report
path outside the checkout:

```sh
python -B reference_oracle.py hard /absolute/path/fresh-answers --rows 8 > /absolute/path/midpoint-distances.tsv
```

## Sample or recompute a private corpus

These optional commands require an already authorized local corpus that
is not included in the public source tree. Choose a new output directory
outside the checkout for `regenerate`:

```sh
python -B reference_oracle.py check /absolute/path/private-corpus --rows 16
python -B reference_oracle.py regenerate /absolute/path/private-corpus /absolute/path/recomputed-prefix --rows 16
```

## What the commands check

`eval` writes one reference row. In Python, call
`answer(operation, *input_words)` with unsigned 64-bit integers; the result is
a tuple of words in file order. The [provided-answer format](PROVIDED_REFERENCE.md)
describes the binary64 words, including signed zero, canonical NaN, `atan2(y, x)`, and sine before cosine. For example, the row above has
output `3ff8000000000001`; the same arguments to `muladd` produce
`3ff8000000000002`.

The direct path evaluates in the IEEE binary64 MPFR context, nearest-even with
subnormals. A second path computes an outward MPFR enclosure at 192 bits,
doubling up to 6144 if necessary, and independently converts each bound to
binary64 by exact integer rounding. Both bounds must round to the same word
as the direct path. Translating between words and MPFR uses integers rather
than host floats, so host flush-to-zero mode cannot change subnormal words.
A direct result that is not already representable in binary64 is rejected,
not rounded a second time. The direct path supplies the zero sign when both bounds
are exactly zero with opposite signs. `muladd` certifies the product before
using that rounded word to compute and certify the sum. Any unresolved
enclosure or path disagreement is an error. The paths share MPFR arithmetic;
this is not a proof of MPFR or exhaustive validation of the Go package.

`check` certifies the first N rows of each of the 18 files. It rejects missing
or short files, malformed sampled rows, and any changed sampled answer bit.
It does not examine the rest of a file or check the original custody hashes.

`hard` reads no corpus. It places outputs near rounding midpoints using inverse
functions, crossings of near-integer local slopes, and explicit root and
fused-product constructions. It reports the distance to a rounding midpoint
in local ulps as an exact rational interval, using the directed result bounds.
For `sincos` the report measures cosine; for `muladd` it measures the product
stage. The tests construct eight inputs per operation and check that each
reported upper bound is less than one millionth of an ulp. These are new,
purposeful cases, not recovered input-selection history or a replacement for
the historical corpus's coverage.

`regenerate` reads the arguments from each `.txt.gz`; rows may contain just
arguments or arguments followed by ignored answer columns. Omit `--rows` to
recompute every input in that directory. Both writing commands require a new
output directory and write the 18 gzip files plus `SHA256SUMS` (plain LF
text) and `SHA256SUMS.gzip` (archive bytes). Do not use an incomplete
destination from a failed run. Archive bytes are deterministic for the same
inputs and runtime; other gzip encoders can differ.

The [private Go test](INDEPENDENT_REFERENCE.md#how-this-relates-to-package-checks)'s `NEAREST_ANSWERS` option still requires **100,000 rows per
operation and the original decompressed SHA-256 hashes**. Only a full
regeneration matching those pins is eligible. Prefixes and fresh hard cases
have the same format but cannot pass that test, and neither changes its
checks.

