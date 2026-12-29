# ORIGIN

**Public reference · [Rights and permissions](LICENSE).** You may read these materials and view the official website. Before copying, building, running, testing, researching, modifying or distributing ORIGIN's original materials, obtain **prior written permission from dwgx**. This includes academic, internal and commercial use. [Third-party terms and earlier grants](NOTICE.md), rights under applicable law and platform rights remain in effect.

[Docs](docs/guide/README.md) · [Fieldbook: 12 results](docs/fieldbook/index.md) · [Download](https://github.com/origin-realm/origin/releases/tag/v0.8.0) · [Changelog](CHANGELOG.md)

ORIGIN is a local Go toolkit for running and replaying rule-based worlds. A *world* defines what a *resident* can observe, which actions it can try, and how the rules resolve each attempt. Use the command-line tool to check a saved run, branch it for comparison, or export a supported history. Go libraries let you use rules and calculations in your own programs.

- **Have a saved run?** [Verify the received history](docs/replay/README.md#verify-received-evidence-and-recover-without-changing-it) with a trusted build of the same revision. Ask for the complete record, including required parent histories, and get the expected bundle receipt or each history's latest saved step (its `head`) and digest through a separate trusted channel. A fresh run cannot verify an existing record.
- **New to ORIGIN?** [Run three steps and check the saved result](#first-five-minutes-make-a-history-and-check-it). You do not need a model, an account, a browser, or Node.js. If you want to see why a decision changed at step 7, run [the separate handoff comparison](#what-explains-the-decision-at-step-seven) afterward.

[White paper](docs/whitepaper/README.md) — what another investigator can check, change, and carry forward from a recorded experiment.

**The Catchment puzzle:** At step 7, the resident sees the same thing in two histories. In one it tries to collect water and is refused; in the other it rests, and the rules allow it. What changed if the observation did not?

<p align="center"><img src="docs/art/harbor.svg" width="320" alt="From one lock, a canal divides through wooded hills toward two harbors."></p>

**Get [ORIGIN v0.8.0](https://github.com/origin-realm/origin/releases/tag/v0.8.0)** · [Windows x64](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-windows-amd64.zip) · [Source for Windows and Linux](https://github.com/origin-realm/origin/releases/download/v0.8.0/origin-public-source.zip)

The instructions below are for authorized use only. If you have permission, unpack the source archive and open a shell at the root of the source tree, next to `go.mod`.

- **Checking a journal?** The [standalone Catchment program](hosts/catchment/README.md#run-it) and `origin-world` use different journals. [Identifying an older format](cmd/origin-replay/COMPATIBILITY.md) does not verify the run.
- **Changing a decision or rule?** [Replace one decision on a branch](docs/replay/README.md) or [write your own rule](docs/extend/README.md). The new history tests your change; it does not verify the original.
- **Sharing a built-in history that supports `carry`?** Send the complete export with the required parent records, and send the revision and expected verification values separately. [See what to compare in the Catchment example](#what-should-a-colleague-compare). For your own export use its actual world and histories, not the example's names and steps. This route does not package local Go worlds selected with `--trusted-author`; keep that world's matching source, declared data, and histories together.
- **Have your own measurements?** [Compare four CSVs](cmd/temperature-history/README.md#run-on-your-own-csvs): cell areas, a reference grid, and two candidate temperature grids for the same month. The [task guides and offline reference](docs/guide/README.md) have routes for other inputs.

[Documentation](docs/README.md) · [Architecture](ARCHITECTURE.md) · [API and command reference](docs/reference/README.md) · [Research notes](docs/research/README.md)

## First five minutes: make a history and check it

For an authorized build, start at the root of the complete source tree on **Windows or Linux**. You need only Go for this first check. The [single module](go.mod) declares Go 1.23; this guide uses Go 1.26.7. The first build may fetch dependencies and take longer than the run. The CLI can build on macOS, but this exercise uses a persistent journal backend available on Windows and Linux.

Use a local temporary directory **outside the checkout** where you can run programs. The later handoff check needs clean absolute paths with no symlinks or Windows reparse points. If your Windows temp directory or Linux `/tmp` does not qualify, substitute a suitable absolute directory in the first line.

Choose one block and keep the shell open. It builds the CLI, runs a new history through **step 3**, then starts a second process to check the record. Neither block runs the step-7 comparison.

**Windows · PowerShell**

~~~powershell
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-world-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work -ErrorAction Stop
$bin = Join-Path $work 'origin-world.exe'
$history = Join-Path $work 'history'
go -C cmd/origin-world build -mod=readonly -trimpath -buildvcs=false -o "$bin" .
if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
& $bin --json run --root "$history" --world catchment --history main --to 3
if ($LASTEXITCODE -ne 0) { throw 'Run failed' }
& $bin --json show --root "$history" --world catchment --history main
if ($LASTEXITCODE -ne 0) { throw 'Replay failed' }
~~~

**Linux · Bash**

~~~bash
if work=$(mktemp -d /tmp/origin-world.XXXXXXXX); then
  bin="$work/origin-world"
  history="$work/history"
  go -C cmd/origin-world build -mod=readonly -trimpath -buildvcs=false -o "$bin" . &&
    "$bin" --json run --root "$history" --world catchment --history main --to 3 &&
    "$bin" --json show --root "$history" --world catchment --history main
else
  printf '%s\n' 'Could not create a working directory' >&2
  false
fi
~~~

In the last JSON object, look for `type: "view"`, `head: 3`, `step: 3`, `verified: true`, and a `digest`. The second process reconstructed the three committed steps without adding a step. Verification does not establish who made the record or whether the rules describe the real world.

**Does replay call a model?** Built-in Catchment reruns local rules, not a remote model. Reading a history can still execute code. Before running someone else's rules or continuing a live experiment, [check which operations can repeat external work](docs/replay/README.md#does-replay-call-a-model-or-repeat-external-actions). For a compatible new supervised installation, [set up call budgeting](installation/README.md#before-the-first-provider-call) and save the initial position outside the world and budget directories before the first provider call. Ordinary calls are not counted automatically, and this ledger counts provider entries, not bills.

**Try to read a step you never ran.** Add `--at 4` to just the `show` command. Use the line for your shell:

~~~powershell
& $bin --json show --root "$history" --world catchment --history main --at 4
~~~

~~~bash
"$bin" --json show --root "$history" --world catchment --history main --at 4
~~~

Expect exit code `1`, `ok: false`, and `code: "invalid"`: step 4 is beyond the saved head. Remove `--at 4` and repeat. You should see head 3 and the same digest as before. If step 4 is readable or the digest changed, preserve the directory and [check which history you opened](docs/start/README.md) before advancing anything.

## What explains the decision at step seven?

In the same shell, run the [comparison script](scripts/check-backend.py) with Python 3. It creates its **own** histories; it does not extend the three-step example. Give it a directory that does not exist under the existing work directory. For a second run, choose a new directory name.

**PowerShell**

~~~powershell
python -B scripts/check-backend.py --bin "$bin" --work (Join-Path $work 'handoff-check')
~~~

**Bash**

~~~bash
python3 -B scripts/check-backend.py --bin "$bin" --work "$work/handoff-check"
~~~

The script adds a lesson from a verified donor to the learner branch at step 0. It checks that the first six action records and the observation just before action 7 match. What differs is the lesson available in memory:

| History | Attempt at step 7 | World response |
| --- | --- | --- |
| Original | Collect water | Denied |
| With the lesson | Rest | Granted |

Check the receipt, not just the table:

- `ok: true` and `step_7.same_percept: true` confirm the comparison. If the observations differed, they could explain the different choices.
- `recipient.head: 16` and `source_and_handoff_unchanged: true` confirm that the script verified and continued a separate copy while the original paths were unavailable, then found the source and export unchanged.

This establishes one changed decision under these rules, not that the resident survived longer or that a model learned anything. [Inspect the two records](docs/start/README.md) or [replace one decision and check the required source digest](docs/replay/README.md).

### What should a colleague compare?

For the comparison script's Catchment export, send the **entire** bundle at `handoff.path`, not the source history directory or `recipient.path`. The export contains the learner through step 7 and the required parent prefix; there is no donor directory or engine. Review what you send: the lesson record travels with the learner. The script advanced the separate recipient copy to step 16, so `recipient.digest` does **not** identify the step-7 export.

Use trusted builds of the same revision. Send that revision and the [bundle receipt digest](docs/start/README.md#check-a-whole-bundle-with-one-reference) separately through a trusted channel so the recipient can check the export against an independent reference.

If your builds lack the receipt flags, [check both histories manually](docs/start/README.md#verify-the-export-and-the-resumed-copy). On a fresh copy, point `show` at its `histories` directory without `--at`. Against the sender's separate record, match both verified heads and digests: `learner` at 7 **and** its parent `main` at 0. A longer parent can verify the same learner while disclosing more than intended. If any check fails, preserve the copy and do not continue it.

For a different built-in `carry` export, [check the actual world and each named history](docs/start/README.md) against that export's independent record. The example's history names and step numbers do not apply.

### What can I do with a colleague's work?

Keep the rules and tools that match the record. If your build lacks the needed command or profile, get a matching build rather than renaming the input.

**Two local Go worlds.** [Compare their histories](docs/extend/README.md#compare-independently-authored-worlds) only if you trust both sources: the reader runs each author's code. In the [counter experiment](docs/extend/README.md#branch-from-a-verified-parent), the total stays 4 at step 2 when the rate changes from 2 to 5. At step 3 the totals are 6 and 9. The rule accounts for those three points; aligning the histories by step is not an explanation.

**Saved observations, but no journal.** [Find intervals that meet your condition](analysis/sequence-rules/README.md) in verified `show` views. To [replace a Catchment decision](docs/replay/README.md) and recompute what follows, you need the underlying history.

**Two temperature simulations.** [Compare four CSVs of your own](cmd/temperature-history/README.md#run-on-your-own-csvs): cell areas, a reference grid, and two candidate grids for the same month. Choose a weighting before inspecting the scores, then change only the weighting on a branch to see whether the ranking changes. Without the raw grids you can still [check the saved comparison offline](cmd/temperature-history/real-case/README.md#check-the-saved-comparison-offline).

**No full source tree.** For an [offline temperature tool build](cmd/temperature-history/README.md#build-an-independent-consumer-offline), get the three Go source files separately. Ask for the [`research` package](cmd/origin-handoff/README.md#author-and-replay-a-research-world) for your target. Give the trusted unpacker both expected hashes (archive and inventory) from a separate trusted record. Use `host/source` as the local replacement in your Go module. The package supplies libraries, not observations, an executable, or a history. The hashes identify bytes, not authors.

**An unfinished reservoir task.** In [Tidewatch](cmd/tidewatch-operator/README.md), use the `reservoirwork` profile and keep the verified `operator.cut` outside the installation. Preparing a request grants nothing. Submit it, then continue with the new cut and grant ID. Each grant covers one paired phase. Use a fresh request ID and file for the second phase: the remaining count should fall from 2 to 1 to 0. After recovery, inspect the count again; recovery alone does not complete a phase.

## Change a rule without editing ORIGIN

In the [standalone Catchment walkthrough](docs/extend/README.md), change when it rains in **your copy of the host**. At moment 6, check that the changed rule grants collection and transfers two units. After the run closes, verify all 65 deeds from disk. This uses the standalone host's journal, not the CLI history above.

Or [call the Catchment API in Go](docs/reference/README.md#go-run-the-rule-without-a-journal) to get seven receipts without the CLI or a saved history. Use a separate module path for your project, point your ORIGIN dependency at the local source root, and keep ORIGIN's public import paths unchanged.

## Use a result, or try to disprove it

**Can an old finding change a new action?** The [Catchment fork](docs/start/README.md) checks a donor history and pins its lesson to a new branch. For a local task, [adopting a reviewed action](cmd/origin-world/entry/resident_suggestion.go) requires the matching current offer and the review record for that exact submission. Displaying a precedent does not adopt it.

**Did help make a difference?** [Bring a weather file and a plan](cmd/winter-lab/STUDY.md) to Winter Lab. After the run, use [`effects`](cmd/winter-lab/README.md) to compare the recorded plan with and without direct aid. A shared fire can waive the snow and wood requirement for water in Rules 1, but not Rules 2. The residents do not replan in this comparison.

**Can a policy notice a rule change?** [Run the tide experiment](docs/research/README.md#adaptive-memory-which-changes-can-the-policy-detect) to compare a fixed policy with memory versions 2 and 3. The runnable world keeps its rules fixed. A separate recorded result shows that a policy can detect repeated refusals and still miss a silent relaxation.

**A runnable calculation is not a validated Earth model.** [Compute a temperature difference from supplied areas](docs/reference/earth.md) or [inspect the recorded residuals](docs/research/README.md#earth-equation-checks-which-measurements-need-a-second-look). The review classified 220 measurements: 210 as `WITHIN LIMIT`, eight as `KNOWN RED` (outside tolerance), and two as `UNVERIFIED`. The two unverified results matched numerically but still needed independent confirmation. Another 82 historical comparisons were not repeated or counted as passes.

## Where to go next

For built-in worlds use `list`, `run` / `stop`, `show` / `compare`, and `fork` / `carry`. Use `show` to check a built-in history; `verify` is for an explicitly selected local `task-v1` rule. With `--json`, read one object per line and check the exit code.

| Guide | What to know before you start |
| --- | --- |
| [Run a Go world without a server](docs/extend/README.md#run-and-verify-without-a-server) | `--trusted-author` runs local Go code without a sandbox. |
| [CLI and loopback API](docs/reference/README.md) | `serve` runs locally, not as a hosted service. |
| [Check a Cistern declaration with two rosters](docs/cistern/README.md) | `sanctify-aion` checks roster fit; it does not run a host or verify a journal. |
| [Identify older ledgers](cmd/origin-replay/) | `compat` without an output path is read-only. Format recognition cannot certify origin or replay. |
| [Keep submissions and reviews with Oh](docs/workflows/README.md) | Its ledger can reject a stale review link rather than open a replacement submission. |
| [Check a counter-machine certificate](docs/research/counter.md) | Finding no certificate leaves the question open. |
| [Use Earth algorithms in Go](docs/reference/earth.md) | Supply areas for temperature diagnostics or face fluxes for dry air or water vapor. No Earth dataset or forecast is included. |
| [Save and restore a transport checkpoint](world/earth/weather/dyn/TRANSPORT-SESSION.md#portable-checkpoints) | A report of whole kilograms omits the fractional carry. |
| [Intersect measurement bounds](docs/reference/quantity-intersection.md) | Use one unit and check which inputs set the limits. Invalid or incomparable inputs do not establish a contradiction. |

The standalone programs below use their own journals, **not** the histories of worlds installed in `origin-world`.

- [Ask another source to choose the next Catchment action](hosts/catchment/README.md#change-the-source-of-one-untouched-decision) through standard input, not `origin-world connect`.
- [Run and verify Cell](hosts/cell/README.md#run-and-verify) to follow a sensing experiment.
- [Resume a saved Cistern decision](docs/workflows/README.md#cistern-resume-a-saved-decision) without a new provider call. The scripted exercise needs no external provider.

Run `origin-world help` for the command list. To repeat [the handoff comparison](#what-explains-the-decision-at-step-seven), keep the same executable and use a new output directory. To check somebody else's result, use the records they sent rather than starting a new run.

[Backend guide](docs/BACKEND.md) · [API reference](docs/reference/README.md) · [License](LICENSE) · [Third-party notices](NOTICE.md)

Copyright (c) 2026 dwgx. All rights reserved. See [LICENSE](LICENSE) for the full terms. To request permission, open a [licensing inquiry](https://github.com/origin-realm/origin/issues) naming the version, intended use and intended users. Issues are public; omit confidential information. A request is not permission.
