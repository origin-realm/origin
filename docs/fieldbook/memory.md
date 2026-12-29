[ORIGIN Fieldbook](index.md) / Decisions · 06 of 12

# When does a remembered failure matter?

Can a remembered failure change this rule’s outcome, and when? In this archived comparison, the responsive priority selector meets the deadline; the responsive recency selector does not. At decision 5 they choose different actions while both have zero reserve. Their plotted reserves are still tied at two at decision 12, then first separate at decision 13 (three versus one). At the decision-15 deadline, priority reaches five while recency and both memory-ignored controls end at zero. This is one authored rule, not a general advantage of priority memory.

![Reserve by decision: priority reaches five at the deadline; recency and both memory-ignored controls end at zero.](art/memory-plate.svg)

The archive contains two different evidence groups:

| Responsive-selector trajectories | Reserve at decision 15 | Key difference |
|---|---:|---|
| Priority | 5 units | Retained a stalled collection attempt and cleared at decision 5. |
| Recency | 0 units | Retained an inspection cue but rested at decision 5. |
| Each memory-ignored control | 0 units | Different stored experiences, identical actions and states. |

| Earlier profile | Baseline | Adaptive | Adaptive minus baseline |
|---|---:|---:|---:|
| Current | 21 | 25 | +4 reserve-unit moments |
| Shifted | 32 | 32 | 0 |
| Clustered | 30 | 30 | 0 |
| Sparse | 15 | 14 | −1 |

Download the [offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip), extract it, and find `memory-trajectories.csv` and `memory-development.csv` in `ORIGIN-site/results/`. The first records reserve units by decision; the second totals reserve-unit moments over decisions 0–15. These website-derived values are not underlying episode logs. The source is a 9 September 2026 website reading edition of an internally reviewed technical draft; the page does not replay or independently reproduce its apparatus. Both selectors were capped at two complete prior experiences and 8,192 UTF-8 bytes. The results are not evidence of model learning, survival, or a population effect.

For a new ordered encounter history, use `memory.Recall(history, current)` in your Go module and preserve channel definitions, labeled outcomes, and the input ledger. It needs no network or model and produces evidence from the history you supply—not a rerun of this archive. See [Bring an ordered encounter history](../guide/libraries/recall-and-policy.md#bring-an-ordered-encounter-history) and [the native recall implementation](../../nous/memory/recall.go).

---

[← Same script, different bodies](basalt.md) · [Same history, different evidence →](recall.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
