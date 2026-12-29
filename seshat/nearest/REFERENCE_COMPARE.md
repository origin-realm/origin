# Compare an outside binary64 result stream

Use this tool after a separate implementation has run on the exact inputs
you intend to test. It checks data only: it does not run the implementation
or need Go, gmpy2, or MPFR.

With Python 3.10 or later, run from `seshat/nearest` in a checkout that
includes this tool. For standalone use, keep `reference_compare.py`,
`reference_layers.py`, `provided_reference.py`, `deep_midpoints.py`, and
`log1p_midpoints.py` together. Comparing or verifying existing files
requires no package installation or network access.

## Compare a pinned layered block

For a [layered reference block](REFERENCE_LAYERS.md), use its externally
recorded receipt pin:

```sh
python -B -S reference_compare.py BLOCK OUTSIDE-RESULTS --expect RECEIPT_SHA256
```

The existing verifier checks the receipt and both reference files
before the comparison reads the outside results. Do not derive your
expected pin from the block you are checking.

## Compare your own inputs, answers, and outside results

If you started with [your own input file](PROVIDED_REFERENCE.md), pass it,
the outside results, the generated reference answers, and both separately
recorded raw-file pins:

```sh
python -B -S reference_compare.py INPUT OUTSIDE-RESULTS --answers ANSWERS --expect INPUT_SHA256 --expect-answers ANSWERS_SHA256
```

Both pins are required. The input file is authoritative: each operation
and every argument must match in both result streams. A different request
with the same row count is an error, even if the two result files agree
with each other. Keep all files unchanged while comparing. Input and
result lines are bounded and read in order; there is no row limit in
this mode.

## Format and diagnostics

Both answer files use the same format: the `nearest-binary64-v1` header,
one operation followed by all input and result words per row, and an
`end N` line counting the data rows. Use single spaces and exactly 16
hexadecimal digits per word. Uppercase and lowercase hexadecimal are
equivalent, and LF or CRLF line endings are accepted. Every result line,
including the footer, must be terminated. Comments belong only in a
supplied input file; result streams cannot reorder rows or contain
trailing bytes.

Outputs are compared as bits, including signed zero, NaN payloads, and
both `sincos` results. The first mismatch gives the operation, one-based
output line and result column, input words, got and want words, XOR,
and the highest differing bit (least significant bit is 0). A layered
block also gives `layer:slot:operation`; a provided input file gives its
physical input line, counting comments and blank lines.

Numeric differences do not stop the scan. It counts all differing
words if it reaches a valid footer and EOF. If malformed structure
prevents completing the scan, it reports the first numeric difference
and the structural issue separately. Reported coverage counts only
checked rows and words. A matching report requires full coverage.

## Python API and replay

Call `reference_compare.compare(block, results, expected)` for a block,
or `reference_compare.compare_provided(inputs, results, answers, expected_inputs, expected_answers)`
for your own input file. Success returns a `Comparison` with `rows` and
`outputs`. A `ComparisonError` can be handled without parsing its text:

```python
from reference_compare import ComparisonError, compare_provided

try:
    report = compare_provided(inputs, results, answers, input_pin, answers_pin)
except ComparisonError as error:
    print(error.input_line, error.line, error.column)
    print(error.comparison, error.integrity_error)
    raise
```

`line` is the result-file line number. The exception also exposes
`kind`, `stream`, `address`, `operation`, `inputs`, `got`, `want`, `xor`,
and `highest_differing_bit` where applicable.

For a layered block, pass the reported output-file line to the existing
replay command. For example:

```sh
python -B reference_layers.py replay BLOCK NEW --expect RECEIPT_SHA256 --line 2
```

Replay and generation require gmpy2 with MPFR. For your own input file,
revisit the reported physical input line directly.

The pinned answers file itself, including an alias or hard link, is not
an outside file. A separate copy can match: agreement verifies only the
supplied bits, not independent execution, authorship, or provenance.
This does not test IEEE exception flags or rounding modes, and does not
accept other test-suite formats.

