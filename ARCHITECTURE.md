# ORIGIN backend architecture

[Quickstart](README.md) · [Documentation](docs/README.md) · [Backend interfaces](docs/reference/README.md)

An action can be **denied and still committed**. A resident proposes an action; the world rules settle it; the timeline records the result. The view is generated from the verified record, not from the writer's in-memory state. To investigate a choice, a ruling, or a missing record, start in the layer responsible for it.

## Follow one action into the record

The [Catchment handoff check](docs/start/README.md) makes a history named `main` in which the keeper tries to collect water at step 7. The world denies the action and the step commits normally.

| Stage | What to inspect | Where to look |
| --- | --- | --- |
| Select the world | The CLI validates the request and selects the compiled Catchment program. The world defines the initial state, allowed changes, and view. Its adapter supplies the writer and a fresh rule instance for replay. | [CLI entry point](cmd/origin-world/main.go), [shared command table](cmd/origin-world/entry/commands.go), [installed registry](cmd/origin-world/packs/installed.go), [Catchment adapter](cmd/origin-world/packs/catchment/writer.go) |
| Explain the choice | The keeper's policy sees its current percept and the memory it is given, not the historian's view. To explain why it chose `collect`, inspect those inputs and the policy. | [Policy](worldpack/catchment/policy.go), [bounded resident recall](nous/memory/), [resident attempts](nous/resident/) |
| Explain the ruling | The hosted runtime submits the proposal to the water rules. Collection can fail for lack of store or effort, or if the transfer would exceed reserve capacity. The receipt distinguishes the choice from the outcome. | [Step execution](worldpack/catchment/execution.go), [water rules](worldpack/catchment/law.go) |
| Check the commit | The writer marks the old boundary pending, writes and syncs the native records, then publishes the new cut. That cut makes the step authoritative. An ordinary input of `{}` means no explicit override, not no action. | [Timeline writer and commit](worldpack/timeline/ledger.go), [cut and ownership](worldpack/timeline/storage.go), [native journal](chronos/) |
| Read the result | A fresh `show` re-executes the rules from genesis, checks the committed bytes, native events and checkpoints, and checks the required parent dependency for a branch. Only then does it project the response. | [Timeline replay](worldpack/timeline/branch.go), [Catchment replay adapter](cmd/origin-world/packs/catchment/replay.go), [JSON projection](cmd/origin-world/entry/read.go) |

Use the `handoff-check/source` library created by the [walkthrough](docs/start/README.md) as `<sample-root>`. With the built binary, run `origin-world --json show --root <sample-root> --world catchment --history main --at 7 --from 7 --to 7`. The record files are under `<sample-root>/catchment/main/`. In the normal `type: "view"` row, expect `verified: true`, `head: 16`, `step: 7`, `state.choice: "collect"`, and `state.outcome: "denied"`.

Read `head` as the last committed step and `step` as the state you requested. `position` addresses a native record: a fork can add records without advancing the world clock. `digest` identifies the whole verified history, not just step 7. An invalid request, such as a read outside the committed range, returns a CLI error; it is not a denied action in the world.

## Reuse the Go API

To calculate without opening a journal, call `catchment.NewExperimentConfig("current", catchment.PolicyAdaptive)`, then `catchment.ExperimentPrefix(ctx, config, 7)`. Check both errors. This uses the [Catchment rule package](worldpack/catchment/) without writing a CLI history or importing a donor lesson.

To embed a realm in Go, see the [hosted-values host implementation](hosts/hosted-values/): [genesis](genesis/) loads the declarations and [kernel](kernel/) binds the host implementations and runs the realm. The [standalone host walkthrough](docs/extend/README.md) shows how to copy a host into another module. Standalone Catchment shares the water rules; its journal is not an installed-world timeline.

