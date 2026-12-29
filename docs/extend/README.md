# Write a Go rule and prove what it changes

[Developer guide](../README.md) | [Catchment rain schedule](#change-when-it-rains-in-catchment) | [Local Go world from a template](#compile-and-run-your-own-world) | [Write a Starlark rule instead](task-v1.md)

Choose what you need to change and what another reader needs to verify. None of these routes requires editing the ORIGIN checkout or adding a world to the built-in catalog.

| Your task | Entry point | What to keep |
| --- | --- | --- |
| Calculate Catchment results in Go without saving history | [Run the rule in memory](../reference/README.md#go-run-the-rule-without-a-journal) | Source revision, profile, policy, inputs, and moment count |
| Use your own rain schedule and keep a journal | [Build a standalone Catchment host](#change-when-it-rains-in-catchment) | Source, dependencies, rule inputs, executable, and journal |
| Write Go world mechanics and let the CLI manage history | [Run a local Go world](#compile-and-run-your-own-world) | The author directory, its declared inputs, and its histories |
| Write a deterministic rule with JSON inputs, without compiling Go | [Author a Starlark `task-v1` rule](task-v1.md) | The exact original and successor `.star` files in order, and the history |

To write a Starlark rule, [start with just a compatible executable](../guide/rules/edit-a-task.md#with-a-trusted-executable). Write the exact first line `# origin-world: task-v1` in UTF-8 without a byte-order mark and define `advance(frame)`. Use `list --trusted-rule` to find the rule ID and `verify` with the original rule to replay its history. The [loader](../../cmd/origin-world/trusted_task.go) and [evaluator](../../cmd/origin-world/internal/engine/engine.go) bind the exact bytes, interpreter, and portable JSON profile: even a comment edit changes the ID. This is bounded Starlark, not Python, a provider, or a Catchment decision seat.

To [change a Starlark law on a branch](task-v1.md#change-the-law-without-changing-the-past), retain the original world ID and select both the original and successor files. Verify the intended cut with no competing writer, then compare the returned `parent_digest` before advancing the child. Unlike the Go example below, `--trusted-fork` rejects `--seen-parent`. The digest check is after the fork, not a write precondition.

[Make a decision someone else can challenge](../reference/decision-handoff.md): change one disputed input on a copy and check whether the same rule still accepts the original choice.

## Change when it rains in Catchment

If only the rain schedule should change, keep the resident policy, starting plan, and run length fixed. Build two standalone executables, one per schedule, and give each its own fresh journal. Compare rain input and water transfer at the same moment, then replay each journal with the rule that wrote it. The standalone host shares the installed world's Go water laws, not its starting plan or journals.

### Run the original schedule

Start at the root of a full local ORIGIN source tree. This walkthrough uses PowerShell 7 on Windows, Python 3.9 or later, and the Go 1.26.7 reference toolchain. Keep the same shell throughout. On other platforms, see the [Catchment host README](../../hosts/catchment/README.md).

Run the generator from the ORIGIN root. Give it a new directory outside the source tree whose parent already exists and is not reached through a symlink or junction. The generator copies production Go sources (no tests or samples) and writes `go.mod` and `go.sum` for `example.invalid/catchment-host`, a local module name. It does not run Go or change the checkout. The build runs in the generated module. Keep the matching ORIGIN checkout available at the path in its local `replace` and make the pinned Go dependencies available. The run itself needs no `origin-world` executable, model, account, or service.

~~~powershell
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-rain-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work -ErrorAction Stop
$hostSource = Join-Path $work 'host'
python -B scripts/new-catchment-host.py "$hostSource"
if ($LASTEXITCODE -ne 0) { throw 'Could not generate the Catchment host' }

function Build-Catchment([string]$OutputPath) {
    $previousGoWork = $env:GOWORK
    try {
        $env:GOWORK = 'off'
        go -C "$hostSource" build -mod=readonly -p=1 -o "$OutputPath" ./cmd/catchment
        if ($LASTEXITCODE -ne 0) { throw "Catchment build failed: $OutputPath" }
    } finally {
        $env:GOWORK = $previousGoWork
    }
}

$original = Join-Path $work 'catchment-original.exe'
$originalRun = Join-Path $work 'original-run'
Build-Catchment "$original"
& $original new -out "$originalRun"
if ($LASTEXITCODE -ne 0) { throw 'Original journal creation failed' }
$originalReport = & $original run -out "$originalRun"
if ($LASTEXITCODE -ne 0) { throw 'Original run failed' }
& $original verify -out "$originalRun"
if ($LASTEXITCODE -ne 0) { throw 'Original verification failed' }
~~~

### Build with a periodic schedule

Edit only the generated `law.go`, not the [template](../../hosts/catchment/law.go). The original schedule rains at **2, 7, and 11**. Replace it with a period of 4 and a phase of 2: over moments 0 through 15, it rains at **2, 6, 10, and 14**.

~~~powershell
$law = Join-Path $hostSource 'law.go'
$code = Get-Content -LiteralPath $law -Raw -ErrorAction Stop
if (-not $code.Contains('return RainMoments[moment]')) { throw 'The original rain rule was not found' }
$code.Replace('return RainMoments[moment]', 'return moment%4 == 2') |
    Set-Content -LiteralPath $law -Encoding utf8NoBOM -NoNewline -ErrorAction Stop

$periodic = Join-Path $work 'catchment-periodic.exe'
$periodicRun = Join-Path $work 'periodic-run'
Build-Catchment "$periodic"
& $periodic new -out "$periodicRun"
if ($LASTEXITCODE -ne 0) { throw 'Periodic journal creation failed' }
$periodicReport = & $periodic run -out "$periodicRun"
if ($LASTEXITCODE -ne 0) { throw 'Periodic run failed' }
& $periodic verify -out "$periodicRun"
if ($LASTEXITCODE -ne 0) { throw 'Periodic verification failed' }
~~~

This is a source replacement, not a hot reload. The [host](../../hosts/catchment/engine.go) passes the callback to [`DefaultPlan`](../../worldpack/catchment/execution.go), which uses [`BindingsForRain`](../../worldpack/catchment/law.go) to settle rain before the resident's action. The built-in [Catchment declaration](../../cmd/origin-world/packs/catchment/world.json) offers fixed `profile` choices, not arbitrary schedules. This exercise uses `new`, `run`, and `verify`, not the standalone host's separate `experiment-*` commands.

### Check water and action, then try the wrong build

Stdout contains one JSON receipt per moment followed by a plain-text summary. Extract moments 5 and 6, original first:

~~~powershell
foreach ($report in $originalReport, $periodicReport) {
    $report | Where-Object { $_.StartsWith('{') } | ConvertFrom-Json |
        Where-Object { $_.moment -in 5, 6 } |
        Select-Object moment, rain_input, proposed, outcome, transfer,
            @{n='store'; e={$_.world.store}}, @{n='reserve'; e={$_.world.reserve}} |
        Format-Table
}
~~~

| Run | Moment | `rain_input` | Proposed / outcome | `transfer` | End store | End reserve |
| --- | ---: | ---: | --- | ---: | ---: | ---: |
| Original | 5 | 0 | `rest/granted` | 0 | 1 | 1 |
| Periodic | 5 | 0 | `rest/granted` | 0 | 1 | 1 |
| Original | 6 | 0 | `collect/denied` | 0 | 1 | 0 |
| Periodic | 6 | 4 | `collect/granted` | 2 | 3 | 2 |

Moment 5 is the control: both schedules have delivered the same rain so far. At moment 6 the original store holds 1, so it denies the request for 2. With the obstruction already cleared, periodic rain adds 4. Collection transfers 2, leaving `1 + 4 - 2 = 3`. The receipt's `world.store` is visible to the reader of the history, not to the resident. If both runs agree at moment 6, check that you edited the generated `law.go`, rebuilt the periodic executable, and read each run's fresh journal.

Both matching verifications should print `verified deeds=65` and `provider_route=disabled`. Verify the original journal with the periodic build too: if that passes, the two executables have not demonstrated different replay rules.

~~~powershell
& {
    $PSNativeCommandUseErrorActionPreference = $false
    & $periodic verify -out "$originalRun"
    if ($LASTEXITCODE -ne 1) { throw 'Expected the wrong rule to fail verification with exit code 1' }
}
~~~

Expect `replay diverged` at the rain-forcing event where the diagnostic's `world_time` field equals 6: the journal records a store write of 1, but the periodic rule computes 5 **before** collection. An unrelated error is not the expected refusal. Use each build only with its own journal; keep the matching source, executable, and rule inputs if you want to replay later. If you lose track of a pairing, run `verify` with the matching build before any continuation. Start a new output directory to repeat the comparison.

### Supply your own schedule

To use Catchment in your own Go module, start with a complete ORIGIN source tree, not a binary or a partial handoff. In your project's `go.mod`, require `github.com/origin-realm/origin` and point a local `replace` at the matching source root, as the generated host does. See [how to set up a source replacement](../guide/libraries/use-go.md#start-from-an-origin-source-root). If the build can't resolve a package, check that path and the dependencies of the import you selected.

Import `github.com/origin-realm/origin/worldpack/catchment` in your program and run it from your own module. For an authored schedule, choose the profile and policy with `NewExperimentConfig` and call `ExperimentPrefix`. It returns in-memory receipts, not a saved run you can verify later, and it does not take a custom rain callback.

For a journal with your schedule, continue from the generated host or use its [plan and runtime wiring](../../hosts/catchment/engine.go) in your program. `DefaultPlan` takes the callback; the host owns journal creation, validation, and recovery. You can replace the periodic gate with a fixed table of Boolean samples, including one calculated offline by another algorithm. Decide the time unit, zero point, and conversion to rain/no rain before the callback runs. Keep the table immutable and pin the inputs with the build. Don't read a live feed or wall clock inside the rule.

The [host notes](../../hosts/catchment/README.md) separate the qualitative runoff inspiration from the authored constants. This callback changes **when** it rains, not the rain amount, store capacity, or resident policy. To change amounts, start with [`forceRain` and `collect`](../../worldpack/catchment/law.go) and compare the resulting stock changes with an independently computed water balance. The comparison above neither calibrates a hydrology model nor says which schedule is generally better.

## Compile and run your own world

If you already have a trusted author directory, [run or replay it without a server](#run-and-verify-without-a-server). To write a new world, use the template as the local author contract, then decide what starts at step 0, what each step changes, and what another reader should be able to measure. The counter below gives a checkable starting point: if the rate rises every other step, how much more accumulates by step 3 than at a constant rate? [Run it directly](#run-and-verify-without-a-server), or [open it live](#optional-watch-a-rule-change-live) to watch the host accept or refuse an edit. Use separate directories if you want both runs to start at step 0.

Use PowerShell 7.3 or later on Windows with its default native argument passing so quoted JSON reaches the executable intact. Run each command in order and stop to read the error if any command fails. Keep the `$bin` already set by the [quickstart](../../README.md#first-five-minutes-make-a-history-and-check-it). If you already have a matching, trusted `origin-world.exe` and did not set `$bin` there, set it once:

~~~powershell
$bin = (Resolve-Path -LiteralPath (Read-Host 'Full path to the trusted origin-world.exe')).Path
~~~

Keep Go 1.23 or later on `PATH`, even if you have a prebuilt `origin-world`. Use `--trusted-author` to select the directory for a command or `open` to register it in a separate local session. Both compile and execute the rule, even for a read; neither is a sandbox. Use only trusted source in an ordinary local directory, not a link, network path, or device path.

Put `world.json` and production Go files in the author directory, along with any declared JSON data such as `sources[].file` and any supported UI files you use. Keep the rule's Go files at the top level. [The loader](../../cmd/origin-world/author_source.go) builds a snapshot in a generated module with its own bridge, not with your `go.mod`, workspace, or subpackages.

Use the standard library and put your helpers in the same `package main` as `world.go`. Do not define another `main` or use the reserved name `origin_author_bridge.go`. [The build](../../cmd/origin-world/author_process.go) disables dependency downloads and cgo. If you need imports from your own module or ORIGIN's packages, build a standalone host instead.

### Create the counter

~~~powershell
$world = Join-Path ([IO.Path]::GetTempPath()) ('origin-pulse-' + [guid]::NewGuid().ToString('N'))
& $bin new "$world" --json
if ($LASTEXITCODE -ne 0) { throw 'Could not create the world' }
$world
~~~

In the printed directory, [`world.json`](../../cmd/origin-world/author-template/world.json.txt) declares the ID, step limit, clock, public quantities and their units, and controls. [`world.go`](../../cmd/origin-world/author-template/world.go.txt) implements `initial` for step 0, `advance` for a step, `change` for edits at a fork without advancing, and `view` for the public values. For your own rule, keep those signatures, make your state and view agree with their declared quantities and controls, and derive the next state from the step, prior state, recorded input, and declared sources. Reject inputs the rule cannot use. Don't depend on live services, the wall clock, or files that aren't bound to the rule.

For the counter, set `id` and `name` in `world.json` to `pulse-counter` and `Pulse counter` before creating a history. Keep the declarations and initial state unchanged otherwise. In `world.go`, replace `s.Total += s.Rate` inside `advance` with:

~~~go
if step%2 == 0 && s.Rate < 9 {
    s.Rate++
}
s.Total += s.Rate
~~~

### Run and verify without a server

Set up the [trusted executable and Go toolchain](#compile-and-run-your-own-world) first. If you already have author files, use their directory as `$world`; do not run `new` over it. Otherwise [create and edit the counter](#create-the-counter) in this PowerShell session. The expected total of 8 below depends on that edit; the unmodified counter reaches 6. For your own world, choose the public field, history name, and step you will read before it runs.

Stop any live `open` session on this directory first. The commands read the ID from `world.json`; an optional `--world` must match it. The default history is `main`, stored at `histories/<id>/main` inside the world directory. Do not combine `--trusted-author` with `--root`.

~~~powershell
& $bin --json run --trusted-author "$world" --to 3
~~~

On success, the `end` row at step 3 has `reason: "reached"`. Read the committed public `state` from the separate row with `ok: true`, `type: "step"`, `history: "main"`, and `step: 3`: `state.rate` is 3 and `state.total` is 8. The totals are **0, 2, 5, 8**, not the template's **0, 2, 4, 6**. The `end` row reports completion, not state. You do not need another command to see what this run committed.

When you need an independent replay under the rule currently on disk, run `show` instead of relying on the earlier output:

~~~powershell
& $bin --json show --trusted-author "$world" --at 3
~~~

This compiles the current rule again. Expect `verified: true`, `head: 3`, and the same rate and total. A `show` before the first run reports that there is no saved history without creating one.

If compilation fails, read its diagnostic first. Check the selected directory, declaration and data paths, Go on `PATH`, and imports the local author build cannot resolve. If compilation succeeds but replay fails, check that you selected the recorded world ID and history and restored the source and declared inputs that match them. A missing history, a compiler failure, and a replay disagreement are different errors. Do not edit saved records to get past any of them.

For a handoff, stop writers before copying. Share the complete author directory only if the recipient may see all its source, declared inputs, optional UI files, and histories, including the parents a branch needs. This is not a minimal or redacted export: `carry` does not accept `--trusted-author`.

Over a separate trusted channel, give the recipient the executable and Go versions and the expected world ID, history names, heads, and digests. They should review the Go source first, then use a trusted matching executable and Go toolchain on a fresh ordinary local copy. Use `show --trusted-author` for each expected history, without `--root` or `--at`. Check exit status and the returned `verified`, `world`, `history`, `head`, and `digest`. That checks the record under the supplied rule; it does not authenticate the source or sender. Advance only a separate copy if you need to keep the received record unchanged.

#### Reject an incompatible edit

Remove the added `if` block and save. This version would replay step 2 with total 4 instead of the committed 5. Try these commands separately. Both should exit 1: the edited rule does not reproduce step 2. The saved history is neither rewritten nor advanced.

~~~powershell
& $bin --json show --trusted-author "$world" --at 3
& $bin --json run --trusted-author "$world" --to 4
~~~

Restore the `if` block and save, then add just one step to the existing history:

~~~powershell
& $bin --json run --trusted-author "$world" --to 4
~~~

After a successful run, read the `step` row for `main` at step 4: `state.rate: 4`, `state.total: 12`. For an independent check of the saved recovery, use the earlier `show` command with `--at 4`. To keep an incompatible rule instead, start another counter in a fresh directory. `new` will not overwrite an existing one.

### Branch from a verified parent

If you came straight here, see the [local-author setup](#compile-and-run-your-own-world) for the trusted `$bin`, PowerShell and Go versions, and source trust requirements. You do not need to run the earlier pulse counter.

Use a branch when the same verified rule supports the change. Decide which parent and cut to inherit, which declared control the rule permits there, and which value should stay unchanged at the cut. The child's starting state comes from that cut and `change`, not from running `initial` again. Use an independent history for an incompatible edit to the Go law itself.

Here, ask how much more is in the counter one step after raising its rate from 2 to 5. Start in a fresh directory with the **unedited** template. Keep the `total` stock in `point`, the `step` clock, and the numeric `rate` control in `point/step`. No new quantity or control declaration is needed.

~~~powershell
$baseline = Join-Path ([IO.Path]::GetTempPath()) ('origin-baseline-' + [guid]::NewGuid().ToString('N'))
& $bin new "$baseline" --json
& $bin --json run --trusted-author "$baseline" --history main --to 2
~~~

Read the committed step 2 row: rate 2, total 4. To pin this exact parent for the branch, use a separate `show` while `main` is still at step 2. Pass the verified head as `through` and the full history digest as `digest`; `--at` selects the cut and can be earlier than that head in your own world. The witness checks the parent through the observed head; it does not assert there is no later suffix. The displayed state from `run` is not a parent digest. Choose a fresh child name. To advance the child, choose a target strictly after the cut.

~~~powershell
$parent = & $bin --json show --trusted-author "$baseline" --history main --at 2 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or !$parent.verified -or $parent.head -ne 2 -or !$parent.digest) {
    throw 'Expected the verified main history at step 2'
}
$seen = @{ through = 2; digest = $parent.digest } | ConvertTo-Json -Compress
& $bin --json branch --trusted-author "$baseline" --history main --at 2 --name r5 --change '{"rate":5}' --seen-parent $seen --to 3
~~~

On success, read these rows in order:

- `fork` records `r5` at step 2 from `main` and echoes the pinned `parent_digest`. The branch's public `state` already has rate 5, but its total is still 4.
- `step` records the committed child state at step 3: rate 5, total 9.
- `end` with `reason: "reached"` confirms the target; it is not a state row.

`main` stays at step 2 and its committed bytes do not change. A mismatched parent must be refused. Re-read the intended parent and decide again; do not remove the check just to get a branch. Use `show --trusted-author` with `--history r5 --at 3` only when you need to independently replay the saved child with the current rule.

### Compare the branch with an unaltered run

Run the same source in a fresh history named `plain`, without changing the rate or advancing `main`. This unaltered run is not the branch's parent. Keep step 4 to see how the comparison reports a step with no counterpart.

~~~powershell
& $bin --json run --trusted-author "$baseline" --history plain --to 4
& $bin compare-authors --left-trusted-author "$baseline" --left-history plain --right-trusted-author "$baseline" --right-history r5 --json
~~~

Read the `plain` run's committed totals **2, 4, 6, 8**. In the `author-comparison` row, inspect its `report`:

- `overlap` is 0–3, and `unpaired_tail` is only step 4 on the left.
- `public_view.first_observed_difference` is 2: the branch's public rate is 5 instead of 2, although both totals are still 4.
- `declared_quantities.first_observed_difference` is for `total` at step 3, left 6 and right 9. One step after changing the rate, the branch has gained 3 more points than the unaltered run.

On either side, `head` is the last completed simulation step. `position` is the verified head's record number in its own native journal; a step can take several physical records. In an independent run with an equivalent counter variant, `plain` ended at head 4, position 17, and `r5` at head 3, also position 17. Use step numbers with `show --at`; equal positions do not align histories.

### Compare independently authored worlds

Start with the [local-author setup](#compile-and-run-your-own-world) for `$bin`, PowerShell and Go. This read compiles and runs the Go rules from **both** directories. Use only sources you trust.

- **Already have two author directories?** Keep each directory with its matching histories. Stop any live writers. Skip the template commands below and [compare the saved histories](#read-the-two-histories) with your own paths and history names.
- **Trying the example?** First [create the unedited baseline and branch](#branch-from-a-verified-parent), then [run the unaltered counter](#compare-the-branch-with-an-unaltered-run). Keep `$baseline` with `main` at step 2 and `plain` at step 4.

A witnessed branch changes a control on one exact parent. For a comparison between independently authored rules, choose the same observable fields, quantity units, clock interpretation, observation frames, and run range before recording either run. If you want to isolate one change, hold the initial state and other inputs fixed. A matching declaration helps compare results; it does not establish that you kept those conditions fixed.

For the example, create a world in a fresh directory. Keep the generated ID and public declarations the same and leave the baseline unchanged.

~~~powershell
$other = Join-Path ([IO.Path]::GetTempPath()) ('origin-independent-' + [guid]::NewGuid().ToString('N'))
& $bin new "$other" --json
~~~

In `$other/world.go`, insert this inside `advance`, just before `s.Total += s.Rate`:

~~~go
if step == 3 {
    s.Rate = 5
}
~~~

If you created this new world, save the edit and run its own `main`:

~~~powershell
& $bin --json run --trusted-author "$other" --history main --to 4
~~~

#### Read the two histories

For your own histories, set `$baseline` and `$other` to the paths to the two author directories, and use the exact history name on each side instead of `main`. Check which steps overlap before comparing any values. The command does not advance either history.

~~~powershell
& $bin compare-authors --left-trusted-author "$baseline" --left-history main --right-trusted-author "$other" --right-history main --json
~~~

For the two counters above, the overlap is 0–2: no public or declared quantity difference is observed there, and steps 3–4 on the right are unpaired. Selecting `--left-history plain` instead also pairs steps 3 and 4; the first observed `total` difference is then at step 3, 6 versus 9. This comparison does not certify that the two worlds share a starting record. In the independent check, same-ID worlds with different code and different native genesis records still agreed in their public observations through step 2.

`compare-authors` verifies each history with its own Go source without advancing either side. Each side reports a source digest for the rule and a history digest for its verified head. The two sides are read in separate snapshots. The command pairs observations by step number; that does not align clocks or actions or establish shared ancestry or cause.

Before using a declared quantity result, check that the declarations match and specify units and compatible observation frames. A successful read can still report `declared_quantities.unavailable`, for example when equally named quantities use different units. Unavailable does not mean equal. If `first_gap` precedes a reported difference, a missing reading could hide an earlier difference. Use `show` on the exact source and history to inspect a step independently or diagnose a refused side.

### Optional: watch a rule change live

For a first run, [set up the trusted executable](#compile-and-run-your-own-world) and [create and edit the counter](#create-the-counter) in the same PowerShell session. This sets `$bin` and `$world`; skip the direct run above.

Use a counter with **no previous run** if you want to see the initial catalog at step 0. If you already ran the direct exercise through step 3 or 4, [create and edit another counter](#create-the-counter) in a fresh directory. Opening the old directory verifies and keeps its existing head; it does not reset it.

~~~powershell
& $bin open "$world" --no-browser --json
~~~

Keep this shell running. `open` registers the rule in its own session, not in the built-in CLI catalog. Copy the `origin` field from the JSON row whose `type` is `listening`. In a second PowerShell, substitute that value and check the status:

~~~powershell
$origin = 'http://127.0.0.1:49152' # Replace with the origin from the listening row.
curl.exe -fsS "$origin/open-status.json"
~~~

Wait for revision 1 with an empty `error` before continuing. Fix and save any source error in that directory. The background `exam` report is advisory. List the session's worlds, then get a one-use token and advance `main`:

~~~powershell
curl.exe -fsS "$origin/v1/list"
$token = (curl.exe -fsS "$origin/v1/token" -H "Origin: $origin" -H 'X-Origin-Client: 1' | ConvertFrom-Json).token
$headers = @('-H', "Origin: $origin", '-H', "X-Origin-Token: $token", '-H', 'Content-Type: application/json')
'{"world":"pulse-counter","history":"main","to":3}' | curl.exe -fsS "$origin/v1/run" @headers --data-binary '@-'
$showUrl = "$origin/v1/show?world=pulse-counter&history=main&at=3"
curl.exe -fsS $showUrl
~~~

The fresh catalog lists `pulse-counter` and `main` at step 0. The separate `show` now verifies head 3, rate 3, total 8; note its `digest`. In your own session, use the catalog's world ID and the history you intend to advance. If the write fails, check the status and committed head before retrying, and get a fresh token for a new write. See the [local HTTP conventions](../reference/README.md#http-call-the-local-service).

With the session still open, remove the added `if` block and save. Check `/open-status.json` until it reports that the candidate cannot replay the existing history. During verification requests may briefly return HTTP 503; after the refusal, revision 1 is still installed and `curl.exe -fsS $showUrl` should still return verified head 3, total 8, and the same digest. Restore the block and save. The next compatible revision clears the error, and reading step 3 should still give the original digest. End the foreground session with **Ctrl+C**; the history stays on disk.

For the unmodified built-in world, see [workflows](../workflows/README.md) and the [command reference](../reference/README.md). For more on what verification establishes, see [replay and evidence](../replay/README.md).
