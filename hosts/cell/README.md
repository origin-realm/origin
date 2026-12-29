# The authored sensory lane

The original saved runs and controlled variants still use the commands below.

One simplified cell senses, chooses, moves and consumes substrate through
ORIGIN's existing Realm, kernel, CHRONOS and resident-attempt interfaces. The
controller is deterministic Go code implementing the general `oracle.Oracle`
interface (named `PolicyOracle` here); no language model,
network, training or credentials are involved. This is an authored engineering
experiment, not abiogenesis, species calibration or general intelligence.

There is **one physical cell, one declared protocol resident and one live
controller instance per run process**. A restart constructs another instance
with recovered host memory. Verification constructs deterministic runtimes and
does not construct a controller. These counts do not establish population
capacity.

## Run and verify

This host is part of the root module. From `hosts/cell`, with an existing parent
directory and a new output name:

```powershell
go build -o C:\temp\cell.exe ./cmd/cell
C:\temp\cell.exe new -out C:\temp\sensory-run -scenario shifting -policy adaptive
C:\temp\cell.exe run -out C:\temp\sensory-run -pause 12
C:\temp\cell.exe resume -out C:\temp\sensory-run
C:\temp\cell.exe verify -out C:\temp\sensory-run
C:\temp\cell.exe suite
C:\temp\cell.exe suite -trace
```

Each invocation above starts a new process. `new` requires an explicit scenario
and policy. It accepts `-sensor intact|absent|shuffled`, `-motor=false`,
`-adaptation=false`, and `-seed UINT64`. Defaults are intact, enabled, enabled,
and `0x5EED50111FE0001`. `suite` runs all 15 matched scenario/policy pairs and all
20 adaptive-controller ablations with that pinned seed. `-trace` includes the
tables and all 980 moment receipts. It does not save persistent runs.

From the repository root, use `go run ./hosts/cell/cmd/cell suite` to compare
matched runs without writing to a journal. Use the saved-run commands above when
you need a record that can be reopened in another process.

## Authored model and identity

Every numeric value below is an engineering choice. Sites, chemical field,
substrate and energy are dimensionless; moments have no calibrated biological
duration. Realm structure uses its existing `millimetre` location carrier and
one-second clock declaration. Those required protocol fields do not assign
millimetres to the `site` component or validate a biological timescale.

| Part | Declared rule |
| --- | --- |
| Lane and clock | Sites 0..16, 28 action opportunities at moments 0..27. Initial site 8, initially heading away from the aligned source. |
| Energy | Initially 40, capacity 64. Basal charge 1 each moment while not collapsed; run costs 2, tumble 1, successful feed 1, hold 0. |
| Uptake | Only at the exact source site. Take at most 4 substrate units, yield 3 energy units each. Record intake, expenditure, uptake and discarded excess. |
| Signal | Sum two triangular emissions and background, clamp to 0..63. Each emission falls by 8 per site, with negative contribution clamped to zero. |
| Receptor | `signal = raw / 8` clamped to 0..7; `vigor = energy / 16` clamped to 0..4. Absent signal is 0. Shuffled bands are `[3,7,1,5,0,6,2,4]`. |
| Collapse | The unconditional driver marks the body collapsed when basal payment leaves zero energy. A zero-energy action result is recognized by the next driver. Collapsed bodies refuse all four actions and incur no later basal charge. |
| Boundaries | Run refuses outside the lane; disabled motor refuses run and tumble. Insufficient action energy and absent local substrate refuse. A refusal consumes the moment and its basal charge, but incurs no actuator cost. |

The field is analytic and externally maintained, without diffusion or depletion
of the sensing ligand. Substrate is finite and separately accounted. No growth,
reproduction, population dynamics, stochastic biochemical events or evolutionary
mechanism is implemented. Body collapse is an authored component; it does not
terminate the protocol resident or rewrite kernel lifecycle.

