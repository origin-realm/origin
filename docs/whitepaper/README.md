# What Survives a Handoff?

**ORIGIN technical white paper · v0.8.0**

*Which parts of a result can another investigator check, challenge and carry forward?*

## Abstract

A colleague sends you a simulation that replays correctly. You asked for the parent history's initial state. The export includes its next sixteen steps as well. Another colleague sends you a temperature comparison without a single input grid. You can still determine exactly how far the weights can move before the ranking can reverse.

These are two failures of the same shortcut: judging a handoff by whether the original result comes back. We examine the first case in ORIGIN's history reader and test the second by calculating a new result from a published record. On 36 latitude bands, January 2020 stays closer than January 2021 to the January 2022 reference when **any one band is removed**. Yet a joint change of weights can reverse that order. With all 36 bands retained, the smallest ratio between the largest and smallest positive area multipliers that permits a tie is approximately **4.583013**. A reversal requires a ratio above that exact tie point.

The first result comes from a controlled comparison on one Windows machine using a prerelease build. The second is an exact calculation on rounded inputs, not a claim about forecast skill. Both turn on a question the recipient can ask before accepting a result: **What could change without changing the evidence I checked?**

## 1. The missing question

A history has a *head*: its last committed step. Write `main@16` for the history named `main` with head 16. A branch can depend on an earlier part of that history without depending on everything that happened later.

Consider a branch called `learner`. It starts from the initial state of `main`, at step zero, then takes seven steps of its own. You agreed to receive that branch and the part of its parent needed to reconstruct it. Two exports arrive for inspection.

![Export A stops the parent at zero. B extends it to sixteen. Both contain the same learner through step seven.](figures/boundary.svg)

**Figure 1. A cut through two histories.** A cut specifies where each history in the transfer ends. The branch needs the same parent prefix in both exports. Only A stops there.

| Check against the agreement | Export A | Export B |
| --- | --- | --- |
| Replay the learner and compare its head and digest | Match | Match |
| Inspect the current parent head | 0 | 16 |
| Match the receipt issued for A | Match | Reject |

A *digest* is a compact identifier computed from a record. A *receipt* here binds several such records to one ordered selection. The table reports what we observed for two valid exports from the same source. B is a legitimate export **under a different agreement**.

This gives a simple test for the adequacy of a check. Let `V` be everything the check observes and `Q` the question you want it to decide. Find two admissible inputs with the same `V` but different answers to `Q`. No decision based on `V` alone can be right for both. Here, observing the learner is enough to check that branch. It cannot tell you whether the parent stopped at the agreed boundary.

The same test works in the other direction. If you can express the answer entirely in terms of what was saved, you have a constructive reason to believe the record is enough for that question. Section 4 does this for a calculation the original temperature comparison did not report.

## 2. Two ways to send too much

ORIGIN is a local system for running and inspecting worlds: programs that specify observations, possible actions and consequences. In the built-in Catchment world, a resident decides whether to collect water or rest. A recorded lesson can affect that choice.

The [comparison script](../../scripts/check-backend.py) sets up three histories. The control, `main`, runs to step 16. A second history, `donor`, branches from step zero and uses a baseline policy. A third, `learner`, branches from the same point and uses the control's adaptive policy with a lesson derived from the donor's verified collection attempts. **The donor supplies evidence. The parent supplies ancestry.** These are different relationships.

This is a restricted form of borrowing. The donor must complete 16 default steps, with at most one ordinary change at step zero. The learner's fork records a source digest and enough information to reproduce the donor's run. The reader reconstructs it, checks the digest and derives a lesson from collection outcomes and features of earlier observations. See `EncodeLessonChange` and `derive` in `cmd/origin-world/packs/catchment/lesson.go`.

The adaptive rule uses those features to decide whether to avoid a collection attempt. It does not require a byte-for-byte match with a donor observation.

The script requires the first six action records to match between control and learner. At step seven it checks the observation *before* the action, not just what the world reports afterwards.

