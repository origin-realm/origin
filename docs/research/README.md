# Research notes: what would make a check fail?

Choose the comparison by what you have. With four aligned gridded exports, [record your own temperature comparison](../../cmd/temperature-history/README.md#run-on-your-own-csvs) and change only the weighting. With the [local source](../../README.md) and Go, run the [fixed-law tide experiment](#run-the-ordinary-fixed-law-experiment) to see how a policy responds to a refusal, [step through a counter program](#counter-machines-did-the-program-stop-or-did-we-stop-watching) to separate a halt from a run limit, or [check a saved solar evolution](#solar-evolution-can-a-consistent-star-still-be-wrong) for reproducibility before judging the physics.

Keep separate what you rerun, what an earlier study measured, and what a paper supplies as a reference. Replaying a history checks that record; it neither recreates a different experiment nor validates the assumptions behind the recorded one. The papers and standards below are references, not runtime dependencies. For Earth and solar results, [choose the model check that matches your claim](../guide/worlds/model-boundaries.md#ask-what-the-run-actually-checks): replay, conservation, convergence and agreement with a reference field answer different questions.

## Memory: what if the rule reverses?

[*A Survey on Concept Drift Adaptation*](https://doi.org/10.1145/2523813) describes changes in the relation between inputs and outcomes. It motivates the question; it is not an implementation specification here. When a mature, decisive prediction is contradicted by an observed outcome, the learner can call [`Succeed`](../../nous/memory/epoch.go) to seal the old predictor and start an empty one. The comparison learner keeps updating without succession.

The recorded design tests whether starting over helps after a reversal without causing resets under a steady rule. For a new stream, fix the encounter sequence and seed in each paired comparison, allow both learners the same rules for observing outcomes, and score the steady stream separately from the reversal.

| Synthetic sequence | Acceptance threshold |
| --- | --- |
| 80 encounters, then 160 with the rule inverted; both learners receive the same sequence | With succession, at least 12 of 16 seeds must reach balanced accuracy ≥ 0.75 and at least 12 must actually switch. Without succession, at most 4 seeds may reach that accuracy. |
| 80 encounters, then 600 with the rule unchanged | No switches during the last 600 encounters in any of the 16 runs. |

These are acceptance thresholds, not measured rates. Balanced accuracy averages the two class-specific hit rates. The evaluator knows the outcome of every encounter, even when a learner declines it. The learner sees an outcome only for an encounter it accepts; do not feed it the evaluator's labels. If the control recovers too often, the comparison does not establish a benefit from resetting on these inputs. A reset in the scored steady window fails the stability check. A pass does not establish that every change is detectable or tell you how often succession helps on other streams.

Use [Learning from a recorded stream](memory-streams.md) to compare Adaptive and Interaction on your own labeled and unlabeled records. Both learners see the same observations: update between predictions or freeze the learners for a holdout. Neither mode tells you what a different policy would have observed.

## Adaptive memory: which changes can the policy detect?

Compare policies at the same tide and under the same crossing rule first. In [Genesis Ignite](../../cmd/genesis-ignite/README.md#optional-memory-version-3), the world decides whether Walker can cross at the observed depth. The `rules` control always attempts to cross. A memory policy can wait; that advances time but returns no crossing outcome. Version 3 tracks conflicts in observed outcomes. A granted check can confirm a new memory epoch; a refused check costs an attempt without resetting the memory. An opening that neither the observation nor a settled attempt reveals may remain undetected.

### Run the ordinary fixed-law experiment

From the checkout root, copy one block. It creates three fresh directories outside the source tree, uses one per policy, and stops if setup or a run fails. Ignite requires ordinary directories, not symlinks or junctions.

**Bash (Linux)**

~~~bash
out=$(mktemp -d /tmp/origin-ignite.XXXXXXXX) &&
  mkdir -- "$out/rules" "$out/v2" "$out/v3" &&
  go run ./cmd/genesis-ignite run -dir "$out/rules" -policy rules -hours 16 -interval 1ms -replay-every 16 &&
  go run ./cmd/genesis-ignite run -dir "$out/v2" -policy memory -hours 16 -interval 1ms -replay-every 16 &&
  go run ./cmd/genesis-ignite run -dir "$out/v3" -policy memory -memory-version 3 -hours 16 -interval 1ms -replay-every 16 &&
  go run ./cmd/genesis-ignite replay -dir "$out/v3" &&
  printf 'Histories: %s\n' "$out"
~~~

**PowerShell (Windows)**

~~~powershell
$out = Join-Path ([IO.Path]::GetTempPath()) ('origin-ignite-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $out -ErrorAction Stop
$rulesDir = Join-Path $out 'rules'
$v2Dir = Join-Path $out 'v2'
$v3Dir = Join-Path $out 'v3'
$null = New-Item -ItemType Directory -Path $rulesDir, $v2Dir, $v3Dir -ErrorAction Stop
go run ./cmd/genesis-ignite run -dir "$rulesDir" -policy rules -hours 16 -interval 1ms -replay-every 16
if ($LASTEXITCODE -ne 0) { throw 'Rules run failed' }
go run ./cmd/genesis-ignite run -dir "$v2Dir" -policy memory -hours 16 -interval 1ms -replay-every 16
if ($LASTEXITCODE -ne 0) { throw 'Memory v2 run failed' }
go run ./cmd/genesis-ignite run -dir "$v3Dir" -policy memory -memory-version 3 -hours 16 -interval 1ms -replay-every 16
if ($LASTEXITCODE -ne 0) { throw 'Memory v3 run failed' }
go run ./cmd/genesis-ignite replay -dir "$v3Dir"
if ($LASTEXITCODE -ne 0) { throw 'Memory v3 replay failed' }
"Histories: $out"
~~~

New memory runs default to v2. Resume without a version to keep the recorded one; an explicit version that disagrees with the ledger is refused. Compare `ignite-ledger.jsonl` across the three directories. At zero-based `moment:12`, the 13th hour, all three face 380 mm. The rules control tries and is refused; the memory policies wait after the earlier refusal at that depth. Inspect the earlier settled action if the policies diverge: a wait is not a second refusal or a new observation of the crossing rule.

Replay recomputes the recorded run. It neither changes the shipped law nor establishes compatibility with historical Ignite ledgers, which are outside this command's native `genesis-ignite/offline-v1` format.

### What happened when the crossing rule changed?

The CLI above keeps its rule fixed. The following **recorded results** concern seven separate, deliberately changed or unchanged environments, not seven options you can select on the CLI. In a preliminary run with a reversal at hour 90, v3 crossed on all 14 opportunities in `[306,330)` and all 210 in `[90,450)`. That initial comparison was with v1, not v2.

In the later study, seven environments were fixed before the v3 policy was supplied. A subsequent check repeated all seven with v3 but repeated v2 only for the brief closure. In that case both versions missed eight opportunities, and v3 incurred one extra refusal. The other v2 results in the table come from the original comparison.

A separate world adapter changed the crossing permission without telling Walker; the ordinary decision and settlement path ran against that rule. A **crossing opportunity** is an hour when the world would grant a crossing, whether or not Walker attempts one. **Crossed** counts actual granted crossings; **denials** count actual submitted crossings the world refused, not waits. Hour windows below are zero-based and exclude the upper endpoint.

| Scenario | Scored late window | Crossed / opportunities there, v2 → v3 | Crossed / opportunities after change, v2 → v3 | Actual denials after change, v2 → v3 |
| --- | --- | --- | --- | --- |
| Full reversal at hour 90, 12-hour tide | `[306,330)` | 0/14 → 14/14 | 0/210 → 210/210 | 5 → 8 |
| Early full reversal at hour 31, 12-hour tide | `[204,228)` | 0/14 → 14/14 | 0/116 → 109/116 | 5 → 11 |
| Late full reversal at hour 137, 17-hour tide | `[221,255)` | 0/18 → 18/18 | 0/62 → 58/62 | 4 → 9 |
| Silent relaxation at hour 115 | `[204,228)` | 10/24 → 10/24 | 46/113 → 46/113 | 0 → 0 |
| Full closure at hour 125, reopening at 129 | `[204,228)` | 8/10 → 8/10 | 32/40 → 32/40 | 3 → 4 |
| Unchanged 12-hour tide | `[204,228)` | 10/10 → 10/10 | 95/95 → 95/95 (whole run) | 7 → 7 (whole run) |
| Unchanged 17-hour tide | `[221,255)` | 16/16 → 16/16 | 120/120 → 120/120 (whole run) | 5 → 5 (whole run) |

All three full reversals eventually supplied a real refusal at a previously passable depth; the perfect late windows do not erase earlier misses or denials.

- **Silent relaxation:** At hour 115 the limit rises from 200 to 410 mm without changing the tide. The tide never exceeds 400 mm, so all 113 hours of `[115,228)` are crossing opportunities. Both versions cross 46 times, miss 67, and never retry a previously refused depth. No differing outcome reveals the opening.
- **Brief closure:** All crossing attempts would be refused during `[125,129)`; the original 200 mm rule returns at hour 129. The full window `[125,228)` contains 40 open hours, all after reopening. Both versions cross 32 times and miss eight. Version 3's one additional attempt was refused and did not start a new epoch.

Read the full post-change window alongside the late window, with the same opportunities for both policies. A late recovery can hide early misses or extra denials. The silent relaxation shows why even a genuine change can leave no usable evidence. These comparisons concern recovery from observed outcomes, not model learning or a general ability to infer that a rule changed.

## Branches: can the right states come from the wrong parent?

Yes. Imagine two arithmetic histories with identical public values. One explicitly adds zero; the other logs a different command that leaves the value unchanged. The [native parent check](../../worldpack/timeline/branch.go) must reject a substituted parent even though no plotted value changes. Conversely, a branch that changes a rate and restores it on a second fork at the same step can reproduce the original values without becoming the original history.

Try the [counter branch](../extend/README.md#branch-from-a-verified-parent). Retain the original digest before you branch. Compare public rate and accumulated total for the arithmetic; compare the parent record and history digest for the derivation. If the values agree but the parent check fails, the agreement does not repair the lineage. A step number is not a parent identity. [W3C PROV-DM §2.1.2](https://www.w3.org/TR/prov-dm/) gives vocabulary for derivation, not a format ORIGIN certifies.

## Counter machines: did the program stop, or did we stop watching?

[Illinois ECE 584, lecture 20, p. 12](https://publish.illinois.edu/ece584-spring2024/files/2024/04/Lecture-20.pdf#page=12) illustrates a finite program with unbounded counters. The [local machine](../../lab00/counter/machine.go) uses explicit jump destinations and starts at `A` with zeroed counters. Use those rules, not a textbook's syntax, to interpret these [one-step runs](../../lab00/counter/cmd/counter/main.go).

~~~sh
go run ./lab00/counter/cmd/counter run -steps 1 -time 1s '0+*'
go run ./lab00/counter/cmd/counter run -steps 1 -time 1s '0+A'
~~~

Both increment register 0 to 1. The first reaches `pc: "*"` with `stopped: true` and `reason: "halt"`. The second returns to `pc: "A"` with `stopped: false` and `reason: "steps"`. The second instruction itself tells us why that program returns to A forever; the bounded run says only that the step budget ran out. In a larger program, keep the exact program and original all-zero start fixed and check a certificate against them instead of treating a longer run as a verdict. Next, [generate and check a certificate for a larger machine](counter.md), including a case where a limited search gives no verdict but a supplied certificate proves nontermination.

## Binary64 arithmetic: which side of a midpoint?

[`Cbrt`](../../seshat/nearest/roots.go) uses integer comparisons to decide which binary64 cube root to return. Let `u = 2^-52`, the gap from 1 to the next binary64 number above it. For the midpoint between the candidate outputs 1 and `1 + u`:

~~~text
1 + u  <  (1 + u/2)^3  <  1 + 2u
~~~

The cube roots of inputs `1 + u` and `1 + 2u` therefore lie on opposite sides of the output midpoint and round to **1** and **1 + u**, respectively. A tolerance of one last-place unit could accept 1 for both. This hand-calculated example need not appear in the reference files.

If you have results from another implementation, [compare its output words against a supplied reference block](../../seshat/nearest/REFERENCE_COMPARE.md). You need the same ordered inputs and an independently retained receipt hash. The comparison reads result data; it does not run the outside implementation. Use the first mismatched input and result word to investigate a numerical discrepancy. If the files do not align or do not cover the full block, do not treat a matching prefix as agreement. Equality means matching binary64 words on those rows, not agreement within a tolerance. None of these checks proves correct rounding for every possible input.

## Earth: why is the average 3 K instead of 2 K?

Suppose only the larger of two cells warms, by 4 K. The cells have a 1:3 area ratio, so the [weighted result](../../world/earth/grid/bands.go) is `(1 × 0 + 3 × 4) / 4 = 3 K`, not the unweighted 2 K. With errors of −12 and +4 mK in the same cells, the weighted bias cancels to zero but the weighted mean absolute error is 6 mK. [Check the arithmetic with shuffled files](../soliii-sdk.md#check-the-arithmetic-with-shuffled-files). [CF Conventions §7.2](https://cfconventions.org/Data/cf-conventions/cf-conventions-1.13/cf-conventions.html) explains how geographic cell bounds determine area. These calculations take areas as input; they do not verify the input geography. Use bias for the direction of a signed difference and mean absolute error for its size without cancellation. To compare two fields against the same reference and test a change in weighting, [prepare aligned CSVs](../../cmd/temperature-history/README.md#prepare-four-aligned-csv-exports).

For a different question, compare the [dry core's thermal relaxation](../../world/earth/weather/dyn/thermo.go) with the [Held–Suarez benchmark](https://journals.ametsoc.org/view/journals/bams/75/10/1520-0477_1994_075_1825_apftio_2_0_co_2.xml). The benchmark asks about long-run circulation statistics. The [short `RunHS94` case](../../world/earth/weather/dyn/run.go) accepts at most ten 450-second steps. Compare like time windows when checking the short case. Agreement there cannot establish the benchmark's long-run statistics, much less forecast skill. See the [Earth reference](../reference/earth.md) for the inputs and scope of the package examples.

## Earth equation checks: which measurements need a second look?

**Use a component for the question it answers.** The [Earth reference](../reference/earth.md) shows how to calculate an area-weighted temperature difference and settle supplied fluxes between two cells. For the flux example, the result is a dry-mass total of 990,000,000 kg and a separate vapour total of 7,450,000 kg. That calculation is useful even when a different Earth process disagrees with its reference; it accounts for specified inputs, not predicted weather.

**Tie the comparison to a specific calculation.** In the [recorded findings](../reference/earth-equation-findings.md), the residual is model minus reference; its magnitude is judged against an absolute tolerance in the same unit. Before comparing a new result, match the fixture, named calculation, reference and unit. A numerical match can still lack independent evidence.

One recorded review of 19 Earth packages and 67 cases classified 220 measurements: **210 classified as `WITHIN LIMIT`, eight as `KNOWN RED` (outside tolerance) and two as `UNVERIFIED`**. The two unverified measurements, `bio_seed` and `land_soil_birth`, each agreed numerically with the reference. Another 82 historical external comparisons were not repeated and are outside the 220; they are not additional passes. Neither a successful archive replay nor an isolated calculation reproduces this review.

For example, `ray_toa_band` differed by +0.006 W/m² against a tolerance of 0.00100001 W/m². The separately named latitude-quadrature calculation was within tolerance; it neither replaces nor clears the original row. `sea_standard_freezing` differed by +119 mK against a 2 mK tolerance. Keep the failed comparison and the useful component result as separate facts. If a different calculation passes, report it under its own name instead of replacing the failed row.

## Solar evolution: can a consistent star still be wrong?

Yes. Doubling the radius and quadrupling the luminosity while holding the effective temperature fixed still satisfies the same surface relation. Use the [solar CLI](../../hosts/solar/cmd/sun/main.go) to distinguish archive verification, scale, and physical validity. Run it from the checkout root, like the other Go commands on this page.

Use a fresh absolute output path outside the checkout so the run does not resume a different ledger. Run the verification after the evolution succeeds:

- Bash: `out="$(mktemp -d)/sun"`
- PowerShell: `$out = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())`

~~~sh
go run ./hosts/solar/cmd/sun run -out "$out" -until 1 -json
go run ./hosts/solar/cmd/sun verify -out "$out"
~~~

1. **Verify the record.** Expect `step: 1` and two frames, including ignition. The second command should report `verified step=1 root=` followed by the same value as `origin_root` in the first command's JSON. Verification checks the saved ledger and exported solar profile. If it fails or the roots differ, do not use that pair as evidence of reproducibility. A verified history does not establish agreement with the sky.
2. **Check the scale.** Divide `frames[0].luminosity_W` by `3.828e26`; expect about **0.7213**. The denominator is the exact nominal solar luminosity in watts from [IAU 2015 Resolution B3, Table 1](https://doi.org/10.3847/0004-6256/152/2/41). The numerator comes from the model, not a measurement of the young Sun.
3. **Check the surface relation.** In each frame set `R = radius_m`, `T = effective_temperature_K`, and `L = luminosity_W`. With `σ ≈ 5.670374419e−8 W m⁻² K⁻⁴` ([NIST, 2022 CODATA](https://physics.nist.gov/cuu/pdf/wallet_2022.pdf)), calculate `abs(4πR²σT⁴/L − 1)`. Use `3e−9` as a reproduction threshold for this calculation, not as an observational error bar or evidence that the scale in step 2 is right.

**What would a physical comparison have to distinguish?** [`settle`](../../world/solar/star/diffusion.go) cites equations 1–5 of [Thoul, Bahcall & Loeb, *Element Diffusion in the Solar Interior* (1994)](https://orbi.uliege.be/handle/2268/78964). The paper treats multiple species. The local backward-Euler solver evolves hydrogen and a combined metal fraction with oxygen as its proxy, and obtains helium by difference. Total mass can be conserved even when individual metal abundances are wrong. The paper's accuracy estimate does not apply to this solver without further evidence.

The [SF-III data credits and transformations](../../world/solar/sf3/data/README.md) distinguish B23 structure and flux tables (model predictions) from the BiSON sound-speed inversion. Both this solver and B23 use the [SF-III reaction data](https://zenodo.org/records/13945119), so agreement in tabulated structure or flux is a comparison between models with shared inputs. For the inversion, match by radius, not row number; an unweighted RMS discrepancy is not a significance test. The one-step run performs neither comparison; the SF-III report makes them only at the end of the evolution. Preserve the attribution and terms in the data notes with downstream data copies.

### Why does the pep calculation differ from B23?

From the source root, compare four estimates on the same embedded B23 AAG21 profile. This command needs neither a prior run nor a ledger directory. Omit `-json` for labeled readings.

~~~sh
go run ./hosts/solar/cmd/sun pep -json
~~~

Compare `sf_iii_eq20_full_profile_pep_flux` (about 1.084 × 10⁸ cm⁻² s⁻¹) with `b23_pep_model_flux` (1.447 × 10⁸). The latter is a model prediction, not an observation. The [calculation](../../world/solar/star/pep_comparison.go) weights the local ratios of pep to pp reactions by pp production and scales the result by the tabulated pp flux.

[SF-III equation (20)](https://www1.psfc.mit.edu/research/hedp/Papers/Acharya_RMP-2025.pdf#page=30) uses `1 + 0.02*(T6 - 16)`, with `T6` in millions of kelvin. The two Bahcall–May (1969) estimates use their equations (32) and (30), respectively. A fourth estimate changes **only** the SF-III bracket to `1 + 0.02*T6`. Keep the profile and pp flux fixed when comparing that estimate with the published bracket. The change moves the result closer to B23, but it is a sensitivity check, not a correction to equation (20) or an explanation of the discrepancy.

For **strictly** `10 < T6 < 16`, `pp_weight_fraction_t6_gt_10_lt_16` is about 0.8765. The contribution to the SF-III flux from that interval is about 1.020 × 10⁸ cm⁻² s⁻¹. Both use the full-profile denominator. Including a sample at exactly 10 or normalizing to the interval would answer a different question. None of these comparisons evolves a star or measures the Sun.