| Scenario | Alpha site / emission / substrate | Beta site / emission / substrate | Background; change |
| --- | --- | --- | --- |
| aligned | 14 / 56 / 16 | 2 / 0 / 0 | 0; none |
| mirrored | 2 / 56 / 16 | 14 / 0 / 0 | 0; reflected initial heading |
| constant | 14 / 0 / 16 | 2 / 0 / 0 | 24; none |
| decoupled | 14 / 56 / 0 | 2 / 0 / 16 | 0; ligand and food disagree |
| shifting | 14 / 56 / 16 | 6 / 0 / 16 | 0; exchange emissions at moment 12, without moving substrate |

The model declaration is `hosted.author.soliii-sensory-life`, version `0.1.0`.
The five law implementations are `sensory/habitat-forcing-v1`, `sensory/run-v1`,
`sensory/tumble-v1`, `sensory/feed-v1`, and `sensory/hold-v1`. Receptor transform
identities are `sensory/band-intact-v1`, `sensory/band-absent-v1`,
`sensory/band-shuffled-v1` and `sensory/vigor-band-v1`. The three controller
identities are `soliii-sensory-baseline`, `soliii-sensory-adaptive` and
`soliii-sensory-blind`, with their definitions in this version's `policy.go`.

`experiment.json` seals scenario, policy, sensor, motor, adaptation and entropy
seed. The resulting scripture includes that configuration seal. It does not
hash executable machine code: Host registration digests describe contracts.
Reproduction also requires the same source revision and dependency source;
retain those identities and a hash of the built executable with run artifacts.
The delivery's frozen source manifest supplies that separate evidence.

## Observation, judgment and action

World/body/receptor facts live in authoritative state. The gaze exposes only
`signal` and `vigor`, plus the existing resident delivery identifiers, time and
observation hash. The instruction and fixed action menu add no site, heading,
substrate, scenario label, target direction, future information or world hash.
The observation hash covers permitted observation, not hidden world truth.

The driver runs before the current resident action. A decision sees the delivery
from the preceding completed moment: its signal describes the site **before
the previous action**, while vigor describes the energy after that action.
At genesis the initial receptor is delivered. The emission switch becomes
observable on the following decision. This declared delay prevents the policy
from reading a future field value.

| Policy | Exact scope of judgment |
| --- | --- |
| baseline | Feed at signal >=6. Otherwise reverse heading on every fourth action, and run on the others. No comparison of successive signals. |
| adaptive | Feed at signal >=6 unless the current band already produced a feed refusal. Otherwise run on a rising signal, tumble on a falling signal, or tumble after four stalled readings. After a tumble, run once before comparing again to accommodate the stale receptor, unless feeding takes priority. |
| blind | Choose one of run/tumble/feed/hold using the pinned counter-based SplitMix64 sequence, seeded by the configuration and indexed by completed action count. Ignore sensed values. |

The exact branch order and fixed menu live in `policy.go` and `resident.go`.
Disabling adaptation reproduces baseline decisions exactly; it does not erase
the host audit memory or the action counter. No policy parameter was tuned to
repair failing outcome assertions. The counter-based draw is recomputable;
provider call count is diagnostic and is never an entropy source.

Controller memory is host-owned permitted experience, not authoritative body
state. Each revision owns the percept bytes and event slices of its entire
past. The policy receives only a new projection of moment, bands, chosen action
and granted/denied outcome. Changing a hidden source while preserving allowed
input and declared entropy leaves the decision sequence unchanged.

The controller returns only a finite choice ID. The resident adapter binds the
host-owned prayer and submission identity. A pending submission acknowledgement
is not a granted action: the kernel records history before applying the admitted
Go law, and `OutcomeFor` requires an exact prayer cause and linked outcome.

## Persistence and refusal

The output has `aion.json`, `experiment.json`, `world.jsonl`,
`attempts/cell-NNN.jsonl`, and `memory.jsonl`. Use one cooperative owner for this
directory. Existing output names and path aliases refuse. Failed creation leaves
partial evidence for inspection and requires a new name for another attempt.

