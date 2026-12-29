[ORIGIN Fieldbook](index.md) / Decisions · 07 of 12

# Same history, different evidence

A valve jammed once and ran freely another time under the same recorded conditions. Ask about those conditions and both outcomes appear. Change one bit in the question and the exact conflict disappears, even though neither observation has been removed.

![A four-entry ledger highlights the jam and later harmless run at 01 / 11. Changing the first bit leaves no exact pair.](art/recall-plate.svg)

## Read the question and the ledger separately

In this imagined log, each frame records whether the filter alarm is on and whether pressure is above a threshold. The older frame comes first. All four entries use **01 / 11**: harmless, harmful, harmless, then unwitnessed.

| Window asked about | Exact conflict | Recent witnesses | Conflict elsewhere |
| --- | --- | --- | --- |
| 01 / 11 | 2, 3 | 2, 3 | None |
| 11 / 11 | None | 2, 3 | None |

The exact view keeps the latest witness of each opposing outcome, so entry 3 takes the place of entry 1. Entry 4 still counts toward the 256-encounter limit, but an unwitnessed outcome is not a harmless one. Without an exact pair, the elsewhere view has no pattern to match.

## Check it yourself

Use the [ordered encounter history guide](../guide/libraries/recall-and-policy.md#bring-an-ordered-encounter-history) to supply the four encounters to the Go helper. Encode the two frames as Boolean rows and entry 4 as a nil outcome. Change only the query. The numbers above identify input rows; the native result returns observations, not row numbers.

Then add two encounters at **01 / 10**, harmful followed by harmless. Ask about **01 / 11** again: recent witnesses move to 5 and 6, the exact pair stays at 2 and 3, and the matching pair appears elsewhere. Reverse the additions and the elsewhere pair drops out.

These are expected evidence selections from a synthetic log, not measured valve performance. An empty conflict is not evidence of safety, and no pair establishes what caused the jam.

---

[← When does remembering a failure matter?](memory.md) · [Same exercises, different winner →](windows.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
