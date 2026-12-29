[ORIGIN Fieldbook](index.md) / Evidence · 08 of 12

# Same exercises, different winner

**Can the same six exercises favor different plans in two windows?** Yes. In this constructed example, Plan B leads by 0.25 under the original instructions and Plan A leads by 0.25 under the revised instructions. Both windows have all six pairs. The reversal describes the scores; it does not show that changing the instructions caused it.

| Window | Pairs | A mean | B mean | A − B | Supplied interval for A − B |
| --- | ---: | ---: | ---: | ---: | ---: |
| Original instructions | 6/6 | 0.25 | 0.50 | −0.25 | [−0.375, −0.125] |
| Revised instructions | 6/6 | 0.75 | 0.50 | +0.25 | [+0.125, +0.375] |

![Two intervals lie on opposite sides of zero: Plan B leads in the original window, and Plan A leads in the revised window. Both have six paired exercises.](art/windows-plate.svg)

Remove the sixth pair from the revised window and the remaining pairs still give A a lead of 0.25. But the rule requires all six planned pairs in **each** window. The result becomes `not-comparable`, not a tie. Recompute the observed means after a removal; don't carry over the old interval.

## Try it with your records

Before looking at the scores, record the dates, expected unit IDs, and a common scoring rule. Use the same planned IDs in both windows. Within each window, pair A and B by ID and compute both means on that intersection alone. Use `null` for both means if nothing pairs. Don't shrink the planned count to the observed count or assume that more opportunities automatically make a score comparable.

Save the summaries as UTF-8 JSON using the [field definitions and example](../guide/libraries/bounded-experiments.md#compare-paired-scores-before-and-after-a-known-change). From the source root, with Node.js 20 or newer:

```sh
node analysis/sequence-rules/compare-windows.mjs my-windows.json
```

The command checks declared counts and compares the supplied means. It cannot verify the dates, the underlying unit IDs, or an interval you supplied. It is neither a significance test nor evidence of causation.

---

[← Same history, different evidence](recall.md) · [How close is close enough? →](limits.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
