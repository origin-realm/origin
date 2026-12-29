# Keep exact numbers across a boundary

Use binary64 words to compare numerical results and checked integer arithmetic to keep a quantity intact when it is divided or carried to the next interval.

Set up a [separate Go module](use-go.md). The packages here do not require a world or an inference provider. They solve different problems: rounding real functions to binary64 is not the same as preserving an integral amount across allocations.

## Reproduce a binary64 calculation

For an input such as a measured fractional change `x`, `nearest.Log1p(x)` calculates the natural logarithm of `1+x` without making your caller form `1+x` first. Likewise, `Expm1(x)` computes the exponential minus one. These are useful near zero, where adding or subtracting 1 in the caller can lose the signal you intended to measure. The [import check](use-go.md) shows how to record both words.

Import `github.com/origin-realm/origin/seshat/nearest`. Use `Sincos(x)` with radians, returning sine then cosine; `Atan2(y, x)` uses the same argument order as Go's `math.Atan2`. Choose `FMA(x,y,z)` only for a calculation that rounds the exact product plus `z` once; use `MulAdd(x,y,z)` when the intermediate product must be rounded separately. Those operations are not interchangeable even on the same machine.

Save the operation, arguments in order and source revision with the hexadecimal `math.Float64bits` words. Include both output words for paired outputs. This retains negative zero and values that a JSON number field cannot carry, such as NaN or infinity. For the API's invalid real results the canonical quiet NaN word is `7ff8000000000000`; signed zeros are meaningful. Decode a stored word into a `uint64` and call `math.Float64frombits` to obtain the original input, not a decimal approximation.

The numerical contract targets round-to-nearest, ties-to-even. The finite reference corpora are not a proof for every input and are not a runtime dependency. In particular, `Pow(x,y)` can panic if its fallback cannot decide the rounding direction; it does not silently return a guess. If your application must keep processing after an input like that, isolate the call at your application boundary and mark that result as failed. Do not treat NaN, a panic, or a mismatch with `math` as interchangeable. For comparison, keep the bit patterns, operation and build versions before investigating.

### Compare outside results and replay a disputed row

The reference tools in `seshat/nearest` are for numerical research with a complete source copy that includes the Python files. They are not required by the Go import, supplied by a binary-only installation, or dependent on the historical private corpus. Start with a saved layered reference block containing `inputs.txt`, `answers.txt` and `receipt.json`. Obtain its expected receipt SHA-256 **separately from the block**. Then run your other implementation on those exact inputs in order. Save its results as a separate file in the provided-reference format: `nearest-binary64-v1` header, one lowercase operation and its input and result words per row separated by single spaces, then `end N` with the row count. Each word has exactly 16 hexadecimal digits and each line, including the footer, ends with a newline. For `sincos`, put sine first.

Run from the source's `seshat/nearest` directory in a POSIX shell. Set `block` and `outside` to absolute paths to your saved block and result file; set `pin` to the separately recorded receipt SHA-256:

```bash
python3 -B -S reference_layers.py verify "$block" --expect "$pin"
python3 -B -S reference_compare.py "$block" "$outside" --expect "$pin"
```

Python 3.10 or later is enough for these two commands; neither needs Go, MPFR, gmpy2, package installation, or network access. For a standalone copy of the comparator, keep `reference_compare.py`, `reference_layers.py`, `provided_reference.py`, `deep_midpoints.py` and `log1p_midpoints.py` together. Compare verifies the pinned block before reading the outside result. A match reports the full row and result-word counts. A mismatch identifies the first differing word by its layer, slot, operation and one-based physical line, with got, want and differing bits. If structure is malformed or the stream ends early, a partial count is not a complete comparison. A copy of the answer bits can match; this check cannot establish independent execution, provenance, IEEE exception flags or correctness outside the finite inputs.

When the first difference has a valid physical data line, set `line` to that number and `new_row` to a new, absent output directory. A replay regenerates the addressed reference row and checks it against the pinned row; it does not run the outside implementation. To generate a first block, set `new_block` to another absent directory, run the second command below and record the printed receipt SHA-256 separately before handing it off.

