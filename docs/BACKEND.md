# ORIGIN backend handbook

[Source quickstart](../README.md) · [Documentation index](README.md)

Use this handbook when you want to read an existing journal, build your own comparison, or call the backend from another program. The commands use the standalone headless CLI; they don't require the browser shell, Node.js, a model, or an account.

## Where do I start?

| What you have | What to use |
| --- | --- |
| The full source checkout | [Build, run to step 3, and reopen the history](../README.md). Keep `$work`, `$bin` and `$history` from that session. |
| A Catchment history at step 3 | [Make a donor and verify a lesson-bearing fork](#how-do-i-build-the-step-7-comparison). |
| A check receipt or an exported history | [Read the automated check](start/README.md) or [verify and resume a copy](#how-do-i-verify-and-resume-a-received-copy). |
| A ledger from an older format | [Read the compatibility contract](../cmd/origin-replay/COMPATIBILITY.md). It is not an installed-world history. |
| A program that needs to call ORIGIN | [Choose the CLI, HTTP, Go or a bridge](reference/README.md). |

Run source commands from the root of a complete local source tree. If your source archive places the full tree inside a `source/` directory, start there. The CLI, libraries and standalone hosts are packages in one Go module. Its [root `go.mod`](../go.mod) declares Go 1.23; use Go 1.26.7 for the documented setup. Keep binaries, histories and exports outside the checkout. Windows and Linux have the persistent journal backend used here. The CLI can build on macOS, but these steps cannot write a persistent journal there.

If you already have the matching standalone executable, you can use its absolute path as `$bin` and skip the build. On Windows choose `origin-world.exe`, not the desktop `ORIGIN.exe`. The CLI commands don't need Go or Python after building; the handoff check separately needs Python 3 and its script from the matching source. The source links here are for the full tree.

The first build may fetch pinned third-party dependencies. For a later disconnected CLI build, prepare the module cache from the source root while you still have network access:

~~~sh
go mod download go.starlark.net golang.org/x/sys
~~~

For a first check, [build the CLI and read a three-step history](../README.md#first-five-minutes-make-a-history-and-check-it). For a comparison you can hand to someone else, [create a separate export and check it in a fresh process](start/README.md#run-the-handoff-check).

## How do I read a history without advancing it?

For the built-in worlds, use `show`. The three-step Catchment run from the quickstart should return a `type: "view"` row with `verified: true`, `head: 3`, `step: 3`, and a whole-history `digest`. A separate process replayed the committed inputs under the installed rule. This is not a third-party signature or proof of who sent the files.

`--at` selects a point to display; it does not rewind the journal or change what the whole-history digest covers. The separate `verify` command does not verify built-in Catchment; it is used for cases such as replay under an explicitly selected trusted local [`task-v1` rule](reference/README.md#when-you-need-a-rule-or-a-value-reader-instead). To switch worlds, list the installed worlds with `list --json --root` and your existing absolute history root, then explicitly select `--world`, `--root` and `--history` on the commands that use them.

`--json` writes one object per line. Check the exit status and inspect the error row's `code`, `message` and `next` when a request fails. A successful view can contain an action with `outcome: "denied"`: that is a world result, not a CLI failure.

## How do I build the step-7 comparison?

The [quickstart's handoff check](../README.md) runs this comparison in its own new workspace. To see the inputs directly, use the separate three-step history at `$history`, not the check's `source` directory, which already has `donor` and `learner`. Extend `main` to its last step, fork a baseline donor from step 0, and verify the donor before using its digest.

PowerShell 7.3+:

~~~powershell
& $bin run --json --root "$history" --world catchment --history main --to 16
if ($LASTEXITCODE -ne 0) { throw 'Could not finish main' }
& $bin fork --json --root "$history" --world catchment --history main --at 0 --name donor --change '{"policy":"baseline"}' --to 16
if ($LASTEXITCODE -ne 0) { throw 'Could not finish donor' }
$donor = & $bin show --json --root "$history" --world catchment --history donor | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $donor.verified -ne $true -or $donor.head -ne 16 -or -not $donor.digest) {
    throw 'Expected a verified, complete donor at step 16'
}
& $bin fork --json --root "$history" --world catchment --history main --at 0 --name learner --lesson-from donor --lesson-digest $donor.digest --to 7
if ($LASTEXITCODE -ne 0) { throw 'Could not finish the learner branch' }
& $bin show --json --root "$history" --world catchment --history main --at 7 --from 1 --to 7
& $bin show --json --root "$history" --world catchment --history learner --at 7 --from 1 --to 7
& $bin compare --json --root "$history" --world catchment --history main --other learner
~~~

In Bash, invoke `"$bin"` instead of `& $bin`. Run the donor's `show` without the PowerShell pipeline, check `verified: true` and `head: 16`, and pass the actual `digest` as the argument to `--lesson-digest`. Run each next command only after the previous one succeeds. `--to` is a target step, not a count of extra steps.

Both branches have `main` as their direct parent. The learner uses the same default `adaptive` policy and rain profile as `main`; it borrows a lesson from `donor`, not the donor's world state, action schedule or model weights. The lesson selector requires a verified, completed history in the same library, at step 0 of the new branch. It cannot be combined with a manual change or input override.

Read the output in this order:

1. In `events[].details`, compare the first six actions and outcomes. For the seventh pre-action observation, compare `state.receipt.memory.experiment.actions[6].percept` in the two views. The first six action records and the seventh observation must match across the two histories. The projected `state.perspective.actors[].seen` also displays what the resident saw.
2. At step 7, `main` has `state.choice: "collect"` and `state.outcome: "denied"`; `learner` has `"rest"` and `"granted"`, with `state.handoff_changed_choice: true`. Run `show --at 0` for `learner` to check that the fork event's `lesson_source_root` matches the donor's digest. This explains one decision under these inputs, not a general improvement.
3. In `compare`, `comparisons[0].through` is 7. In its step-7 row, `delta.collect_denials` is `-1` because the delta is learner minus main. `first: 0` and `first_event: 0` mean the state and history records already differ at the fork, not that the residents took different actions then. The histories still have heads 16 and 7.

For an automated check, use `python -B scripts/check-backend.py --bin "$bin" --work (Join-Path $work 'handoff-check')` from the checkout root, or `python3 -B scripts/check-backend.py --bin "$bin" --work "$work/handoff-check"` in Bash. Both arguments must be clean absolute paths that do not traverse links; the work directory must not yet exist, and its parent must exist. The script does not build the CLI. It reopens, branches, compares and verifies, then resumes a copy with the original paths unavailable. Success has exit status 0 and fields `ok: true`, `step_7.same_percept: true`, `recipient.head: 16` and `source_and_handoff_unchanged: true`. If the check fails, keep the workspace and diagnostic; for a fresh check choose a new `--work` rather than overwriting that evidence.

## How do I verify and resume a received copy?

If you made the manual branch above, export the learner at its current head and explicitly allow the needed parent:

~~~powershell
& $bin carry --json --world catchment --root "$history" --history learner --references-only --allow-parent main --out "$work/manual-handoff"
~~~

Copy the whole directory at the resulting `path`, not just the learner's journal. This export includes `learner` to step 7 and `main` only through the step-0 fork. It does not include the donor directory, the rest of `main`, a work ledger, or a runnable engine. `--references-only` does **not** redact the records: the learner retains evidence of the loan. Inspect the bytes and the recipient's access before sharing.

Use a trusted build of the same source revision on the receiving OS. Preserve the original export and set `$receivedRoot` to the absolute path of the **copy's** `histories` directory:

~~~powershell
& $bin show --json --root "$receivedRoot" --world catchment --history learner
& $bin show --json --root "$receivedRoot" --world catchment --history main
~~~

Confirm that both views report `verified: true`, that the learner has head 7 and the parent head 0, and that each digest matches the sender's separately supplied receipt. In a manual `carry` receipt, look up each digest by name in `histories`. In the automated check receipt, use `handoff.learner_digest` for the exported learner at step 7 and `handoff.parent_digest` for the exported `main` prefix at step 0. The check's `recipient.digest` is for the learner after resuming to step 16, not the export.

Only after those checks should you resume the learner in your copy:

~~~powershell
& $bin run --json --root "$receivedRoot" --world catchment --history learner --to 16
& $bin show --json --root "$receivedRoot" --world catchment --history learner
~~~

Expect a verified learner at head 16. This copy cannot show the parent's step 7, which was not carried. If a history is busy or a write was interrupted, use `list` on the intended root and check the committed head with `show` once the writer stops; do not assume a stopped command committed nothing. If a head or digest differs, keep the received copy and check the build, root and parent prefix. If replay fails, obtain the missing unmodified records or restore a verified backup; do not repair the comparison by editing or resealing a journal. See [evidence and recovery](replay/README.md#verify-received-evidence-and-recover-without-changing-it).

## How do I call or change the backend?

| What to change or reuse | Where it lives |
| --- | --- |
| World controls, actions and views | The [Catchment declaration](../cmd/origin-world/packs/catchment/world.json) lists controls and measures. The [adapter](../cmd/origin-world/packs/catchment/world.go) constructs a [`pack.World`](../worldpack/pack/pack.go) and the [installed registry](../cmd/origin-world/packs/installed.go) selects it. |
| What the resident learns from | The [policy](../worldpack/catchment/policy.go) reads authorized observations and experience. The [experiment runner](../worldpack/catchment/execution.go) applies the rules; the [lesson adapter](../cmd/origin-world/packs/catchment/lesson.go) binds the verified donor input to a replayable fork. |
| Command dispatch, verification and handoff | [Dispatch](../cmd/origin-world/entry/entry.go) selects the world and operation; [readback](../cmd/origin-world/entry/read.go) builds views and comparisons. [`timeline.Session`](../worldpack/timeline/session.go) checks rule replay, and [lineage capture](../worldpack/timeline/committed_lineage.go) checks the selected parent chain. |

**Reuse the rules in Go.** [Run this seven-receipt program](reference/README.md#go-run-the-rule-without-a-journal). Import `github.com/origin-realm/origin/worldpack/catchment` from the same local source tree. Call `catchment.NewExperimentConfig("current", catchment.PolicyAdaptive)`, check the error, pass the config to `catchment.ExperimentPrefix(ctx, config, 7)`, and check its error too. The result's `Receipts` give you `Proposed`, `Outcome` and `Public`. This runs the rules in memory. It neither writes a persistent `origin-world` history nor imports the donor above.

**Run a separate Go host.** The [standalone Catchment host](../hosts/catchment/README.md) is a package in the root module. It uses the same rules and its own persistent format. Its journals are not interchangeable with `origin-world` histories. From the source root:

~~~powershell
$realm = Join-Path $work 'realm-catchment'
go run -mod=readonly ./hosts/catchment/cmd/catchment experiment-new -out "$realm" -profile current -policy adaptive
go run -mod=readonly ./hosts/catchment/cmd/catchment experiment-run -out "$realm"
go run -mod=readonly ./hosts/catchment/cmd/catchment experiment-verify -out "$realm"
~~~

Check for `verified` and `provider_route=disabled`. If you already have a matching standalone `catchment` binary, it takes the same arguments. The host guide also shows how to restart from a saved proposal or compare rain profiles.

**Modify the host in an independent project.** [Generate and build your own Catchment host](extend/README.md#run-the-original-schedule) from the local tree. The generator creates a distinct module and sets up its self-imports and local ORIGIN dependency. Keep the source root in place, edit the generated rain rule, then compare two new journals.

**Call the local HTTP interface.** With the executable and absolute history root from the quickstart, run `& $bin serve --json --root "$history" --port 0` in PowerShell. In Bash, replace `& $bin` with `"$bin"`. GET the catalog at the returned `listening.url`. It is loopback-only; the [handler](../cmd/origin-world/entry/http.go) and [command table](../cmd/origin-world/entry/commands.go) retain Host, Origin and write-token checks. The [HTTP examples](reference/README.md#http-call-the-local-service) show a read, a write and what to check before retrying. Use the CLI for `carry` and the lesson selectors. Headless builds have no HTML shell, Windows drag and drop, or native review window.

**Read an existing Windows shared work ledger.** If the program directory already has the matching `oh.exe` and a `work-scope.txt` file configured with `shared:`, run `& $bin open --shared-work --json` in PowerShell. GET its returned `listening.url` with the exact `headers.Origin` from that receipt as the `Origin` header. Do not substitute a different receipt's origin or the author-world address; the header is not a write token. This is not a way to configure a ledger or grant access to one.

**Inspect a different kind of record.** For a supported historical ledger, `origin-replay compat -ledger "<absolute-legacy-ledger-path>" -text` inspects it without writing. Read the [compatibility contract](../cmd/origin-replay/COMPATIBILITY.md) before interpreting the result; a recognizable record or a partial result is not a native replay. [Oh](../cmd/oh/README.md) handles work items, submissions and reviews, not world history. The [counter laboratory](../lab00/counter/README.md) runs counters and checks certificates.