| History | Observation at step 7 | Choice | Response |
| --- | --- | --- | --- |
| Control | Same | Collect | Denied |
| Learner | Same | Rest | Granted |

A comparison of history records can find a difference at step zero, where the lesson enters. A comparison of actions finds the change at seven. Neither observation is evidence of a longer life, a better policy in general or a trained model.

![The sender exports the learner and a parent prefix, not the donor journal. The recipient checks a separate reference before advancing a copy.](figures/protocol.svg)

**Figure 2. What the recipient gets.** The learner carries enough information to recover the [lesson](../../worldpack/catchment/lesson.go). Omitting the donor directory does not erase its contribution. The export contains records, not the executable that interprets them.

### The physical boundary and the agreed boundary

Suppose a reader sees a manifest promising `main@0`. It reads a longer parent, extracts the required prefix, rebuilds the manifest from that prefix and compares the two. Every field could match. The reader has answered the wrong question: *Could I extract the agreed export?* instead of *Is this the agreed export?*

The [native bundle reader](../../cmd/origin-world/entry/world_bundle.go) makes two distinct comparisons. In outline:

1. Read the canonical manifest and check the directory layout. Reconstruct the named histories and their ordered ancestry under the installed rules.
2. Compare the reconstructed entries with the manifest. Also compare each selected cut with the physical committed boundary of its supplied record. Recheck the inputs and layout.
3. On issue, require the intended world, ordered names, heads and scopes. Check the returned history digests against the run you meant to send. On receipt, compare the computed manifest digest with a reference obtained independently.

Step 2 catches a long parent under a stale short manifest. Step 3 catches **a correct long manifest for the wrong agreement**, as in Figure 1. The short selection is not a privacy filter: the sender still has to inspect what the chosen records disclose. A refusal after delivery cannot take back a disclosure.

The receipt digest covers a canonical manifest: version, world and each history's name, role, scope, head and digest. It is neither a signature nor a checksum of every file. For example, the layout constrains the presence of `READ-ME.txt`, but the receipt does not bind its prose. If those bytes matter, check a separate file inventory. A reference obtained only from the received copy gives no independent evidence of the sender's intent.

### How to repeat the two-export test

Use the [source build instructions](../../README.md) and the [Catchment walkthrough](../../docs/start/README.md) on Windows or Linux. Keep the same trusted revision on both sides. Run the comparison script in a fresh workspace. It checks that a copy can advance to 16 while the original paths are unavailable, then compares snapshots of the source and export. That is a relocation test on one machine, not an independent reproduction on another.

Use the script's `handoff.path` as A. It stops at seven; `recipient.digest` identifies the **later** copy. To make B locally, keep the source idle and repeat the script's `carry` selection against its `source` directory, adding `--parent-head main`. In Bash, `bin` is the absolute executable path and `trial` the absolute directory passed to the script as `--work`. Choose a new output path.

```bash
"$bin" --json carry --root "$trial/source" --world catchment \
  --history learner --references-only --allow-parent main \
  --parent-head main --out "$trial/long"
```

Use the bundle path in the returned row, not its enclosing directory. Read both learners and both parents with `show` at their current heads, without `--at`. Check that B can receive its own receipt for the explicit selection `catchment/learner:7:full-head/main:16:full-head`. A malformed B is not the control.

