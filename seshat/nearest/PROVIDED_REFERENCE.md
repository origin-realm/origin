# Compare your own binary64 inputs

From the checkout's `seshat/nearest` directory, use Python 3.10 or
later. Creating certified answers needs the sibling
[reference oracle](REFERENCE_ORACLE.md) and gmpy2 with MPFR. Comparing
existing files needs only Python's standard library. Neither step opens
the shipped vectors or runs Go.

## 1. Keep the original input file

For example, save the following as `my-inputs.txt`:

```text
# Arguments are binary64 words in call order.
sqrt 4019000000000000
sincos 8000000000000000
```

Use a lowercase operation name and exactly 16 hexadecimal digits per
argument, without `0x`. Spaces or tabs separate fields; hexadecimal
letters may be uppercase or lowercase. Blank lines and lines beginning
with `#` after whitespace are ignored. LF and CRLF are accepted. Each
input line is limited to 256 bytes, including its ending. Repeated rows
are retained in order.

| Arguments | Operations |
| --- | --- |
| One | `acos`, `asin`, `cbrt`, `cos`, `exp`, `expm1`, `log`, `log10`, `log1p`, `sin`, `sincos`, `sqrt`, `tanh` |
| Two | `atan2(y, x)`, `hypot(x, y)`, `pow(x, y)` |
| Three | `fma(x, y, z)`, `muladd(x, y, z)` |

The words can represent signed zero, subnormals, infinities, or NaNs.
The oracle uses canonical NaN `7ff8000000000000` for real-domain errors.
`sincos` returns sine then cosine; `muladd` rounds the product before
adding, unlike `fma`.

Before handing the input to anyone else, record the SHA-256 of your
original request outside the files being checked. Use
`sha256sum my-inputs.txt` or, in PowerShell,
`Get-FileHash -Algorithm SHA256 -LiteralPath my-inputs.txt`. Keep that
pin; do not infer which request was used from an accompanying answer file.

## 2. Generate and pin the reference answers

```sh
python -B provided_reference.py my-inputs.txt my-answers.txt
```

Use a new output path. The writer emits `end N` only after certifying
all `N` data rows. Do not use incomplete output from a failed
generation; an uncertifiable result is an error, not a guess.

Use the same SHA-256 command on the trusted `my-answers.txt` and save
its pin alongside the original input pin. The pins identify raw bytes,
including comments and line endings. Keep both with the request receipt
rather than computing expected hashes from untrusted copies at comparison
time.

## 3. Compare a separate result stream

Run the other implementation yourself on the original inputs. Write
`outside-results.txt` in the existing result format, with the original
input words and the implementation's result words. For the example
above, a matching stream would look like this:

```text
nearest-binary64-v1
sqrt 4019000000000000 4004000000000000
sincos 8000000000000000 8000000000000000 3ff0000000000000
end 2
```

From `seshat/nearest`, replace the two placeholders with the pins you
recorded:

```sh
python -B -S reference_compare.py my-inputs.txt outside-results.txt --answers my-answers.txt --expect INPUT_SHA256 --expect-answers ANSWERS_SHA256
```

This checks both streams against the original operation and argument
words, including repeated rows. Matching results report two rows and
three result words. For a negative example, change the final word of
the `sincos` row from `3ff0000000000000` to `3ff0000000000001`. The command
fails and reports the actual input-file line (including comments),
output-file line, operation, and second result column. A missing
footer or later structural error is reported separately from a first
numeric difference.

See [comparison details](REFERENCE_COMPARE.md) for file rules, the
pinned-block mode, and the Python API. Only the supplied result bits
are checked; agreement does not prove who produced them, test IEEE
exception flags, or establish correctness for all inputs.

