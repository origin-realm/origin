# Run Catchment and inspect the handoff

At step 7, the same resident gets the same observation in two Catchment histories. In one it tries to collect water and is refused. In the other it has a lesson from an earlier run, chooses to rest, and the world allows it. The check below creates the two histories and an export a second person can verify.

**Received the export made by this script?** Start with [verification of the received copy](#verify-the-export-and-the-resumed-copy), not a new run. Use a trusted build of the sender's exact revision, not an executable from the export, and get the expected values through a separate trusted channel.

**Received a different built-in-world `carry` export?** Get the exact revision, world, and each included history's name, head, and digest through a trusted channel separate from the export. Use a trusted build of that revision. Keep the export untouched and make a fresh local copy.

For every named history, run `--json show` without `--at`: set `--root` to the absolute path of the copy's `histories` directory, `--world` to the supplied world, and `--history` to that history's actual name. Require exit 0, `verified: true`, and the independently supplied head and digest for each history.

If an expected value or required history is missing or a check fails, preserve the copy and contact the sender. If you continue, use a separate verified working copy and select a target for that history, not the step 16 used in this exercise.

## Build and run

Start at the root of the complete source tree on Windows (PowerShell 7.3+) or Linux (Bash). Use Go 1.26.7 to build the CLI as part of the root Go module, and Python 3 for the handoff check. The first build may fetch pinned Go dependencies. There is no model, account, browser, or Node.js requirement. macOS does not have the persistent journal backend used here.

If you completed the [three-step example](../../README.md#first-five-minutes-make-a-history-and-check-it), keep that shell and skip to [the handoff check](#run-the-handoff-check). Otherwise, choose a local temporary directory **outside the checkout** where you can run programs. The check rejects paths through symlinks or Windows reparse points. If your Windows temp directory or Linux `/tmp` does not qualify, substitute a suitable absolute directory in the `$work` assignment (Windows) or the `mktemp` template (Linux).

**Windows**

~~~powershell
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-world-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work -ErrorAction Stop
$bin = Join-Path $work 'origin-world.exe'
$history = Join-Path $work 'history'
go -C cmd/origin-world build -mod=readonly -trimpath -buildvcs=false -o "$bin" .
if ($LASTEXITCODE -ne 0) { throw 'origin-world build failed' }
& $bin --json run --root "$history" --world catchment --history main --to 3
if ($LASTEXITCODE -ne 0) { throw 'Catchment did not reach step 3' }
& $bin --json show --root "$history" --world catchment --history main
~~~

Immediately after the final `show`, check `$LASTEXITCODE` before running another command. Continue only if it is `0`.

**Linux**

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

Check the exit code and the last `show` object: `type: "view"`, `verified: true`, `head: 3`, `step: 3`, and a `digest`. The second process reconstructs the recorded inputs without taking another step. In the CLI output below, `--json` prints one object per line; check the process exit code as well.

## Run the handoff check

Run the [check script](../../scripts/check-backend.py) in the same shell. It creates `handoff-check` under `$work`, including a separate history library named `source`. It does not use your three-step `$history`. The `--work` directory must not exist. If you already ran the check from the README, keep its receipt and skip to [the saved decisions](#read-the-two-decisions-without-rerunning).

~~~powershell
python -B scripts/check-backend.py --bin "$bin" --work (Join-Path $work 'handoff-check')
~~~

~~~bash
python3 -B scripts/check-backend.py --bin "$bin" --work "$work/handoff-check"
~~~

On exit 0 the script prints one JSON receipt. Save it alongside your notes so you can tell the source, export, and continued copy apart.

| Receipt field | Expected result |
| --- | --- |
| `ok` | `true` |
| `restarted_main` | `from_head: 3`, `to_head: 16` |
| `step_7` | `main: "collect/denied"`, `learner: "rest/granted"`, `same_percept: true` |
| `handoff` | Export `path`, `learner_head: 7` and `learner_digest`, `parent_head: 0` and `parent_digest`, `includes_donor: false` |
| `recipient` | Relocated copy's `path`, `head: 16` and new `digest` |
| `source_and_handoff_unchanged` | `true` |

The script runs its own `main` to step 3 and restarts it to reach 16. It also creates two branches from `main` at step 0: a `baseline` donor that runs to 16 and an `adaptive` learner that imports a lesson bound to the verified donor digest. The step-7 comparison is between `main` and `learner`: both use the `adaptive` policy and the `current` rain schedule.

The check compares the first six action records in full and the observation **before** the seventh choice. The [policy](../../worldpack/catchment/policy.go) uses the lesson to choose; the [world rules](../../worldpack/catchment/law.go) grant or deny the action. This comparison does not show model learning, improved survival, or water gained by resting.

## Read the two decisions without rerunning

Read the two histories in `handoff-check/source`. The export cannot stand in for the source here: it contains `main` only through step 0.

~~~powershell
$source = Join-Path $work 'handoff-check/source'
& $bin --json show --root "$source" --world catchment --history main --at 7 --from 1 --to 7
& $bin --json show --root "$source" --world catchment --history learner --at 7 --from 1 --to 7
~~~

~~~bash
source_root="$work/handoff-check/source"
"$bin" --json show --root "$source_root" --world catchment --history main --at 7 --from 1 --to 7
"$bin" --json show --root "$source_root" --world catchment --history learner --at 7 --from 1 --to 7
~~~

Both views should report `verified: true` and `step: 7`. Read `head` separately: `--at 7` selects the displayed step; it does not rewind the history or change the reported whole-history digest.

| History | `head` | What to check in `state` |
| --- | --- | --- |
| `main` | 16 | `choice: "collect"`, `outcome: "denied"` |
| `learner` | 7 | `choice: "rest"`, `outcome: "granted"`, `handoff_changed_choice: true` |

Check outcomes in `events[].details`. Compare `state.receipt.memory.experiment.actions[6].percept` in both views for the same observation before the seventh action; array indexes start at zero.

To see a **read error**, change only the source learner's `--at 7` to `--at 8`. Expect exit 1 with `code: "invalid"`. Choose a step in the inclusive range **0 through 7**, keep `--from` and `--to` ordered and inside that range, and restore `--at 7 --from 1 --to 7` to check the decision. Advancing the separate recipient copy to 16 did not extend the source learner. In contrast, a successful view of `outcome: "denied"` reports a refusal by the **world**, not a failed command.

## Verify the export and the resumed copy

To inspect the script's output, replace the placeholders with the absolute `handoff.path` and `recipient.path` from your successful receipt, not their parent directories. If you received the export **made by this script**, use a fresh copy of it in place of `<handoff.path>` and run only the first two `show` commands for your shell, without `--at`. These commands expect the script's `learner` and `main`; they do not apply unchanged to another export.

~~~powershell
$carried = Join-Path '<handoff.path>' 'histories'
$recipient = Join-Path '<recipient.path>' 'histories'
& $bin --json show --root "$carried" --world catchment --history learner
& $bin --json show --root "$carried" --world catchment --history main
& $bin --json show --root "$recipient" --world catchment --history learner
~~~

~~~bash
carried='<handoff.path>/histories'
recipient='<recipient.path>/histories'
"$bin" --json show --root "$carried" --world catchment --history learner
"$bin" --json show --root "$carried" --world catchment --history main
"$bin" --json show --root "$recipient" --world catchment --history learner
~~~

All views you request should report `verified: true`. Match the following readings against the receipt, not against values generated from the incoming copy:

| Record | Expected head and digest | What it means |
| --- | --- | --- |
| Export, `learner` | `handoff.learner_head` (7) and `handoff.learner_digest` | The learner reports `rest/granted` at the end of this export. |
| Export, `main` | `handoff.parent_head` (0) and `handoff.parent_digest` | This is the required parent prefix, not the full control history. A longer parent can replay the same learner without being the agreed export. |
| Resumed copy, `learner` | `recipient.head` (16) and `recipient.digest` | The script verified and advanced this copy with the original paths unavailable. It then compared the exact bytes of the source and the export against its earlier snapshots. |

Before sharing, keep the export unchanged and inspect what it contains. `includes_donor: false` does **not** mean the export is redacted: the lesson record travels with the learner. The bundle contains records and required parent prefixes, not the engine.

For **this script's export**, prefer [one bundle receipt](#check-a-whole-bundle-with-one-reference) if both trusted builds support it. If the flags are unavailable, use the two manual checks below. Do not use manual verification to override a failed receipt match.

1. **Sender:** Send the **whole export** at `handoff.path`. Through a separate trusted channel send the exact source revision, world (`catchment`), and **both** named head–digest pairs from your successful receipt. Leave out your local paths. Do not send `recipient.digest` as the expected digest of the export.
2. **Recipient:** With a trusted build of that revision, compare both histories on your fresh copy as above. Require `verified: true` as well as each exact head and digest. If anything differs, preserve the copy and check with the sender. Do not try to make it pass by editing a journal.
3. **Continue only the verified copy:** Set `--root` to that copy's `histories` directory and use `run --world catchment --history learner --to 16`. Run `show` again: the learner should verify at head 16 with a new digest, and `main` should still verify at head 0 with the same digest. Leave the untouched export alone.

The [backend guide's manual handoff](../BACKEND.md#how-do-i-verify-and-resume-a-received-copy) shows a similar Catchment example, not arguments to copy for other exports. For a different `carry` export, use its own world, history names, heads, and digests as described at the top of this page.

### Check a whole bundle with one reference

These commands apply to the **native Catchment bundle made by this script**, not an author directory or a text excerpt. Both sides need a trusted `origin-world` of the same revision with these receipt flags. If only `show` is available, use the two manual checks above. These receipt options do not open a port; plain `open --bundle` is a different operation.

**Sender:** Set `$export` to the absolute `handoff.path`, the directory **above** `histories`, not the source or the resumed copy. For this export the shorthand means the full learner through step 7 and only the required parent prefix through step 0:

~~~powershell
& $bin --json open --bundle "$export" --receipt-for 'catchment/learner:7/main:0'
~~~

Require exit 0, `ok: true`, and `type: "world-bundle-receipt-issued"`. Check `world: "catchment"` and both entries in `histories` against your saved script receipt: `learner` (leaf, `full-head`, 7) and `main` (direct parent, `dependency-prefix`, 0). Both digests must match. The command checks what's included, not whether you meant to send this run. Review the bundle, send it whole, and send its `receipt_digest` and exact revision separately through a trusted channel.

**Recipient:** Set `$copy` to the absolute root of a fresh copy. Set `$expected` to the `sha256:…` value from the trusted channel, not a value computed from the bundle you received. For Bash, use `"$bin"` in place of `& $bin` in both commands.

~~~powershell
& $bin --json open --bundle "$copy" --expect-receipt "$expected"
~~~

Require exit 0, `ok: true`, and `type: "world-bundle-receipt-matched"`. The same learner paired with the full `main` fails this check. To share the parent's full history through step 16 would require a different export and the explicit scope `catchment/learner:7:full-head/main:16:full-head`. If the receipt does not match, preserve the copy and resolve the mismatch before continuing.

The command verifies the named histories and hashes the checked `world-bundle.json`. That digest does not identify the sender, authorize access, or cover `READ-ME.txt` and every file on disk. Continue only the verified **copy**, using its `histories` directory as `--root`.

## If the check fails

Keep the workspace and start with the exit code and the first `backend check failed: ...` line. A failed check creates no successful receipt.

| What stopped you? | What to do |
| --- | --- |
| The `--work` directory already exists | Keep it and choose a new, nonexistent sibling under `$work`. Inspect the paths in the new receipt, not the old workspace. |
| The executable or workspace path was refused | Use absolute local paths with ordinary directories, an existing parent for `--work`, and the native `origin-world` executable for `--bin`, not the Windows desktop executable. |
| The script was interrupted during the handoff | It normally restores the source and export paths on exit. If `source-parked` or `handoff-parked` remains, keep those directories too. Verify a separate copy of the relevant record; do not overwrite an original or edit a journal. |
| A received record is unreadable or a required parent is missing | Preserve the suspect copy. Get the matching unmodified archive and required parent records from the sender, then verify a new copy against the independent values. |

Next: [challenge the result with a one-step replacement](../replay/README.md) or [choose another workflow](../workflows/README.md).
