# Deep rounding-midpoint constructions

`deep_midpoints.py` emits binary64 reference rows for `atan2`, `hypot`, `pow`,
`fma`, and `muladd`. It uses the Python 3.10+ standard library and exact integer
arithmetic. It reads no corpus and needs neither the Go package nor MPFR.

```sh
python -B deep_midpoints.py atan2 --start 0 --count 8
python -B deep_midpoints.py hypot --start 99999 --count 1
python -B deep_midpoints.py pow --start 0 --count 8
python -B deep_midpoints.py fma --start 0 --count 8
python -B deep_midpoints.py muladd --start 0 --count 8
```

Each row contains the arguments followed by one result: lowercase 16-digit
hexadecimal binary64 words, single spaces, and an LF byte. The valid indices
are 0 through 99,999. These are narrow new input families, not the historical
vectors and not replacements for the Go test's pinned reference files.

## Why the result words are known

Write `n` for the index and `delta = 2^-1074` for the smallest positive
subnormal. For `atan2((2n+1)*delta, 2)`, the real angle is
`atan(t)` with `t = (n+1/2)*delta`, exactly the midpoint between `n*delta`
and `(n+1)*delta`. The integral of `s^2/(1+s^2)` from 0 to `t` gives
`0 < t-atan(t) < t^3/3`. Dividing by `delta` gives a midpoint distance
less than `2^-2099` ulp, since `100000^3/3 < 2^49`. The lower word `n`
wins, including positive zero at `n = 0`. Rounding first to a wide-exponent
192-bit nearest value loses that correction and can round incorrectly when
`n` is odd.

For `hypot`, let `u = 2^-52`, `M = (4n+1)*2^50`, and
`q = floor(sqrt(M))`. Choose `k = q+1` if `M` is a square or `n` is odd,
otherwise `k = q`. Use `x = 1+(2k+n)*u` and `y = 2^-26*(1+k*u)`;
both are exact binary64 inputs. For `h = hypot(x,y)` and the midpoint
`m = x+u/2`, expanding the squares gives `h^2-m^2 = u^3*(k^2-M)`.
Thus the sign of `k^2-M` selects the endpoint. Its absolute value is
nonzero and at most `2q+1 < 2^36`. Since `h+m > 2`, the distance from
the midpoint is less than `2^-69` ulp.

For `pow`, put `t = (2n+1)*2^-53`, `x = 1-t`, and `y = -x`.
The target midpoint is `1+t`. With `D = log(1+t)+(1-t)*log(1-t)`,
the derivative `-log(1-t)-t/(1+t)` equals the integral of `s/(1-s)`
from 0 to `t` plus `t^2/(1+t)`. It is positive and below `2*t^2` on
`0 < t < 1/2`. Hence `0 < (1+t)-x^(-x) = (1+t)*(1-exp(-D)) < t^3`.
The lower word `0x3ff0000000000000+n` wins. The midpoint distance is
less than `(2n+1)^3*2^-107 < 2^-54` ulp, and less than `2^-107` at `n = 0`.

For `fma` and `muladd`, use `a = 2^1023*(1+(2n+1)*u)`, `b = 1.5`,
and `c = -delta` for even `n`, `+delta` for odd `n`. The exact product
lies halfway between word `L = 0x7fe8000000000000 + 3n+1` and word `L+1`,
whose spacing is `2^971`. For the fused result, `c` chooses the lower
endpoint for even `n` and the upper for odd `n`, at a distance of
`2^-2045` ulp from the midpoint. The split product rounds to the even
endpoint instead, and the tiny addend cannot change that nearest word.
For the same arguments the two operations always return different words.

## Verify with the separate MPFR oracle

With [reference_oracle.py](REFERENCE_ORACLE.md) and its dependencies installed,
run the following in this directory. The generator itself needs no MPFR.

```sh
python -B -c "from deep_midpoints import OPERATIONS, words; from reference_oracle import answer; assert all(answer(op, *row[:-1]) == row[-1:] for op in OPERATIONS for row in (words(op, n) for n in (0, 1, 31, 32, 99999)))"
```