```bash
python3 -B reference_layers.py replay "$block" "$new_row" --expect "$pin" --line "$line"
python3 -B reference_layers.py build edges "$new_block" --start 0 --count 4
```

Replay and generation require the sibling `reference_oracle.py` and its gmpy2/MPFR dependency (the documented arithmetic versions are gmpy2 2.3.2 and MPFR 4.2.2). To certify just one exact input using that same dependency, try `python3 -B reference_oracle.py eval log1p 3fe0000000000000`. See `seshat/nearest/REFERENCE_COMPARE.md`, `seshat/nearest/REFERENCE_LAYERS.md` and `seshat/nearest/PROVIDED_REFERENCE.md` in source for operation arities, additional layers and input-file workflows. None of these finite comparisons replaces the historical corpus check or proves correct rounding for every input.

## Allocate an integer quantity without losing the last unit

Import `github.com/origin-realm/origin/seshat/whole` when your inputs already have integer units. If distributing a fixed stock in proportion to measured areas, choose an ordered partition of the total area. For nonnegative stock, `AreaPart` floors each cumulative share before subtracting; adjacent intervals cover the stock exactly. Independently flooring each fractional allocation would not generally preserve it.

This function takes your stock and ordered positive area readings. It returns each share in the original stock unit and rejects an overflow while adding areas.

```go
import (
    "fmt"
    "math"

    "github.com/origin-realm/origin/seshat/whole"
)

func allocate(stock int64, areas []int64) ([]int64, error) {
    if stock < 0 || len(areas) == 0 {
        return nil, fmt.Errorf("need nonnegative stock and a nonempty partition")
    }
    var total int64
    for _, area := range areas {
        if area <= 0 || area > math.MaxInt64-total {
            return nil, fmt.Errorf("invalid area or total exceeds int64")
        }
        total += area
    }

    shares := make([]int64, len(areas))
    var before int64
    for i, area := range areas {
        after := before + area
        share, err := whole.AreaPart(stock, before, after, total)
        if err != nil {
            return nil, err
        }
        shares[i], before = share, after
    }
    return shares, nil
}
```

If stock is 7 and the area readings in order are 1, 2 and 3, the cumulative shares are 1, 3 and 7; the returned shares are 1, 2 and 4. Reordering equal-area locations can change which location receives a leftover unit. Persist the order and integer unit if the allocation must be reproducible.

## Retain the remainder between calls

Use `whole.MulDivCarry(a,b,carry,divisor)` for unsigned input words when you need both quotient and remainder of `(a*b+carry)/divisor`. To combine successive intervals with the same divisor and scale, feed the remainder into the next call. The intermediate numerator is exact; the quotient must still fit `uint64`. `whole.MulDiv` instead handles signed input with a positive divisor and truncation toward zero.

For daily mass flux, `whole.DailyFlux(rate, area, previous)` takes a signed `int32` rate in nanokilograms per square metre per second, a positive area in square metres, and the prior carry in nanokilograms. It returns whole kilograms and the signed carry, which must stay strictly between `-whole.FluxScale` and `whole.FluxScale` on re-entry. Keep both together with the time step and units. Do not discard carry, or reuse it across a scale change without an explicit conversion. For example, two days at rate 1 over 10,000 square metres produce first 0 kg with 864,000,000 carry, then 1 kg with 728,000,000 carry.

For large or signed whole-joule balances, `ProductWide` produces an exact signed 128-bit `WideJ`; `BigInt` reads its exact value without returning an alias. Use `AreaPartWide` for signed prefix allocation or normalize with `EnergyFromWideJ(value,area)` when you need joules per square metre plus remainder. For -1 joule over 4 square metres the normalized `Energy` is `Jm2=-1, RemJ=3`. This floor-based representation is not the signed remainder convention of `DailyFlux`. The JSON keys are `j_m2` and `remainder_j`; keep the area separately to recover the original value with `WideJFromEnergy`.

Handle `whole.ErrShape` as an invalid input shape or divisor and `whole.ErrRange` as an unrepresentable result. Fix data or widen the representation at the caller; clamping or converting to floating point changes the result. None of these APIs decides how an instrument reading should be rounded to integer units, or whether the measurements describe a valid physical model.
