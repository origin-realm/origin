# Run a focused offline world experiment

Compare responses to the same tide, work through a local assay, or replay the fixed Basalt Cove closure.

These are separate commands built from the Go source, not subcommands of `origin-world`. Run the examples from the module root with Go 1.23 or later and the module dependencies available. None of these examples needs a model account or a running world service.

## Genesis Ignite: compare two tide policies

Ask whether the walker tries the same crossing again after a refusal. The built-in cove exposes water depth, not its crossing threshold. `rules` is a fixed attempt policy; `memory` uses observed outcomes. The other actor, the net keeper, does not switch policies.

This POSIX shell example uses two empty experiment directories outside the source:

```bash
study="$(mktemp -d)"
mkdir "$study/rules" "$study/memory"
go run ./cmd/genesis-ignite run -dir "$study/rules" -policy rules -hours 16 -interval 1ms -replay-every 16
go run ./cmd/genesis-ignite run -dir "$study/memory" -policy memory -hours 12 -interval 1ms -replay-every 16
go run ./cmd/genesis-ignite run -dir "$study/memory" -hours 4 -interval 1ms -replay-every 16
go run ./cmd/genesis-ignite replay -dir "$study/rules"
go run ./cmd/genesis-ignite replay -dir "$study/memory"
```

Check each command's exit status before interpreting the comparison. `-hours` is **additional** hours, so the memory arm finishes at the same horizon as the rules arm. `-interval` affects wall time, not the world's clock. An omitted policy on resume keeps the saved memory mode. To compare an alternative memory algorithm, start a third empty run with `-policy memory -memory-version 3`; an explicit incompatible policy or version on resume is rejected. The optional `-test-tide` fixture changes the depths presented, not the law.

Compare `hour` records in `ignite-ledger.jsonl`. The first 12 have identical `deeds` in the comparison above. At zero-based `moment:12`, both encounter 380 mm: the rules walker attempts `cross` and is refused, while the memory walker chooses `wait`. Waiting isn't a successful crossing and records no crossing witness. Use `ignite-status.json` for action and denial counts and `ignite-recap.md` for the last complete ten-hour block.

Keep `ignite-world.json`, `ignite-ledger.jsonl` and `ignite-replay.json` together. The replay command checks a saved prefix when present and rederives decisions and lessons; it does not repair or append. On interruption, check the durable boundary before deciding whether to continue: a partial hour is not an extra committed hour. Without a finite `-hours` you can stop an active experiment by creating its `STOP` file, then clear that same marker before resuming your own run. Don't point this command at another world or a linked directory. It only reads its own `genesis-ignite/offline-v1` history, not older Ignite formats or paid-model decisions.

Use the comparison to distinguish **policy behavior** from **world law**. The built-in law is fixed, and a route reopening without any new observable hint need not be discovered by the walker. Replay here is same-implementation reproduction, not an external attestation or proof that the ledger and its receipt could not both have been replaced.

## METRON desk: run and resume an assay

You answer each of the three local roles' prompts: the creator, researcher alpha and researcher beta. Use a question that separates an intervention from measurement, and have beta wait as a control. The program applies the built-in First Measure world, not a made-up prompt replica. Run in a terminal: offers and errors are on stderr, and stdout is the JSON continuation receipt.

```powershell
$study = Join-Path ([IO.Path]::GetTempPath()) ("metron-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $study | Out-Null
$world = Join-Path $study 'world'
$cut1 = Join-Path $study 'cut-1.json'
$cut2 = Join-Path $study 'cut-2.json'
$cut3 = Join-Path $study 'cut-3.json'
go run ./cmd/metron-desk --dir $world --to 1 > $cut1
if ($LASTEXITCODE -ne 0) { throw 'Phase 1 did not return a valid cut.' }
```

In phase 1, enter your question when the creator is asked, for example "Does setting X to two move Y, or only change the reading of X?" Give each researcher the offered `WAIT`. A successful cut marks a safe stop.

```powershell
go run ./cmd/metron-desk --dir $world --to 2 --expect $cut1 > $cut2
if ($LASTEXITCODE -ne 0) { throw 'Phase 2 did not return a valid cut.' }
```

