# Try a Go-hosted world

Pause and verify a sensory cell experiment, or test how a Go host admits a custom value without teaching the kernel its meaning.

These are working source-built examples under `hosts/`, not packages installable into `origin-world`. The CLI commands and Go APIs share the root module; the import paths below identify source packages, not a promise of separate downloads. Use Go 1.23 or later, the matching source and its dependencies, and run from the module root.

## Cell: compare behavior using a known observation

`hosts/cell/cmd/cell` drives one deterministic Go controller through the same resident-attempt and kernel interfaces used by the host. The controller receives `signal` and `vigor`, not the hidden cell position, resource stock or entire journal. `signal` describes the previous delivered location before that action; vigor reflects the energy after it. That's why a change in light or food is not a fact available to every policy at the same instant. No model service or training run is required.

Run in a fresh absolute output directory; the following POSIX shell block pauses before submitting action 12, resumes it separately, and verifies the result without calling the policy again:

```bash
study="$(mktemp -d)"
go run ./hosts/cell/cmd/cell new -out "$study/cell" -scenario shifting -policy adaptive
go run ./hosts/cell/cmd/cell run -out "$study/cell" -pause 12
go run ./hosts/cell/cmd/cell resume -out "$study/cell"
go run ./hosts/cell/cmd/cell verify -out "$study/cell"
```

Check exit status after each step. `new` seals the declared body, scenario, policy, sensor, motor, adaptation and seed. Its success line includes `seal`. `run` and `resume` print per-moment receipts and, when complete, `provider_calls` and `restored_without_provider`. `provider_calls` counts calls to the deterministic controller in that process, not billable calls. `verify` requires the complete 28-moment run and reports `provider_route=disabled`. A saved proposal is not a committed action; resuming reuses that proposal before using a newly constructed controller for later moments.

For a comparison without a saved directory, run `go run ./hosts/cell/cmd/cell suite`. The output contains 15 matched trials and 20 ablations; add `-trace` to see individual receipts. To compare just two cases, create separate saves with otherwise identical inputs. The original body supports `aligned`, `mirrored`, `constant`, `decoupled` and `shifting`; choose `baseline`, `adaptive` or `blind`. You can change `-sensor intact|absent|shuffled`, `-motor=false` or `-adaptation=false` in the new run, not in an existing one. Compare denied and granted actions and actual uptake, rather than calling survival alone navigation or learning.

| To examine… | Use these `new` arguments with `-policy baseline` and a fresh `-out` |
| --- | --- |
| Whether one uptake can change survival under the authored rules | `-body resource-dependent-v1 -scenario uptake-required` |
| A closed ledger for mass and energy | `-body dimensioned-exchange-v1 -scenario dimensioned-source-v1` |
| A producer and feeder using one authoritative stock | `-body producer-coupled-v1 -scenario producer-source-v1` |

The latter two require those exact pairings; the compatible body and source are part of the sealed declaration. Use `ExchangeFacts` for actual quantities in the dimensioned journal; some CLI summary numbers are normalized quanta. `ProducerFacts` reads the producer state, and `RequestProducerClaim` accepts the `authored-ledger` interpretation, not empirical respiration, calibrated survival or historical occurrence.

Preserve `aion.json`, `experiment.json`, `world.jsonl`, the `attempts/` directory and `memory.jsonl` together. This is not one transaction across those files. Missing attempts, an interrupted submission with no matching finished world moment, a torn record or a revision gap can refuse continuation. Keep the evidence, don't clear locks or fill in memory by hand. Record the matching implementation source if you intend to reproduce the run; the seal is not an executable signature. These are declared engineering worlds, not biological calibration.

For Go callers, `github.com/origin-realm/origin/hosts/cell` supplies `NewConfigWithBody` and `PlanFor` for a checked scenario, `Simulate` or `SimulateScript` for in-memory evaluation, and `CreateOutput`, `Continue` and `Verify` for its stored-run workflow. `Facts` reads evaluator state; it is not a substitute for the controller's authorized percept.

## Hosted values: verify the contract before trusting the history

This example binds `balanced-atoms` and `rgb8` to explicit Go readers, without adding either value type to the core kernel. Use the CLI to see a matching host admit the authored package, stop after selected rows, resume, and verify. A Bash session with `set -e` (or explicit exit checks) prevents later commands from consuming an unverified result:

```bash
set -e
study="$(mktemp -d)"
go build -o "$study/hosted-values" ./hosts/hosted-values/cmd/hosted-values
tool="$study/hosted-values"
pkg="$study/world.json"
journal="$study/world.jsonl"
"$tool" -action write-package -package "$pkg"
"$tool" -action check -package "$pkg"
"$tool" -action run -package "$pkg" -journal "$journal" -until 4 -output-dir "$study/partial"
"$tool" -action resume -package "$pkg" -journal "$journal" -output-dir "$study/finished"
"$tool" -action verify -package "$pkg" -journal "$journal" -output-dir "$study/verified"
```

`write-package` requires a new file. `check` prints `content_hash` and `pid`; admission is not replay. `-until 4` is an exclusive row boundary, not an additional-row count or a number of deeds. `run` refuses an existing journal; `resume` and `verify` require the existing nonempty journal with complete lines. `-output-dir` is optional and must be a new directory that contains neither input. Each successful snapshot directory contains `state.json` and `history.json`, not a replacement journal.

The last two success reports should agree on `content_hash`, `state_hash`, `history_hash` and `journal_hash`. `deeds` is a history count, not the number of successful authored changes. In the fixed ten-row schedule, rows at moments 4 and 5 deny the unbalanced operation; valid operations resume at moment 6. The resulting `entities.warden.counter` is 8. A denied operation doesn't install a replacement value.

To distinguish an admission problem from a revalidation problem, try `-action check -binding missing` against the authored package: missing readers refuse. `-binding reject-later` keeps the declared reader contract but rejects a value present later in the example. On the saved four-row journal, a resume with that reader should refuse rather than constructing a live runtime that ignores past values. Perform such checks on a **separate** copy and don't use any partial snapshot after a nonzero exit. The CLI reports whether the error implements the typed host-reader boundary. A digest identifies a declared contract, not the trustworthiness or machine code of a supplied Go function.

### Make a type belong to your host

Use `hosts/hosted-values/readers.go` and `world.go` as a worked source example. The authored world and installed host book must agree on `spec.ValuesABIOwnedCanonicalJSON` (`owned-canonical-json/1`) and each reader's exact book, kind, implementation, version and contract digest. `Descriptor` constructs those declarations, `Readers` supplies executable `genesis.HostValueReader` handlers, and `genesis.SummonRealmWithValues` admits the sealed declaration with the installed host binding. Run/resume then additionally needs the actual law bindings, as in `Bindings` and `SetSamples`.

A reader accepts or refuses detached canonical JSON; it cannot replace the value. `ParseRGB` permits exactly three integers from 0 to 255. `ParseAtoms` requires two nonempty maps of equal per-label counts. Those constraints are from the host, not universal validation rules of the engine. Use the source to define a custom host and its own law and reader; the example CLI does not load arbitrary reader code. Host Go code executes with the caller's trust and is not sandboxed.
