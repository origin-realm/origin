# Backend interfaces

Choose an interface by what you need to preserve. A Go calculation returns receipts without opening a journal. The CLI and loopback HTTP service work with world histories; the examples below use an installed world. The CLI can also run and read a [locally authored Go world](../extend/README.md#compile-and-run-your-own-world) with `--trusted-author`. It executes local Go code, not a sandboxed rule. Bridge V1 serves a different boundary: an adapter calling an existing run authority.

| Task | Interface |
| --- | --- |
| Read, advance, fork, or carry a persistent history | [CLI](#cli-read-a-committed-refusal) |
| Read or advance the same installed world from another local process | [Loopback HTTP](#http-call-the-local-service) |
| Run Catchment rules in a Go program without persisting a history | [Catchment Go package](#go-run-the-rule-without-a-journal) |
| Implement an adapter for an existing run authority | [Bridge V1](#bridge-v1-bind-an-authority-not-an-http-route) |

## CLI: read a committed refusal

First [run the Catchment handoff check](../start/README.md#run-the-handoff-check) if you have not already. Keep its `$bin` and `$work`. The check creates `handoff-check/source`, where `main` reaches step 16 with `current` rain and the `adaptive` policy. The quickstart's separate `$history` is a three-step smoke run; leave it unchanged.

~~~powershell
$source = Join-Path $work 'handoff-check/source'
& $bin --json show --root "$source" --world catchment --history main --at 7
~~~

~~~bash
source="$work/handoff-check/source"
"$bin" --json show --root "$source" --world catchment --history main --at 7
~~~

In later Bash commands, use `"$bin"` in place of `& $bin`. With `--json`, the CLI emits one JSON object per line. The example returns a `view` row with `ok: true`, `verified: true`, `step: 7`, and `head: 16`. The `digest` identifies the entire verified history; `--at` selects a view without rewinding it. A `position` is a record position in the journal, not a simulation step.

The row describes a **successful read of a refused action**:

| Field | Value |
| --- | --- |
| `state.choice` | `collect` |
| `state.outcome` | `denied` |
| `state.reason` | `precondition-unsatisfied` |

The step event's `details` records the same choice and outcome. In `state.receipt`, `moment: 6` identifies this action because rule moments start at zero. The [Catchment adapter](../../cmd/origin-world/packs/catchment/world.go) projects this receipt. The [collect rule](../../worldpack/catchment/law.go) returns that reason when there is too little effort or stored water, or when adding the water would exceed reserve capacity. That code does not identify which precondition failed.

Compare that result with a **rejected command**:

~~~powershell
& $bin --json run --root "$source" --world catchment --history main --to 17
~~~

The command exits with status 1 and emits `type: "error"`, `ok: false`, and `code: "invalid"`. Read `message` and `next` for diagnostics; use `type` and `code` in program logic, not the wording. The [installed declaration](../../cmd/origin-world/packs/catchment/world.json) permits steps 0 through 16, and the [dispatcher](../../cmd/origin-world/entry/entry.go) rejects the target before advancing. `--to` selects an absolute step, not a number of additional steps.

For `busy` or `history`, check the root, world, and selected history with `list`; use `show` to read the committed boundary. An interrupted command may have committed some steps. If verification fails, preserve the original rather than attempting to repair it in place. For a lesson-bearing fork and portable copy, see [Replay, fork, and carry](../replay/README.md).

For Go hosts recovering a native timeline or restoring a saved tail, see [Interrupted native timeline publication](../../worldpack/timeline/recovery.md).

## HTTP: call the local service

Run the following with the same headless binary and the handoff check's `$source` from above. The process listens until stopped; send requests from a second terminal.

~~~powershell
& $bin --json serve --root "$source" --port 0
~~~

The [loopback server](../../cmd/origin-world/entry/http.go) binds only to IPv4 loopback (`127.0.0.1`); port 0 asks the system to choose a port. In the startup `listening` row, `address` is the API base (`http://127.0.0.1:<port>/v1/`), `origin` is the configured origin (the listening origin by default), and `url` is the full read-only catalog endpoint (`address` plus `list`). If the row supplies `headers`, use them when requesting that catalog. Check that the catalog response is JSON. The default browser routes return 404; this service does not serve a user interface. The local token is not user authentication for a remote deployment.

Use the actual port from startup in place of `49152`. The following request reads the same committed refusal as the CLI.

~~~http
GET /v1/show?world=catchment&history=main&at=7 HTTP/1.1
Host: 127.0.0.1:49152
~~~

Ordinary reads need no `Origin` header. Request `GET /v1/commands` for the shared commands and argument types; HTTP paths use canonical command names, not CLI aliases. A read query key can appear only once. Responses are newline-delimited JSON (`application/x-ndjson`), not JSON arrays.

To write, first send `GET /v1/token` with `Origin: http://127.0.0.1:49152` and `X-Origin-Client: 1`. Extract the `token` field from the `token` row. Use the same origin and the token in the following request. The token expires after one minute and validating the body comes **after** consuming it.

~~~http
POST /v1/run HTTP/1.1
Host: 127.0.0.1:49152
Origin: http://127.0.0.1:49152
Content-Type: application/json
X-Origin-Token: <token from GET>

{"world":"catchment","history":"api-example","to":7}
~~~

Let your HTTP client set the content length. Send exactly one JSON object, at most 64 KiB, with no query parameters, duplicate keys, unknown fields, or `null` arguments. On a fresh `api-example` history, this emits seven `step` rows and an `end` row with `step: 7` and `reason: "reached"`. Read it back with `show?world=catchment&history=api-example` to confirm the saved head. Use a new name if you want to repeat the seven-step run.

An HTTP 403 with `code: "denied"` is not a world's refusal. Check the request host, origin, and token. Read the entire response, even on HTTP 200: an `error` row after a `step`, or a stream that ends without an `end` row, calls for reading the saved head before retrying.

See the [HTTP handler](../../cmd/origin-world/entry/http.go) and its [command table](../../cmd/origin-world/entry/commands.go). The [portable handoff check](../../scripts/check-backend.py) exercises the CLI, not HTTP. `carry`, `--lesson-from`, and `--lesson-digest` are CLI features, not arguments on this service. The reserved shared `connect` command neither connects to a model nor starts billing.

## Go: run the rule without a journal

Import `github.com/origin-realm/origin/worldpack/catchment` to calculate a short sequence in memory. This is the same library the standalone Catchment host uses; you do not need to start the host, create a journal or load a lesson.

Save this program as `catchment-read.go` **beside** the ORIGIN source directory, in a writable parent directory. Use a fresh filename and adjust the command if necessary. Run it from the ORIGIN root so Go uses the local module.

~~~go
package main

import (
	"context"
	"fmt"

	"github.com/origin-realm/origin/worldpack/catchment"
)

func main() {
	config, err := catchment.NewExperimentConfig("current", catchment.PolicyAdaptive)
	if err != nil {
		panic(err)
	}
	result, err := catchment.ExperimentPrefix(context.Background(), config, 7)
	if err != nil {
		panic(err)
	}

	last := result.Receipts[len(result.Receipts)-1]
	fmt.Printf("receipts: %d\n", len(result.Receipts))
	fmt.Printf("moment %d: %s/%s (%s)\n", last.Moment, last.Proposed, last.Outcome, last.Reason)
}
~~~

~~~sh
go run -mod=readonly ../catchment-read.go
~~~

Expected output:

~~~text
receipts: 7
moment 6: collect/denied (precondition-unsatisfied)
~~~

The program runs the `current` rain configuration with `PolicyAdaptive`. The seventh receipt has zero-based `Moment` 6, corresponding to the CLI's one-based step 7. Change the final argument of `ExperimentPrefix` to 6 and compare the last receipt before the denial. To change the rain schedule rather than the length of the run, [generate a standalone host in its own module](../extend/README.md#change-when-it-rains-in-catchment). The generated module points its ORIGIN dependency at your local source tree.

Read `Proposed`, `Outcome`, `Reason`, and `Public` from the receipt. The `Public` snapshot is the state after the action, not the observation that preceded the choice. An `error` means the calculation failed; `Outcome == "denied"` is a successfully calculated world result. See the [experiment config](../../worldpack/catchment/experiment.go) and [execution types and bounds](../../worldpack/catchment/execution.go).

To replace the chooser instead of the rule, use an installed local decision seat where one is wired in. [`pack.LocalDecisionSeat`](../../worldpack/pack/local_decision.go) belongs to the compiled program, not its world JSON. `Question` projects choices at a verified cut; `LocalChoice.Record` encodes a valid reply. The [host](../../cmd/origin-world/entry/local_decision.go) verifies the selected history and commits under the same rule. Catchment [wires in a seat](../../cmd/origin-world/packs/catchment/local_decision.go) that [takes one offered action](../../cmd/origin-world/packs/catchment/decision.go), for example `{"choice":"inspect"}` when `inspect` is listed. It neither hot-loads a rule nor gives the chooser direct state writes. For a model provider and an already recorded attempt, see the separate [Cistern handoff](../workflows/README.md).

## Bridge V1: bind an authority, not an HTTP route

[`bridge/v1`](../../bridge/v1/types.go) defines the Go `RunAuthority` interface plus wire types and codecs. The [state request wire format](../../bridge/v1/request.go) uses `v: "origin.run.state/1"` and top-level `world_id` and `run_id`. The [state report](../../bridge/v1/response.go) uses `v: "origin.run.state-report/1"`, including `status`, `writer_epoch`, and a nullable `head` anchor. Note the distinction between Go structs and wire serialization: wire counters are normalized decimal strings, and the create request does not yet have a run ID. Pass the opaque `Auth` and `Writer` capability values to authority calls, not in serialized request bodies. They are unrelated to the HTTP token.

Use the codecs to enforce versions and field shapes. Decoding is not authentication of the sender or verification of the native journal. Use [`CodeOf`](../../bridge/v1/refusal.go) to branch on authority refusals. In particular, `held-unknown` is not evidence that no effect committed. Inspect `State` or `Recover` on the same authority before deciding to retry. This is a Go/JSON adapter contract, not a native binary ABI, an authority implementation, or a route mounted by the headless `/v1/` handler.

### When you need a rule or a value reader instead

- **Define a value kind for a Go-hosted world.** See the [hosted-values implementation](../../hosts/hosted-values/world.go) and [its readers](../../hosts/hosted-values/readers.go). The [value representation ABI](../../proto/spec/values.go) accepts only `owned-canonical-json/1`; the host and world must agree on the exact reader contracts. Readers accept or reject a detached canonical JSON value; they cannot return a replacement. The sample `rgb8` reader requires exactly three integers in the range 0–255.
- **Run a local Starlark rule.** [Write and verify a `task-v1` history](../extend/task-v1.md) with `--trusted-rule`, not Bridge V1 or the Catchment decision seat. The [loader](../../cmd/origin-world/trusted_task.go) requires `# origin-world: task-v1` on the first line. The [evaluator](../../cmd/origin-world/internal/engine/engine.go) pins the interpreter and portable JSON profile for `advance(frame)`. Keep the exact original file: even one byte changes its identity.
- **Change the rule on a branch.** [Select the successor explicitly](../extend/task-v1.md#change-the-law-without-changing-the-past). Unlike the [Go counter example](../extend/README.md#branch-from-a-verified-parent), this `--trusted-fork` operation [rejects `--seen-parent`](../../cmd/origin-world/world_cli_flags.go). Check the returned `parent_digest` against the parent you intended. That check happens after the fork, not before it.