To call an existing run authority from an adapter, use the typed Go/JSON contract in [Bridge V1](bridge/v1/). It does not implement the authority, verify a native journal by decoding it, or mount routes in the loopback service. See [how to connect an adapter to an authority you already have](docs/guide/runtime/bridge-and-abi.md#connect-an-adapter-to-an-authority-you-already-have).

The runtime, commands, and hosts share one module, declared in [the root go.mod](go.mod). In a separate module, import exported packages under `github.com/origin-realm/origin` and depend on a source version you can access. To build against a local checkout, point a `replace` in your own module at that checkout's root. Packages under `internal/` are not an external API.

## Branch, replace an input, or carry a record

- **Ordinary fork.** `fork --at N` takes the parent prefix after `N` completed steps and applies a change the world admits at that cut. `run --to N` and `fork --to N` set absolute target steps. `compare` reports through the common range; deltas are the other history minus the selected one. `first` and `first_event` locate differences in projected state and native records. A fork record can differ before any action does.
- **Borrow a lesson.** The check forks `learner` from `main` at step 0 and derives a lesson from a separate completed `donor`. [Lesson binding](cmd/origin-world/packs/catchment/lesson.go) verifies the donor and binds its digest; ordinary `--change` cannot inject the lesson. The fork records `lesson_source_root`, but its parent is `main`. Their first six actions and step-7 observation match. With the lesson, the keeper chooses `rest` and the world grants it. That shows a changed choice under these conditions, not improved survival.
- **Replace one input.** In the [replacement experiment](docs/replay/README.md), take both the alternative and the endpoint's `source_digest` from `actions` for the exact range. The endpoint is the final source step you selected, not the fork point and not necessarily the current head. With `fork --replace-input` and `--source-digest`, a mismatch is refused before the child is created. The whole-history `digest` from `show --at N` is not a prefix selector. Reapplying eligible recorded inputs after the replacement may produce different actions.
- **Carry a history.** `carry --references-only --allow-parent <name>` can export a supported installed history with explicitly selected parent dependencies. The Catchment export keeps `learner` through step 7 and `main` through the step-0 fork. It needs no donor directory because the lesson is already recorded. [Carry publication](cmd/origin-world/entry/carry_world.go) preserves the record bytes, including inputs; it does not redact them or include the engine, models, unrelated histories, or work ledgers. Use a trusted build of the same source version to verify each expected head and digest against the export's `histories` directory. Resume only a separate copy.

## What to trust

**Start with the runner that owns the record.** Use built-in `show` for installed Catchment. Use the standalone runner for a standalone journal. The separate CLI `verify` command is for [explicitly selected local `task-v1` rules](docs/extend/task-v1.md); it is not a general history reader. These paths execute matching rules. A [trusted Go rule](docs/extend/README.md) can run code with the host process's permissions during verification, unlike the restricted Starlark evaluator. See [what each replay executes](docs/replay/README.md#does-replay-call-a-model-or-repeat-external-actions).

**Know what the record establishes.** The local build and selected rule are inputs to verification. Replay checks that the record follows them and that the required dependencies match. It does not authenticate the sender, establish that you received the intended or latest history, validate the world's science, or recover unrecorded observations and private reasoning. Check the head and digest against independently obtained expectations. CLI and HTTP projections are not portable journals. Catchment's bounded recall runs locally: it is not an external model or a shared memory service.

**Choose external supervision before the first provider call.** A [compiled installation](installation/README.md) runs a JSON plan against offers already compiled into a trusted Go program. JSON cannot add law, callbacks, or credentials. `RunPlanned` and `ExpectedCuts` do not keep a provider call ledger. If you need to check both world and call-ledger progress against independently saved evidence, choose [the separate call-budgeted supervision path](installation/callbudget/README.md#enroll-a-new-world) before provider setup can make the first call. It requires a fixed roster, synchronous providers, and no operating services or work grants. Save the initial position (P0) outside both stores before advancing, then keep each new position there. You cannot reconstruct earlier calls by enrolling after the fact. The guard counts provider entries, not tokens or money; it neither guarantees exactly-once delivery nor controls provider-internal retries.

**Keep the HTTP boundary local.** `origin-world --json serve --root <directory> --port 0` advertises a read-only catalog URL, not a read-only service. `GET /v1/commands` lists the shared HTTP commands. The service binds to IPv4 loopback. Its [handler](cmd/origin-world/entry/http.go) checks Host and Origin and requires a short-lived single-use token for mutations. This is not multi-user authentication. The build serves no browser or desktop UI. The reserved `origin-world connect` command does not invoke model providers or bill for calls.

**Do not substitute another kind of ledger.** [`oh`](cmd/oh/) records work submissions and reviews separately. A generated review command binds to the selected pending submission and refuses to open a replacement. Use [`origin-replay` compatibility](cmd/origin-replay/COMPATIBILITY.md) to check what older formats can be inspected. Recognizing a legacy Ignite v1 ledger does not replay it or make it compatible with the newer `offline-v1` format.

## Persistence and recovery

A native timeline stores `history.jsonl` and the commit marker `cut.json`. The marker's `position`, `bytes`, and `prefix_root` bind the committed extent and digest. OS-backed ownership uses `owner.lock`. A complete-looking record past the cut is not a commit, and an error from the command or stream does not mean no cut was published.

1. If the history is busy, let the writer stop before verifying or forking. Do not remove the lock file to force access. Preserve the stopped files and the required parent histories; diagnose on a separate copy.
2. Check the verified head. Normal `show` does not repair the cut or admit an extra tail. On a writable copy of a modern built-in history, `run` with the matching rule can resume an interrupted append after replaying the retained prefix and archiving an admissible uncommitted tail. `--to` is still an absolute target and can commit more steps. Check the copy again with a fresh `show`. See the [recovery guide](worldpack/timeline/recovery.md) for the checked Go path and the [lower-level recovery function](worldpack/timeline/recover.go), which does not run the world rule.
3. If committed bytes differ, the journal is truncated inside its committed extent, or a required parent is missing or does not match, obtain an intact copy and the matching dependencies. Verify the expected head and digest before continuing on a separate copy. Do not edit the marker, accept a shorter prefix as the same record, or treat a damage diagnostic as a repair.

Persistent histories have journal ownership backends on Windows and Linux; there is no unlocked fallback for macOS. A carried branch backs up only the selected record and dependencies, not the source tree or the full history library.

## Checks that cover these boundaries

| Check | What it asserts |
| --- | --- |
| [Catchment CLI handoff](scripts/check-backend.py) | Reopen at step 3 and continue. Compare the step-7 choices under the same observation. Replay the exported learner and parent prefix, then resume a relocated copy to step 16 while the source and export are unavailable. Check the source and export bytes against their snapshots. |
| [Branch from a verified parent](docs/extend/README.md#branch-from-a-verified-parent) | Pin a Go counter branch to a verified parent digest. Compare the first change in public state with the first change in the running total. |
| [Interrupted native publication](worldpack/timeline/recovery.md) and [local HTTP](docs/reference/README.md#http-call-the-local-service) | Distinguish damage inside the committed prefix from an incomplete tail. For a live reader, use the actual loopback endpoint, not a browser page. |

Start with the [three-step readback](README.md#first-five-minutes-make-a-history-and-check-it). For a separate Go calculation that needs no timeline, see the [Earth numerical methods](docs/reference/earth.md).