Give the creator `WAIT`, alpha `PREPARE`, and beta `WAIT` when offered. Read each delivered question and calibration. Preparation allocates a sample; it is not the assay. Then advance to the next target:

```powershell
go run ./cmd/metron-desk --dir $world --to 3 --expect $cut2 > $cut3
if ($LASTEXITCODE -ne 0) { throw 'Phase 3 did not return a valid cut.' }
go run ./cmd/metron-desk --dir $world --inspect
```

Give the creator `WAIT`, alpha the offered intervention ID (try `do_X_2` for the question above if offered), and beta `WAIT`. Each reply is one UTF-8 line ending in Enter. Check the committed outcome, not just the offer. If you are authorized to see both delivered lab views, read `observations` without advancing:

```powershell
$reading = go run ./cmd/metron-desk --dir $world --inspect --operator-observations | ConvertFrom-Json
$reading.observations.'self.metron.researcher.alpha'.observation
$reading.observations.'self.metron.researcher.beta'.observation
```

Compare `measurements`, credits and calibration. A granted assay has a committed sample ID and new X and Y values; a waiting control has no new assay measurement. Match the decision to its event ID. `--operator-observations` attests you already have local operator access; it does not authenticate you or expose hidden case state. Inspection does not append decisions or run answer devices.

`--to` is an **absolute** target. With the world at phase 3, repeating `--to 3 --expect $cut3` reports `requests: 0` and `domains[0].new_phases: 0`. Supplying `$cut1` instead refuses before the first prompt. Keep each original cut independently of the world, never redirect output over the input receipt, and check the exit code before using a new receipt. `requests` counts local answer-device entries in that process, not paid calls or a durable usage ledger.

Pass the unchanged full receipt to `--expect`, or pass the standalone native map from its `cuts` field, without wrapping it in another JSON object. In a build with synchronized-cut validation, a full `metron-desk-run/1` receipt must name one domain: the cut in `domains[0].cut` must match the cut under `domains[0].instance` in `cuts`, including both revisions and the whole history mark. Duplicate domain keys in the map and duplicate authoritative fields (including case variants) are refused rather than letting a later value win. This checks the receipt's two descriptions of the same cut, then the desk checks that cut against the installation; it is not authentication or proof that a receipt copied from a suspect save is trustworthy.

An error beginning with `read retained cuts` means the supplied file was rejected before any prompt or continuation. Retrieve the intact, independently saved receipt; do not edit one cut to match the other or extract one side of a conflicting report to bypass the check. Omitting `--expect` checks only the installation's audited current position, not your independently retained cut.

Continue with retained cuts to phase 6, then target phase 7 to make the final reports. The prompts supply the valid request ID, schema and query domain. Give each researcher's own compact JSON line (up to 1024 UTF-8 bytes), using observed sample IDs and exact rational predictions. A granted report has the right shape and binding; it isn't a verdict on your inference. EOF or an unoffered choice never selects a default. A held phase after interruption is **not** a safe pause: inspect, preserve the installation, and use a separate new study if there is no resumable cut. Do not delete or override the hold.

## Closure probe: check Basalt Cove

This source-only diagnostic runs a fixed authored closure and prints a witness. It does not load a personal save or produce an installation. From the source root:

```bash
go run ./cmd/closure-probe
go run ./cmd/closure-probe -tier4
go run ./cmd/closure-probe -admit
```

The default declaration is `kosmos/aions/basalt-cove/aion.json`; if running a built executable elsewhere, pass `-aion` with the absolute path to that matching declaration. The default is tier 7; `-tier4` checks a distinct standing. `-admit` goes through the opening boundary edict with the probe's admission envelope, not a generic external user's ingress. `-verbose` prints every carved deed.

Read `terminal`, `ledger`, `replay` and `envelope` together. The fixed declared paths compare history and state to golden values; the admitted path explicitly reports that it has no pinned golden run. Envelope refusal may be the expected terminal disposition rather than a command failure. The `why` lines show event roots for checked facts, not unverified narration. Success ends with `the world stands`. A nonzero exit is a failed witness; keep the diagnostic and check that the source and declaration match before trying again. Do not treat the probe as a model planner, a validator for arbitrary worlds, or a published certification service.
