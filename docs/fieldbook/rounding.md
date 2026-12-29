[ORIGIN Fieldbook](index.md) / Computation · 12 of 12

# One last bit, two answers

When two calculations differ by one representable step, check where they round. ORIGIN's `FMA` rounds the exact product plus the addend once. `MulAdd` rounds the product first, then rounds again after adding. The choice matters when you need to reproduce a calculation that specifies an intermediate rounding.

## What a midpoint can reveal

In case 0, take binary64 input words `7fe0000000000001` and `3ff8000000000000` (1.5). Their exact product is the midpoint $m$ between two adjacent numbers $L$ and $U$. The smallest positive binary64 number, $\delta$, is tiny even compared with that one gap:

$$
m=\frac{L+U}{2},\qquad \frac{\delta}{U-L}=\frac{2^{-1074}}{2^{971}}=2^{-2045}.
$$

Subtract $\delta$ before rounding and the exact sum is closer to $L$. Round the product first and the tie goes to $U$, the endpoint whose last significand bit is zero. Subtracting $\delta$ from there is too small a change to leave $U$ after the final round.

| Case 0 addend (hex word) | FMA | MulAdd |
| --- | --- | --- |
| −δ, `8000000000000001` (source) | `7fe8000000000001` (lower) | `7fe8000000000002` (upper) |
| +δ, `0000000000000001` (sign reversed) | `7fe8000000000002` (upper) | `7fe8000000000002` (upper) |

The exact-integer construction deliberately makes the two operations disagree at all 100,000 source indices. The reversed sign is a control, not a source row. This is neither a measured error rate nor evidence that fusion is always preferable.

## Check it yourself

From `seshat/nearest` in a source checkout, run the reference generator with Python 3.10 or later. It uses exact integers and needs neither Go nor MPFR.

```sh
python -B deep_midpoints.py fma --start 0 --count 1
python -B deep_midpoints.py muladd --start 0 --count 1
```

Read each line as three input words followed by the result. Change only `--start` to `1` and check that the even endpoint is now the lower one. The [binary64 guide](../guide/libraries/exact-numbers.md#reproduce-a-binary64-calculation) explains how to preserve those words in your own comparisons.

---

[← When does the counter change?](pulse.md) · [One fire, two endings →](winter.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
