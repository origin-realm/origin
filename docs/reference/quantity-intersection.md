# Intersect quantity constraints

When separate specifications or tests set limits on the same quantity, use
[IntersectQuantities](../../proto/spec/constraint.go) to find their shared
range or identify the two limits that conflict. Pass the constraints in source
order. Matching units alone do not establish that the sources describe the
same quantity.

## Try it with two sources

Each measurement represents `Digits * 10^(-Position)` in its `Unit`. In this
program, the first source gives a closed range from 0 to 1.00 m and the second
requires more than 1.0 m. `spec.RulebookRealm` tells ORIGIN which rulebook to
use to admit the inputs.

```go
package main

import (
	"fmt"
	"log"

	"github.com/origin-realm/origin/proto/spec"
)

func main() {
	floor := spec.Measurement{Digits: 0, Position: 0, Unit: "m"}
	ceiling := spec.Measurement{Digits: 100, Position: 2, Unit: "m"} // 1.00 m
	cutoff := spec.Measurement{Digits: 10, Position: 1, Unit: "m"}   // 1.0 m

	constraints := []spec.Quantity{
		{
			Word: "interval",
			Ends: []spec.Measurement{floor, ceiling},
		},
		{
			Word:        "bound",
			Value:       &cutoff,
			Side:        "lower",
			Inclusivity: "strict",
		},
	}

	result, err := spec.IntersectQuantities(spec.RulebookRealm, constraints...)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("empty=%t\n", result.Empty)
	if result.Lower != nil {
		fmt.Printf("lower: source %d, inclusive=%t\n", result.Lower.Index, result.Lower.Inclusive)
	}
	if result.Upper != nil {
		fmt.Printf("upper: source %d, inclusive=%t\n", result.Upper.Index, result.Upper.Inclusive)
	}
}
```

The strict bound gives `empty=true`: the lower endpoint comes from source 1
and the upper endpoint comes from source 0. Change `Inclusivity` to
`"inclusive"` to allow 1.0 m itself. The result is then not empty: both
sides admit exactly 1 m, with the original 1.0 m and 1.00 m writings intact.

## Inputs and results

- An `"interval"` has two closed `Ends`, lower first. For a `"bound"`, set
  `Value` to the measurement's address, `Side` to `"lower"` or `"upper"`,
  and `Inclusivity` to `"strict"` (exclude the boundary) or `"inclusive"`
  (include it). An empty input list, reversed interval, or a different word
  such as `"none"` or `"conventional"` is an error. A conventional value and
  envelope do not imply limits.
- Check the error before using the result. For example, `Side: "above"` or
  mixing `"m"` and `"cm"` returns an error, not an empty intersection. If
  there is no error, a nil `Lower` or `Upper` means that side is unbounded.
  Each selected endpoint keeps its original `Measurement`, its `Inclusive`
  flag, and the zero-based `Index` into the input slice. An empty
  intersection retains both endpoints so you can locate the conflict.
- A higher lower limit or a lower upper limit is tighter. At the same value
  on the same side, a strict limit beats an inclusive one, then a higher
  `Position` wins, then the earlier input wins. If the selected lower and
  upper values are equal, that value is allowed only if both are inclusive.
- Units must be nonblank and match exactly. Every endpoint must be
  comparable at the finest input position using exact signed 64-bit decimal
  alignment, even if it will not limit the result. The error preserves
  `ErrMeasurementOverflow` when alignment overflows. There is no conversion,
  rounding, or floating-point approximation. The scale is only for comparison:
  `0 < x < 1` is nonempty even if both endpoints have `Position: 0`.

To check a single measurement `x`, add the closed interval `[x, x]` in the
same unit and intersect again. A nonempty result with no error admits that
measurement, subject to the same comparison rules. The result is not a
canonical quantity writing.
