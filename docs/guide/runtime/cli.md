# World CLI

Call the shared world commands with exact arguments, read their JSON rows, and find the committed boundary before retrying a write.

## Discover the command and the world

Use the binary and history library from [First run](../start/first-run.md). Writing or verifying a native timeline requires Windows or non-Android Linux and a local filesystem with native journal ownership. A successful help or catalog response does not establish that the platform can open a history. In PowerShell:

```powershell
& $bin help --json
& $bin --json list --root "$history" --world catchment
```

The help row contains `commands` with `args`, `kind`, `output`, and `gate`. The shared definitions are in `cmd/origin-world/entry/commands.go`; CLI help also lists CLI-only commands. `list` returns a `catalog` row with `worlds`. Inspect the selected world's `histories`, `controls`, and `seats` rather than guessing which controls the world honors. Although the command table accepts `history` for `list`, it does not narrow that catalog to one history.

Use `--root` explicitly. Without it the CLI uses `histories` relative to its working directory. The history name defaults to `main`; valid names start with a lowercase letter or digit, use lowercase letters, digits, underscores or hyphens, and are 1 to 63 characters long. Use a fresh child name when forking.

## Shared commands

In the table, each command accepts `--root` and `--json`. Except for `list`, specify `--world`. `--history` names the history, or the parent of a fork. Integers are step numbers unless noted. JSON options take a quoted object, not a file path.

| Command (CLI alias) | Other accepted shared flags | Rows to expect |
| --- | --- | --- |
| `list` (`ls`) | Optional `--world` and `--history` | `catalog` |
| `run` (`start`) | `--to N`, `--input OBJECT`, `--interval_ms N` | Zero or more `step` rows, then `end` |
| `stop` (`halt`) | None | `stop` with `requested` |
| `show` (`inspect`) | `--at N`, `--from N`, `--to N`, `--where TEXT`, `--level TEXT`, `--keys CSV`, `--other NAME` | `view`, `answer`, or `paired-view` |
| `fork` (`branch`) | Required `--at N` and `--name NAME`; optional `--change OBJECT`, `--seen-parent OBJECT`, `--replace-input OBJECT`, `--source-digest TEXT`, `--borrow-actions OBJECT`, `--to N`, `--interval_ms N` | `fork`, optionally advancement rows |
| `compare` (`diff`) | Required `--other CSV`; optional `--at N` | `comparison` |
| `connect` (`link-model`) | Required `--seat TEXT`, `--provider TEXT`, `--model TEXT`, `--limit_usd TEXT`; optional `--to N` and `--commit` | `error`: the shared command always refuses model connection with `model_unavailable` when validly addressed. It does not incur charges. |

Use the exact punctuation above: `--interval_ms` and `--limit_usd` keep underscores; four fork flags use hyphens where their HTTP body fields use underscores.

For `run`, `--to` is the absolute target, not an amount to add. Without it the run can continue to the world's limit, until stopped, or until the world finishes. Set it for unattended calls. If the law permits `--input`, it is the manual input for the first new step, not something reapplied on every step. `stop` requests an interruption between steps; `requested: true` does not mean the writer has exited, and `requested: false` means no stop request was placed. Read the run's final row and check the saved head.

For `show`, omit selectors to inspect the head, or use `--at` to select a snapshot without rewinding. `--from` and `--to` select an inclusive event range without changing the selected state; without `--at` the view still shows the head state. `--where`, `--level`, or `--keys` select declared quantities at one step, not arbitrary fields of the internal state. For a paired view, explicitly name a direct parent and child with `--history` and `--other`, pass `--at` and nonempty `--keys`, and omit the other selectors. The requested step must be readable in both histories from the fork point onward. For `compare` without `--at`, `--other` can name several comma-separated histories; differences are other minus the selected history. With `--at`, select an explicit direct parent and one direct child.