One successful moment follows this order:

1. Capture an authorized percept and persist the prepared attempt.
2. Record provider-started, query the deterministic controller, persist proposal.
3. Record submission-started and the pending acknowledgement.
4. Process the moment through the kernel and find its committed granted/denied outcome.
5. Append and sync exactly one owned memory revision, then emit the trace receipt.

Memory records both granted and denied **committed** outcomes. `ApplyMemory`
checks ordering, phase, recorded choice and the complete memory-derived request;
its caller supplies the history-confirmed outcome. It is not an independent
authenticator of a caller-supplied outcome string. Recovery reconstructs those
outcomes from committed history and validates every memory revision against a
fresh pre-action observation and the saved attempt.

`run -pause N` stops after saving proposal N and before submission. `resume`
restores that proposal with `Propose(ctx, nil)`; only later decisions use a new
controller. Repeating `resume -pause N` on that same proposal makes zero provider
calls and changes no output bytes. To compare with an uninterrupted run, use the
same policy and inputs and compare the saved files after resuming at 0, 12 or 27.
Duplicate live Submit queues no second prayer; memory cannot apply a moment twice.

This is not a transaction spanning the three journals. A prepared,
provider-started or submission-started interrupted attempt, a submitted attempt
without a matching completed world moment, or a world/memory revision gap
refuses automatic continuation. Torn records, stale locks, missing/extra
attempts, changed input, conflicting configuration and mismatched scripture
also refuse, preserving the evidence. No automatic lock removal, rollback,
salvage or fabricated memory update is provided. Resuming from a recorded prefix
does not establish power-loss durability.
Closed-file sync and normal separate-process exit are the demonstrated failure
model. Directory checks are not a hostile-filesystem sandbox or protection from
a concurrent noncooperating writer replacing files after validation.

`verify` requires the completed 28-moment run, re-executes pinned deterministic
laws, then checks all historical decision inputs and memory revisions. It never
queries a controller. This establishes correspondence for supplied complete
evidence, not cryptographic authenticity or resistance to coordinated replacement
of every artifact. An output write failure propagates after the committed moment;
that complete prefix can continue with `run` and does not repeat its action.

## Measurements and interpretation

Every receipt links the permitted bands, choice, actual granted/denied outcome,
basal payment, displacement, uptake, energy change and resulting world facts.
Those complete world facts are evaluator output and never controller input.

For the original body, the balances are checked over authoritative state:

```text
energy = 40 + intake - spend - clamp_high
alpha_substrate + beta_substrate + drawn = initial substrate
intake = 3 * drawn
```

## A body that requires resource uptake

The separate `resource-dependent-v1` body declares a 22-unit initial reserve
under a new aion identity. The `uptake-required` habitat starts that body on a
source with exactly four substrate units. The five original habitats, their
40-unit body, and the 35-row comparison suite retain their original declarations.

From `hosts/cell`, using a new output directory:

```powershell
go run ./cmd/cell new -out "$env:TEMP\origin-resource-body" -body resource-dependent-v1 -scenario uptake-required -policy baseline
go run ./cmd/cell run -out "$env:TEMP\origin-resource-body"
go run ./cmd/cell verify -out "$env:TEMP\origin-resource-body"
```

The body reserve is part of the sealed configuration and genesis declaration;
it cannot be changed through a habitat override. The ledger for this body is
`energy = 22 + intake - spend - clamp_high`. The existing laws, action menu and
two permitted percept fields are unchanged.

The first lawful feed follows the basal charge: `22 - 1 - 1 + 4*3 = 32`.
The source is then empty. After 28 moments the body has energy `5`, intake `12`
and spend `29`; subsequent baseline feed attempts are denied without an action
fee. A hold-only twin in the identical habitat collapses when moment 21's basal
charge exhausts its reserve. Removing the substrate also defeats the baseline's
survival. Before moment 1's action, while both bodies are alive, the fed twin
receives vigor `2` and the hold twin receives vigor `1`; both receive signal `7`.
The feedback uses the existing authorized projection, not evaluator world facts.