Finally, [issue a receipt for A](../../docs/start/README.md#check-a-whole-bundle-with-one-reference) with `--receipt-for 'catchment/learner:7/main:0'`. Keep both independently checked receipt digests. Run `open --bundle` with `--expect-receipt` for each pairing:

| Export opened | Reference | Observed result |
| --- | --- | --- |
| A | A | Exit 0, `world-bundle-receipt-matched` |
| B | B | Exit 0, `world-bundle-receipt-matched` |
| B | A | Exit 1, `invalid`: `Verified bundle does not match the expected receipt.` |

Acceptance of B against A's reference would contradict the claim. A reader that rejected *every* full parent would fail the second positive control. A missing file or an unreadable bundle would not count as the observed refusal either. The comparison script alone does **not** perform this two-bundle test.

### What we ran

We ran the script and the additional checks on one Windows x86-64 machine. The script reported the two decisions above, a detached learner at 16 and no change to the source or export A. All four current-head reads verified. The two learner views were equal as complete JSON objects, not merely equal in their final choice. Their shared history digest began with `c9180c3b19f3`. The bundle receipts differed: A began with `6b3653da310b`, B with `bbeab1afe411`.

These prefixes identify observations, not values to use for verification. The following SHA-256 identifiers specify the tested executable and script. Join the two lines under each label.

```text
Prerelease Windows CLI
1d6f321eabbe542db8a70eca14b4f187
9ca5c81c83f97f616f77c84e2be70949

scripts/check-backend.py
a1cb03ddffdd67821508637bf3a0daea
8d75463a141b77cfb1869904a69a1d7c
```

This run tests the identified build, not a later binary or a transfer between machines. We did not run the stale-manifest variant. Its expected rejection in step 2 above follows from reading the implementation.

## 3. A result without its grids

Now turn the problem around. The handoff is smaller than the original experiment. Can a recipient make a new calculation from it?

The [archived comparison](../../cmd/temperature-history/real-case/README.md) uses monthly ensemble means of 2 m air temperature from the US National Oceanic and Atmospheric Administration's [Conventional Observation Reanalysis](https://www.cpc.ncep.noaa.gov/products/CORe/index.html) (CORe). Which January, 2020 or 2021, more closely resembles January 2022? The score is mean absolute error (MAE). Lower is closer.

The comparison remaps each field onto a 36 by 72 grid of five-degree cells before taking absolute differences. Temperatures are rounded to millikelvin and cell areas to square metres. The two recorded histories use the same measurements. One scores each square metre equally; the other gives each latitude band equal weight after averaging within it.

| Recorded weighting | A: January 2020 | B: January 2021 | B minus A |
| --- | ---: | ---: | ---: |
| By area | 0.971687 K | 1.224364 K | +0.252677 K |
| Equal bands | 1.212639 K | 1.493188 K | +0.280549 K |

The two rules agree. But they sample just two choices out of infinitely many. A natural follow-up is to ask how strongly someone would have to favor particular regions to change the answer.

The [saved record](../../cmd/temperature-history/real-case/case.json) contains no table of the 2,592 temperatures in each field. For each band `i` it does contain three integers:

- `T[i]`: total area, in square metres.
- `A[i]` and `B[i]`: sums of cell area times absolute temperature error for each candidate, in millikelvin square metres.

A band multiplier `c[i]` changes the importance of every square metre in band `i` by the same factor for both candidates. Define `d[i] = B[i] − A[i]`. Sum over the bands (Σ) to get the difference in MAE, in kelvin:

```text
U = Σ c[i] × d[i]
W = Σ c[i] × T[i]
D(c) = U / (1000 × W)
```

A positive difference favors 2020. Both sums change when the weights change. Keeping the original denominator would preserve the sign for positive total weight but give the wrong size of the effect.

This equation is a constructive answer to the handoff question. Every term is available. It also marks the limit. Swapping two equal-area cells within a band preserves all three totals but can change the answer for a particular longitude. File fingerprints can check source files obtained separately; they do not supply the missing cell values. A coastal comparison, a new remapping or a different loss function can require going back to the grids.

## 4. When does the ranking reverse?

### Remove one band

Starting from area weighting, set one multiplier to zero, leave the other 35 at one and divide by the remaining area. Repeat for every band. The **smallest** advantage for 2020 is **0.212510 K**, after removing 60°–65° N. The **largest** is **0.273700 K**, after removing 5° S to the equator. No single omission reverses the ranking.

These are 36 deliberate exclusions from a complete record. A missing band in a file is an input error, not permission to omit it. Nor are neighboring bands independent statistical replicates.

### Change all weights together

Restrict the ratio of the largest to the smallest multiplier to at most `r`, where `r ≥ 1`. All multipliers are now strictly positive. Rescaling them all leaves the score unchanged, so we can work with `1 ≤ c[i] ≤ r`. The bound applies to multipliers, not the unequal areas themselves.

Split the signed totals into two sums. Let `P` be the sum of positive differences and `N` the magnitude of the sum of negative differences.

| Quantity | Bands | Total in mK·m² |
| --- | ---: | ---: |
| P: 2020 closer | 22 | 164851973525795848 |
| N: 2021 closer | 14 | 35970220801239456 |

**Claim.** January 2020 is strictly closer for every allowed weighting if and only if `P − rN > 0`.

**Proof.** The denominator is positive. Each positive term contributes least at multiplier one. Each negative term contributes least at multiplier `r`. These choices are allowed simultaneously, so the minimum numerator is exactly `P − rN`. At zero there is a tie; below zero those same choices reverse the order.

The first possible tie occurs at the exact ratio `P/N = 20606496690724481/4496277600154932`, approximately **4.583013**. Use the fraction, not the displayed decimal, to decide a near tie. For a rational bound `r = u/v` with positive denominator, compare the integers `vP` and `uN`.

![The margin falls from positive to negative as the multiplier on fourteen bands rises. At four it is positive; at five it is negative.](figures/sensitivity.svg)

**Figure 3. One way to reverse the ranking.** Increase only the weights of the 14 bands in which 2021 is closer. Their combined area is 187513248047688 m² out of 510065880973056 m². At four times their area weights, 2020 leads by 0.019552 K. At five times, 2021 leads by 0.011903 K.

The multiplier was chosen **after** inspecting the differences, to test sensitivity. It is a counterexample to universal agreement, not a proposed climate metric. Equal-band weighting, for instance, can give high weight to bands favoring either candidate. Crossing the bound makes a reversal possible, not inevitable.

### Why the curve is not a lower envelope

At four times the weight, there is a subtler way to narrow the gap. Also increase the weight on **35°–40° N**, a band in which **2020 wins**. Its local advantage is only 0.000875 K. Adding more of a small positive advantage pulls a larger positive average down. The gap drops from 0.019552 K to **0.018673 K**.

The general problem of optimizing a ratio of linear functions is classical; see [Charnes and Cooper (1962)](https://doi.org/10.1002/nav.3800090303). Here each multiplier has an independent interval, so a direct argument suffices.

To find the exact minimum, ask whether some weighting gives `D(c) ≤ z`. Subtract `1000 × z × T[i]` from each `d[i]` and apply the same minimum-numerator argument. A weighting reaches or beats the target exactly when that minimum is zero or negative. To minimize the adjusted sum, give the larger multiplier to bands whose local differences fall below `z`.

Sort by `d[i] / T[i]` from low to high and try multiplying each possible initial segment by `r`, including the empty segment. At the minimum possible score difference, the adjusted sum is zero, so one of these 37 choices attains the minimum. Tied terms can be placed on either side. At four, the minimizing segment has 15 bands.

The distinction matters: finding the first possible change of **sign** requires only two sums. Finding the most extreme **normalized difference** requires more information. Saving only `P` and `N` would have made this second result inaccessible.

### Two changes that are harmless separately

Neither dropping one band nor varying all the positive multipliers by a factor of up to four can reverse the original ranking on its own. Together they can. Remove 60°–65° N, then multiply the weights of the 14 bands favoring 2021 by four. The difference is now **−0.001600 K**. The numerator in mK·m² is `P − d[removed] − 4N`, with `d[removed] = 22670823925485647`. The denominator must also lose the removed area.

There are exactly three single-band exclusions that permit a reversal at four: 55°–60° N, 60°–65° N and 65°–70° N. To check, remove each band in turn from its sign group and compare the remaining positive sum to four times the remaining negative magnitude. These are alternative exclusions, not a proposal to discard a latitude range.

## 5. Reproduce the calculation

Start at the root of the [source distribution](../../README.md), beside `go.mod`. The data file is `cmd/temperature-history/real-case/case.json`. No network connection, Go build or raw weather data is needed for this part.

For the two recorded scores, run `python -B cmd/temperature-history/real-case/check.py` with Python 3. The [offline checker](../../cmd/temperature-history/real-case/check.py) recalculates the scores and checks the saved history files. Native history replay is a separate option in the [case instructions](../../cmd/temperature-history/real-case/README.md).

For the **new** tests, save the following as `sensitivity.py` outside the source tree and run `python -B /path/to/sensitivity.py` from the same root, substituting the script's path. Use `python3` if that is your Python 3 command. The script uses only the standard library. It is specific to this complete record, where both signs occur.

```python
from json import loads
from fractions import Fraction
from pathlib import Path

path = Path("cmd/temperature-history/real-case/case.json")
bands = loads(path.read_text(encoding="utf-8"))["evidence"]["bands"]
edges = range(-90000, 90001, 5000)
bounds = [(b["south_millideg"], b["north_millideg"]) for b in bands]
if bounds != list(zip(edges, edges[1:])):
    raise ValueError("Expected 36 contiguous 5-degree latitude bands")
fields = ("area_m2", "a_absolute_error_mk_m2", "b_absolute_error_mk_m2")
rows = []
for (south, _), band in zip(bounds, bands):
    raw = [band[key] for key in fields]
    if not all(isinstance(v, str) and v.isdecimal() for v in raw):
        raise ValueError("Expected decimal integer strings")
    area, a, b = map(int, raw)
    if area <= 0:
        raise ValueError("Expected positive band area")
    rows.append((south // 1000, area, b - a))
p = sum(d for _, _, d in rows if d > 0)
n = sum(-d for _, _, d in rows if d < 0)
ratio = Fraction(p, n)
print(f"P={p}, N={n} mK m^2; P/N={ratio} ({float(ratio):.9f})")
area = sum(a for _, a, _ in rows)
for r in (4, 5):
    weighted_area = area + (r - 1) * sum(a for _, a, d in rows if d < 0)
    value = Fraction(p - r * n, 1000 * weighted_area)
    print(f"r={r}: {float(value):+.6f} K")
cuts = [(Fraction(p - n - d, 1000 * (area - a)), s) for s, a, d in rows]
for label, (value, s) in (("min", min(cuts)), ("max", max(cuts))):
    print(f"{label}: {float(value):+.9f} K; omitted {s} to {s + 5} deg")
```

The two weighted cases must have opposite signs. The omitted bands are identified by their southern and northern edges in degrees, with negative values south of the equator.

Append the next block to the same file to find the smallest normalized difference and the exclusions that permit a reversal at four. Moving from one to four times a band's original weight adds **three** more copies of its signed total and area. That lets us check all 37 prefixes in a single pass after sorting.

```python
# Run after the preceding block; reuse Fraction, rows, p, n and area.
ordered = sorted(rows, key=lambda row: Fraction(row[2], row[1]))
num, den = p - n, area
prefixes = [(Fraction(num, 1000 * den), 0, None)]
for count, (south, band_area, d) in enumerate(ordered, 1):
    num += 3 * d
    den += 3 * band_area
    prefixes.append((Fraction(num, 1000 * den), count, south))
value, count, south = min(prefixes)
last = "none" if south is None else f"{south} to {south + 5} deg"
print(f"r=4 best prefix: {float(value):+.9f} K; {count} bands")
print(f"Last added band: {last}")

num = p - 4 * n
den = area + 3 * sum(a for _, a, d in rows if d < 0)
print("Negative r=4 differences after one omission:")
for south, band_area, d in rows:
    w = 4 if d < 0 else 1
    value = Fraction(num - w * d, 1000 * (den - w * band_area))
    if value < 0:
        bounds = f"{south} to {south + 5} deg"
        print(f"Without {bounds}: {float(value):+.6f} K")
```

### What the precision means

The arithmetic uses integers and rational numbers until display. Six decimal places identify a calculation, not the accuracy of a temperature measurement. The threshold belongs to the retained values. The comparison cannot reconstruct the unrounded fields or verify the conversion from the original files without other evidence.

One effect can be bounded separately. Hold the areas, the remapping and the chosen multipliers fixed. If each remapped temperature moved by at most half a millikelvin under rounding, a single absolute error could change by at most one millikelvin. A difference of two such errors could change by at most two. A weighted average with nonnegative weights and positive total weight obeys the same bound.

The signs at four and five in Figure 3 survive that particular perturbation. The 0.001600 K reversal after also dropping a band is too small for this bound to settle its sign before rounding. This argument does not bound errors from remapping, changes to the chosen bands or uncertainty in the reanalysis itself.

The reference month is another reanalysis field, not independent ground truth. Neither the original ranking nor this sensitivity analysis establishes forecast skill or a ranking in other months.

## 6. What existing tools already solve

A separately trusted inventory would also distinguish the two exports in Figure 1. No new checksum scheme is needed. The engineering question is which statements a recipient can test **in addition** to byte identity.

- **File transfer.** The [BagIt specification, RFC 8493](https://www.rfc-editor.org/rfc/rfc8493.html), defines completeness and checksum validation for packaged files without interpreting their subject matter. An inventory covering all relevant bytes would be preferable if the exact text of the accompanying instructions mattered. It would not, on its own, explain which part of a parent history a branch needs.
- **History transfer.** [Git bundles](https://git-scm.com/docs/git-bundle) can carry histories with or without prerequisite commits. Git can check that the receiving repository has those prerequisites. This is a close analogue of testing availability. The question in Figure 1 runs in the opposite direction: did an otherwise usable transfer include more of the parent than agreed?
- **Execution and provenance.** [ReproZip](https://www.usenix.org/conference/tapp13/technical-sessions/presentation/chirigati) traces dependencies to package an execution environment. [Workflow Run RO-Crate](https://doi.org/10.1371/journal.pone.0309210) describes executions and their inputs and outputs at several levels of detail, with tools for inspection and re-execution. The native export here is narrower. It assumes a compatible, trusted implementation and checks a particular sequence of world transitions. It is not an environment archive or a general workflow interchange format.

These mechanisms can be combined. A detailed account of how an experiment ran still leaves a design decision: at what resolution should its measurements survive?

## 7. A rule for the next handoff

Before sending a result, name one thing the recipient must **not** receive and one question the recipient should be able to answer **without** you. Test each separately.

For Catchment, try adding a valid parent suffix. If the check still accepts it, the check does not enforce the proposed limit. For the temperature comparison, try taking away the grids. With all 36 bands retained, the next investigator can still find the exact ratio at which a tie first becomes possible. Take away the per-band totals as well, leaving only the two published scores, and the argument no longer works.

What made the second result possible was a choice made before anyone asked for it: the record kept the sums **before** they were combined into a verdict.

## Attribution and terms

ORIGIN · *What Survives a Handoff?* · Technical white paper for v0.8.0.

Copyright (c) 2026 dwgx. All rights reserved. You may read this paper. Other uses of the original text, illustrations and code examples, including research, copying, modification and redistribution, require prior written permission from dwgx. See [Rights and permissions](../../LICENSE). [Third-party terms and earlier grants](../../NOTICE.md), applicable law and hosting-platform rights remain unaffected.

The temperature comparison uses [NOAA Climate Prediction Center CORe data](https://www.cpc.ncep.noaa.gov/products/CORe/index.html); the band sensitivity analysis and figures are original to this paper.
