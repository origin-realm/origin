[ORIGIN Fieldbook](index.md) / Decisions · 05 of 12

# Where cold ends the route

When a world refuses an action, does the script get another turn? At Basalt Cove, the same fixed script ran under two sets of bodily constraints. In both runs, the first crossing was allowed and the second was refused. Neither run ended there. The first different verdict came with the entry attempt at moment 2.

![Teal water curling between layered basalt cliffs in a copperplate-style illustration](art/basalt-plate.svg)

*An imagined view of the cove, not a map of either run.*

| Checkpoint | Tier 4 | Tier 7 |
| --- | --- | --- |
| Moment 2: entry | Refused. Cold incapacitation ends the run with no export. | Allowed. The script continues. |
| Moment 6: return | No record: the run ended at moment 2. | The run ends with the artifact returned for export. |
| Deeds verified on replay | 22 of 22 | 38 of 38 |

These checkpoints summarize the earlier public witness dated September 8, 2026, from revision `690be176`. Both runs matched their own pinned history and final state. Replay counts ledger deeds, not trial successes. This page neither provides the original run records nor reports a v0.8.0 rerun. No model chose the actions, and the two tiers do not establish a numerical cold threshold.

## Check a fresh result

From matching source, follow [Closure probe: check Basalt Cove](../guide/tools/standalone.md#closure-probe-check-basalt-cove). Run `go run ./cmd/closure-probe` for tier 7 and add `-tier4` for tier 4. Check each exit status before comparing `terminal`, `ledger`, `replay`, and `envelope`. An expected refusal to export is not a failed probe. Keep what your source reports separate from the archive above.

---

[← One Sun, two estimates](sun.md) · [When does remembering a failure matter? →](memory.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
