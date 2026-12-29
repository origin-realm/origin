# A narrow hard-rounding family for binary64 log1p

`log1p_midpoints.py` emits two lowercase 16-digit hexadecimal words per
line, input then answer, separated by one space and terminated by LF.
It uses only the Python 3.10+ standard library and integer arithmetic.
It reads no files, needs no MPFR at generation time, and does not use the
function under test to obtain an answer.

```sh
python -B log1p_midpoints.py --start 0 --count 8
python -B log1p_midpoints.py --start 99999 --count 1
python -B -m unittest test_log1p_midpoints
```

The Python API is `words(index) -> (input_word, answer_word)` for indices
0 through 99,999. The first 2,048 indices use both signs at 1,024
centers. All other indices use offsets at just three of those centers; this
family probes a specific source of rounding difficulty, not broad input
coverage or worst cases over the whole binary64 domain.

## Exact construction

Use odd multiples of three `m` and put `b = floor(log2(m))`,
`u = 2^(2b-104)`, and `T = s*m*2^(52-b)` with sign `s = +/-1`.
Let `A = m^2/3`, which is an odd integer, and `t = T*u`.
For a signed integer offset `j`, the input and midpoint are

    x = t + t^2/3 + j*u = (T + A + j)*u
    c = t - t^2/6 + j*u = (T - A/2 + j)*u.

Here `c = x - t^2/2`. The lower numeric endpoint in units of `u` is
`T - (A+1)/2 + j`. The code selects this endpoint or the upper one and
encodes the signed integer units directly as binary64 words.

For the stated indices, `3 <= m < 6144` and `1 <= b <= 12`.
The magnitude of `T` is at least `2^(52-b) >= 2^40` units away from
either binade endpoint, since no chosen odd `m` is a power of two.
Every shift from `T` to the input or an output endpoint is smaller than
`2^25` units: `A < 2^24` and `abs(j) <= 20000`. Thus the input and
both endpoints keep the sign and binade of `t`; `u` is their local
spacing, and `c` is a true midpoint.

Different signs or different `b` give disjoint words. At fixed sign and
`b`, different centers are at least `6*2^(52-b)` units apart, more than
twice the maximum shift, so their input ranges do not meet. At a fixed
center and sign, every index has a different `j`; the center contributes
only `j = 0`, and each permitted nonzero magnitude contributes both offset
signs once. Therefore no two indices have the same input word.

## Which endpoint wins

At `j = 0`, write `x0 = t+t^2/3` and
`D(t) = log(1+x0)-t+t^2/6`. Direct differentiation gives

    D'(t) = t^3 / (9*(1+t+t^2/3)).

Since `D(0) = 0`, integration gives a positive result for either sign of
`t`. Throughout that interval `1+v+v^2/3 > 35/36`, as
`abs(v) <= abs(t) < 6144*2^-40`. Thus

    0 < D(t)/u < t^4/(35*u) <= 6144^4*2^-80/35 < 2^-34.

For a nonzero `j`, the difference between `log1p(x)` and `c` is
`D(t)` plus the integral of `-(x0+v)/(1+x0+v)` from 0 to `j*u`.
Only `m = 3, 9, 15` occur with offsets; here
`D(t)/(u*abs(t)) < m^3*2^(b-52)/35 <= 15^3*2^-49/35 < 1/10`
by the previous bound. On the integration interval,

    abs(x0+v-t)/abs(t) <= abs(t)/3 + abs(j)*2^(b-52)/m < 2^-35.

Consequently `x0+v` has sign `s`, and the magnitude of the integrand is
between `0.9*abs(t)` and `1.1*abs(t)`. The integral has sign
`-sign(s*j)` and magnitude at least `0.9*abs(j*t)*u`, so the smaller
positive `D(t)` cannot reverse it. The distance to the midpoint in ulps
is less than `1.2*abs(j*t) <= 1.2*27000*2^-49 < 2^-34`.

In all cases the result is strictly on one side and much less than half
an ulp from `c`. Choose the upper numeric endpoint for `j = 0` or
`s*j < 0`, and the lower one otherwise. This includes negative inputs
without reversing the numeric endpoint rule.

For the first positive and negative input, directed high-precision
measurement places each result about 100.83 extra bits from its midpoint
(that is, about `2^-100.83` ulp). A 128-bit nearest evaluation rounds
away the displacement before rounding to binary64 and picks the wrong
endpoint for both.

