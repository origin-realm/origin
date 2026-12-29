# Numerical reference workflows

Use these public Python entry points from `seshat/nearest`. The tools do
not require the historical vector files.

| What you have | What to use |
| --- | --- |
| A layered block and its externally recorded receipt pin | [Compare an outside result stream](REFERENCE_COMPARE.md) with Python's standard library. |
| No starting inputs | [Generate a small layered block](REFERENCE_LAYERS.md) with gmpy2 and MPFR, then compare outside results without them. |
| Your own inputs and another implementation's outputs | [Generate and pin answers for your inputs](PROVIDED_REFERENCE.md), then compare the three files. |

These workflows compare result words on a specified set of inputs. They
neither run another implementation on your behalf nor prove who
produced a result file. They do not check IEEE exception flags or
establish correct rounding for every input.

## How this relates to package checks

The constructed package checks cover 244 independent input rows and
252 output words across 18 operations, plus a separate 20-row `log1p`
check. These finite fixtures do not reproduce the distribution of a
historical corpus. An optional internal provided-answer test, where
available, checks the ORIGIN implementation itself; it is not a way to
execute another implementation.

Private release verification is separate. It still requires an
authorized copy of the original corpus with both original manifests,
all 18 ordered operations, 100,000 rows per operation, and exact word
agreement. Regeneration is not a substitute for checking the original
compressed files. None of the public workflows changes these checks
or satisfies the private gate.

The constructed inputs were generated without historical vector files
or Go-derived answers. See [the reference oracle](REFERENCE_ORACLE.md),
[deep midpoint examples](DEEP_MIDPOINTS.md), and
[the integer-only log1p generator](LOG1P_MIDPOINTS.md) for the methods.