For `fork`, `--at` counts completed steps: fork at 9 to change what happens on step 10. Omit `--to` for an ordinary fork that does not advance. Pass `--change` only for controls the world admits at the cut. On an ordinary supported native fork, `--seen-parent` can match an earlier verified read: pass an object with `through` set to that read's `head` and `digest` set to its full history `digest`, not to the row's selected `step` or journal `position`. A changed parent head refuses; read again and reconsider. This gate is not for replacement or borrowing, or for an explicitly selected local rule.

Step replacement and borrowing are separate modes available only where the world implements them. `--replace-input` requires `--to` greater than `--at`; it replaces the next input and reapplies the recorded inputs through `--to`. If used, `--source-digest` is the full parent root at its verified endpoint. `--borrow-actions` requires an explicitly selected parent and an object with `history`, `from`, `to`, `digest`, and `base_digest` for the source selection (inclusive steps); it computes the child endpoint itself, so omit `--to`, `--change`, and replacement arguments. Use the full verified head digest of the donor for `digest` and the full verified head digest of the direct parent for `base_digest`. These are not the digests of the selected steps. The donor is in the same library; select ordinary contiguous advancement steps without a fork or gap.

## Check a saved result

The following PowerShell commands continue the first-run `catchment/main` history from step 3 to 7, then read it. Use that dedicated library, not a library whose head has already passed the target.

```powershell
& $bin --json run --root "$history" --world catchment --history main --to 7
if ($LASTEXITCODE -ne 0) { throw 'Run failed; inspect the saved history before retrying.' }
& $bin --json show --root "$history" --world catchment --history main --at 7
```

Expect `end` with `step: 7` and `reason: "reached"`, then `view` with `verified: true`, `step: 7` and `head: 7`. On the supplied default Catchment rule the public state records `choice: "collect"`, `outcome: "denied"` and `reason: "precondition-unsatisfied"`. That is a world outcome inside a successful call, not a reason to retry. `position` identifies a journal record, not a step. The view's `digest` identifies the whole verified history even when the selected step is earlier than its head. For an installed world, use this `show` path to read a verified history; the separate `verify` command requires a trusted local `task-v1` rule.

To test a branch from the same library, use these Bash commands. Choose a different name if `baseline` already exists.

```bash
"$bin" --json fork --root "$history" --world catchment --history main \
  --at 0 --name baseline --change '{"policy":"baseline"}' --to 7 &&
"$bin" --json show --root "$history" --world catchment --history main \
  --other baseline --at 7 --keys reserve,store
```

Check the fork row's `history`, `parent`, `step`, and `parent_digest`, then the child advancement's `end`. The second command returns `paired-view` with a `cut` and separate `parent` and `child` objects, each with its own `head`, `digest` and `state`. It is a read, not a merge.

## Branch on failures, not wording

The shared commands use one JSON object per stdout line in JSON mode. Use `v`, `type`, `ok` and, on errors, `code` to branch; `message` and `next` are diagnostics. Set `--json` before the command to cover shared routing errors. Other CLI entry points can have their own flags and output.

| Observation | What to do |
| --- | --- |
| `invalid`; for example, Catchment rejects `--to 17` | Correct the request against the command table and the selected pack. Reject missing or malformed bounds; do not retry with `--to` omitted. |
| `busy` | Check the writer in `list`. Wait for it, or request `stop` if you own the run; don't remove locks. |
| `fork-parent-changed` | Read the parent again and decide whether to branch from the newly verified state. |
| `history`, a failed or interrupted write stream, or a missing terminal row | Check `list` and `show` on the exact root, world, and destination first. A prefix or child may already exist. Resume only from a verified boundary with the intended rule; preserve damaged history and use a trusted backup rather than altering its files. |
| `model_unavailable` | The shared command cannot make that connection. Reissuing it with `--commit` will not enable a model. |

An ordinary shared transport failure exits with status 1. Do not equate receipt of a `step` row or a fork header with completion. A successful `end` can also have `reason: "done"` or `"stopped"`; compare its head with the goal.

## Compare and verify two local rule futures