This fixture demonstrates authored resource dependence and lawful feedback.
It does not establish navigation, learning, system awareness or measured biology.
For a direct comparison, pause at moment 1 and resume in a new process. Compare
the saved bytes with an uninterrupted run and check that no new call was made
when the saved proposal was reused.

## Measurement limits

`clamp_low` records an unpayable basal charge; it is not spent energy. Path length
is total absolute displacement, while net displacement is signed. `d0` and
`dmin` measure distance to a source containing substrate at genesis, even if
later depleted. `eint` is the sum of end-of-moment energies. `alive` counts
completed moments before the first observed collapse, capped by the 28-moment
horizon; it is not a lifetime estimate. `run+/-`, `tum+/-`, `feed+/-`, `hold+/-`
are granted/denied counts. Survival alone does not establish successful navigation.

All 35 scenarios remain in the comparison,
including losing outcomes. The host uses public resident interfaces without
cell-specific components in core.

Full memory snapshots retain 0+1+...+28 action entries across 29 revisions, so
saved memory grows quadratically with the chosen horizon; attempt instructions
also repeat past summaries. Recovery currently loads journals and re-executes
the prefix, with two deterministic passes on full verification. Fixed 28-step
measurements are not evidence of bounded long-running growth or a 32 GB capacity.
The system/package target excludes LLM weights and contexts only: body,
controller, runtime, logs, checkpoints and recovery must all be counted.

## Separately selected dimensioned exchange

`cell new -out DIR -body dimensioned-exchange-v1 -scenario dimensioned-source-v1 -policy baseline`
selects a new synthetic engineering declaration. Only this body/source pairing
is supported. The original bodies, scenarios, sealed bytes and CLI output stay
unchanged; `resource-dependent-v1` is still dimensionless. The ordinary `run`,
`run -pause 2`, `resume`, and `verify` commands also serve this new identity.

The `exchange` world component is the authoritative ledger. It contains exact
`spec.Measurement` writings inside a floor `object`: mass uses kilogram at
position 6 (mg), energy joule at position 3 (mJ), elapsed/step second at position
0, power watt at position 4, and specific energy joule/kilogram at position 0.
The host laws validate units, scales, finite support and balances. This does
not install Terra, change the protocol or give the kernel universal dimension
arithmetic. Custom trusted Go implementations remain trusted code, not a sandbox.

All constants are synthetic definitions, not measurements or empirical estimates:

- Initial source: 6 mg with 24 mJ abstract chemical energy (4000 J/kg).
- Initial reserve: 18 mJ; capacity: 64 mJ.
- Maintenance: 0.5 mW times a declared 2 s interval = 1 mJ per driver action.
- Feed: consume at most 2 mg, yielding 3 mJ/mg reserve input and 1 mJ/mg heat;
  export every consumed mg as waste. Feed work costs 1 mJ.
- Run/tumble/hold work costs 2/1/0 mJ. Work, maintenance and overflow become heat.
- At zero reserve the driver collapses the body irreversibly; it cannot feed
  after collapse. Unpaid maintenance is recorded separately, never paid as heat.

The structural Realm clock has 2,000,000,000 ns per moment. Moment index `m`
names the maintenance interval `[2m, 2m+2)` seconds. The driver records its end;
28 inclusive transitions at indices 0 through 27 cover 56 s. Genesis elapsed
is zero. Elapsed advances after collapse too, while maintenance heat stops.
This is an authored time convention, not a biological time calibration.

For consumed mass `d` in mg, source chemical energy falls by `4d` mJ, reserve
input is `3d` mJ and conversion heat is `d` mJ. At every transition:

```text
source mass + exported waste = 6 mg
source chemical energy + reserve + exported heat = 42 mJ
source chemical energy = (4000 J/kg) * source mass
```

Integer report fields for this body are explicitly normalized projections:
energy/intake/spend/clamps use 1 mJ quanta and substrate/drawn use 1 mg quanta.
The retained `exchange` object in the journal carries the physical quantities;
`ExchangeFacts` reads it directly. Vigor is `min(4, floor(reserve / 16 mJ))`.
Site and chemical beacon signal remain synthetic dimensionless indices. The
resident sees only signal and vigor, never the ledger or hidden source stock.

Three feeds followed by 25 holds finish with source 0 mg, waste 6 mg, reserve
5 mJ and heat 37 mJ. Holding throughout the identical environment leaves the
source untouched and collapses at index 17; at index 3 both are alive but lawful
vigor differs (1 versus 0). Source exhaustion refuses further feed without
charging its work. A complete uninterrupted run and pause/resume across separate
processes produce identical saved bytes, including physical ledger effects.

There is no retained biomass, growth, chemical species, carbon stoichiometry,
reaction pathway, anatomy, ecology, empirically fitted uncertainty or evidence
of self-awareness here. Biological applicability is unknown. Malformed object,
unit, scale, support and overflow inputs refuse in the host law before any
returned write set. Floor-object admission alone does not validate those domain
semantics, and an execution error can itself leave a kernel error receipt.

## Authored producer and consumer on one stock

The executable entry is `cell new -body producer-coupled-v1 -scenario producer-source-v1 -policy baseline`;
both names are mandatory together, and
`new` refuses either name paired with another body or scenario. From `hosts/cell`,
use a new output directory:

```powershell
go run ./cmd/cell new -out "$env:TEMP\origin-producer-cell" -body producer-coupled-v1 -scenario producer-source-v1 -policy baseline
go run ./cmd/cell run -out "$env:TEMP\origin-producer-cell"
go run ./cmd/cell verify -out "$env:TEMP\origin-producer-cell"
```

This is a synthetic, uncalibrated RU (resource unit) and EU (energy unit)
allocation. The driver transfers whole RU from precursor `R` into the alpha
food stock `P`; feed debits that same authoritative `P` and records cumulative
drawn food `X`. Initially `R=12`, `P=4`, `X=0`; `R+P+X=16 RU` throughout.
There is no second food ledger. Feed yields 3 EU per drawn RU, and the existing
energy budget and action costs still apply. The producer's `ProducerFacts`
projection reads the authoritative precursor and production cut; resident
percepts remain only signal and vigor.

The sealed runtime has 28 action opportunities at moments 0..27, one authored
second each. Its discrete production transfer is
`u = q * floor(alpha * dt * P * R / (q * M))`, with `q=1 RU`,
`alpha=1/s`, `M=16 RU`, and fixed control `1`. The floor's argument is
dimensionless; fractional allocation stays in `R`. The runtime requires
`dt=1 s` and its declared schedule.
Shorter positive steps up to 1 s are arithmetic probes only, not additional
resident opportunities; zero, negative, or longer steps refuse, and changing
the sealed runtime step refuses with `unsupported_reference_step`. Duplicate
or skipped production stages, invalid stock/budget closure, unsupported habitat
or body values, and attempts to continue an incomplete production interval
also refuse. A denied feed on empty stock still pays the ordinary basal charge.

`RequestProducerClaim` is the host's interpretation entry point, not a
CLI command. `authored-ledger` returns a read-only `ProducerFacts` snapshot
marked `AUTHORED`, with RU/EU and uncalibrated alpha/y. Requests for
`empirical-respiration`, `calibrated-survival`, `lgm-occurrence`, or an unknown
claim return `ErrProducerClaimRefused` and no answer before reading the ledger.
These authored units and this finite schedule supply no empirical respiration,
survival calibration, LGM occurrence or biological timescale claim.