The following commands evaluate trusted local Starlark sources. They are CLI-only and do not take `--root`: creation starts a new history library, and verification reads only the supplied pair. See [Edit a Starlark rule](../rules/edit-a-task.md#compare-and-carry-both-futures-together) for the two example rules, exact source review, and how to continue a copy.

```text
origin-world --json fork-rules --trusted-original original.star --trusted-revision revision.star --at 4 --steps 8 --out pair
origin-world --json verify-rules --trust-local-rules --at 4 pair
```

For creation, select two distinct `task-v1` files and a new directory whose ordinary local parent exists outside existing histories, installations, and pairs. `--at` is the nonnegative shared cut. `--steps` is positive and counts additional steps per future; their sum must not exceed 32768. The original must reach the cut. Either future can finish earlier than the target. A failed creation may leave an incomplete directory; keep it separate and use a new path if retrying.

For receipt, keep the complete pair, including both native histories and the exact rule sources. Review the two files before passing `--trust-local-rules`. `--at` pins the independently expected cut; omit it only when it is enough to discover the cut from the native change. Verification replays the included rules read-only against both delivered heads; it does not authenticate the sender. If the cut or completion record does not match, stop rather than editing the pair or relaxing the expected cut.

Both calls return one `type: "rule-futures"` row on success, with `status: "created"` or `"verified"`, the original rule's ID as `world`, and `main` and `changed` as the history names. Check `report.cut.step`, `report.cut.prefix`, and each `head` and `history_digest` under `report.original` and `report.changed`. `report.public_view.first_observed_difference` counts differences in authored public views only; `first_gap` can hide an earlier difference and `unpaired_tail` is not compared. The source-level `entry.ComparePublicViewWindow(from, left, right)` aligns two public-view slices starting at `from`; each must cover that step, and a nil map marks a missing observation, not an empty view.

## Issue or match a native bundle receipt

This is a different path from a rule pair. Use the absolute directory returned by `carry` for an installed native world, not its `histories/` child, a text excerpt, or the output of `fork-rules`. See [Receive a history and continue it](../histories/handoff.md) for how to choose the export, communicate the pin separately, and continue only a copy.

```text
origin-world --json open --bundle ABSOLUTE_BUNDLE_DIR --receipt-for catchment/learner:7:full-head/main:0:dependency-prefix
origin-world --json open --bundle ABSOLUTE_RECEIVED_BUNDLE_DIR --expect-receipt RECEIPT_DIGEST
```

The sender selects the exact world, then leaf and ancestor names with their intended heads in carried order. The example selects a full learner head and only the main dependency prefix. Scopes may be omitted throughout only when all ancestors carry dependency prefixes; to include a full direct-parent head, spell out every scope. The receiver passes the independently obtained `receipt_digest` in `sha256:` plus 64 lowercase hexadecimal digits. Pass exactly one of `--receipt-for` and `--expect-receipt`; omit `--no-browser` and `--exit-on-stdin-eof`.

The call verifies the native histories without serving them. Require `type: "world-bundle-receipt-issued"` on the sender and `type: "world-bundle-receipt-matched"` on the receiver. The row includes `world`, `receipt_digest`, and ordered `histories` entries with `name`, `role`, `scope`, `head`, and `digest`. A mismatch means the agreed selection did not verify; preserve the files and check the transfer. Do not derive a replacement pin from the received bundle. A match does not establish authorship or authorize disclosure.

Go hosts with a compiled installed-world catalog can call `entry.OpenWorldBundleReceipt(ctx, engine, root, receiptFor, expectReceipt)` from `cmd/origin-world/entry/world_bundle.go` with the same absolute bundle root and exactly one nonempty selector. The engine must not have mounted residences or custom local rules. This helper returns the same row and does not start a server.

These entry points and CLI-only options such as `--trusted-rule`, `--trusted-author`, `--lesson-from` and `--lesson-digest` are not routes or fields on the [loopback HTTP API](loopback-http.md). `--trusted-author` compiles and executes explicitly selected local Go; do not use it for untrusted source.
