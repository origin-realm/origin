# Replay a record and challenge one decision

Start with the two records from the [Catchment handoff check](../start/README.md). The borrowed lesson changed what the keeper proposed at step 7. Here you will explicitly substitute `rest` for `collect` on a copy. Check whether the new record distinguishes that intervention from a choice the keeper made by itself.

| What you want to learn | Use |
| --- | --- |
| Can I produce another record under the same conditions? | Use `run` in a fresh history root. A new run is not evidence about the record you received. On an existing history, `run` can verify and append; do not use it for read-only verification. |
| What happened in this actual history? | Use `show` to replay the committed inputs and check the required parent prefix under the selected built-in rules. It returns a view without advancing the history. The separate `verify` command is not the Catchment entry point. |
| What happens if I change one supported input? | Use `fork` to write a child from a verified prefix. Later actions can change even if the later input bytes stay the same. |

## Does replay call a model or repeat external actions?

**Replay executes code even when it does not advance the history.** Identify the runner and the rules it will execute before opening a record.

- **Built-in Catchment: `show` makes no model call.** It does not append an action or incur a model API charge. The [replay adapter](../../cmd/origin-world/packs/catchment/replay.go) reconstructs state from committed inputs. It recomputes choices with the [deterministic local policy](../../worldpack/catchment/policy.go) and uses recorded seat replies without asking again. Use the [two `show` commands in the start guide](../start/README.md#read-the-two-decisions-without-rerunning) to read the original histories in fresh processes.

- **Local `task-v1`: `origin-world verify` runs the selected Starlark rule.** The [bounded evaluator](../../cmd/origin-world/internal/engine/engine.go) runs `advance(frame)` without imports or model, file, or network functions exposed to the rule.

  Use [the local rule entry point](../reference/README.md#when-you-need-a-rule-or-a-value-reader-instead) and keep the exact `--trusted-rule` source and any original successor rules in chain order. A byte edit changes the law identity; new source cannot stand in for the missing original.

- **New execution: `run` and `fork` write history.** `run` commits new steps. `fork` records a child, and `--to` advances it. The [replacement below](#change-only-step-7-on-a-disposable-copy) inherits a verified prefix through step 6 and computes a new step 7 locally, without calling a model.

  Over a longer range the child recomputes states from eligible later inputs rather than copying outcomes. The [replacement path](../../cmd/origin-world/entry/replace_input.go) refuses model records, direct resident answers, and one-time inputs in that range.

- **Standalone Cistern: live OpenAI choices can incur charges.** With [`-provider openai`](../workflows/README.md#what-gets-sent-to-a-model), `prepare`, `continue`, or `control` can send a billable call when a fresh choice is needed. The request can precede action submission. A timeout or a refused choice does not tell you whether a request was sent.

  To check a saved journal, use [`cistern verify`](../../hosts/cistern/cmd/cistern/main.go); it does not construct a provider. For new execution without an external provider, `-provider scripted` supplies fixed labels locally. In the [saved-proposal walkthrough](../workflows/README.md#receiver-verify-a-copy-before-advancing-it), the final `continue` uses the cached choice and reports `provider_calls=0`.

- **Your own Go host: verifying a copy can still write files or call a paid service.** Replay runs Go callbacks without a sandbox. A copy of the journal does not prevent or roll back their effects. Inspect and trust the replay code before you run it.

  The [standalone Catchment host](../../hosts/catchment/engine.go) loads Go bindings and [re-executes logged deeds](../../chronos/replay.go). [`origin-world show --trusted-author`](../extend/README.md#run-and-verify-without-a-server) also compiles and runs the local Go rule without advancing the history. Keep the matching source, build, and rule inputs. The [changed rain rule check](../extend/README.md#check-water-and-action-then-try-the-wrong-build) shows how replay refuses that mismatch.

**If you need independently checkable provider-call evidence for a new supervised installation, choose the guarded path before provider setup can make the first call.** Ordinary compiled plans and direct supervision do not automatically keep that ledger. [Call-budget enrollment](../../installation/callbudget/README.md#enroll-a-new-world) is separate: fixed roster, synchronous providers, no operating services or work grants. Save the initial position (P0) outside both stores, then retain each new position as you advance. The guard counts provider entries, not tokens or money; it cannot reconstruct earlier calls, prevent provider-internal retries, or guarantee that external work happened exactly once.

## Establish the result you want to challenge

Use the same shell, `$bin`, and `$work` as [the handoff check](../start/README.md#run-the-handoff-check). The `source` library under `$work/handoff-check` must come from a successful check. The [three-step readback](../../README.md#first-five-minutes-make-a-history-and-check-it) is too short, and the portable copy contains only a prefix of `main`. Use the [two `show` commands](../start/README.md#read-the-two-decisions-without-rerunning):

| History | Head | Seventh choice | Ruling |
| --- | ---: | --- | --- |
| `main` | 16 | `collect` | `denied` |
| `learner` | 7 | `rest` | `granted` |

Both views must verify. In `state.receipt.memory.experiment.actions`, compare the first six entries and the `percept` of entry `[6]` (action seven). The learner's `handoff_changed_choice: true` means that removing the lesson while keeping the observation and the keeper's own prior experience fixed would change the policy's choice.

The lesson entered at step 0. It was not a substitution at step 7. `main` is the direct parent; the donor supplied the [verified lesson](../../cmd/origin-world/packs/catchment/lesson.go), not the learner's seventh action.

## Change only step 7 on a disposable copy

Stop the writer before copying the source library into a fresh trial directory. Fork after **six completed steps** (`--at 6`) and run the child through `--to 7`. The read-only `actions` menu lists replacements for that next action and returns `source_digest` for the selected source endpoint: through step 7 here, not through the fork at step 6.

First pass the **wrong** digest on purpose. Although `show --at 7` displays step 7, its `digest` identifies the full 16-step history. Expect a nonzero exit, `ok: false`, and `code: "invalid"` because the selected endpoint does not match. The refusal happens before the child is created. Then pass the digest from the menu. Let the command write the new child; do not edit journals by hand.

**Windows (PowerShell 7.3+)**

~~~powershell
& {
    $PSNativeCommandArgumentPassing = 'Standard'
    $source = Join-Path $work 'handoff-check/source'
    $trial = Join-Path $work ('replay-' + [guid]::NewGuid().ToString('N'))
    Copy-Item -LiteralPath $source -Destination $trial -Recurse -ErrorAction Stop

    $main = & $bin --json show --root "$source" --world catchment --history main --at 7 | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or -not $main.verified -or $main.head -ne 16) { throw 'Cannot replay main' }
    $menu = & $bin --json actions --root "$trial" --world catchment --history main --at 6 --to 7 | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $menu.step -ne 7 -or -not $menu.source_digest) { throw 'Cannot read the step-7 menu' }
    $rest = $menu.options | Where-Object id -eq 'rest'
    if (-not $rest) { throw 'rest is not offered' }
    $inputJson = $rest.replace_input | ConvertTo-Json -Compress -Depth 10
    $forkArgs = @('--json', 'fork', '--root', $trial, '--world', 'catchment', '--history', 'main',
                  '--at', '6', '--to', '7', '--name', 'rest-at-7', '--replace-input', $inputJson)

    & {
        $PSNativeCommandUseErrorActionPreference = $false
        $wrong = & $bin @forkArgs --source-digest $main.digest | ConvertFrom-Json
        if ($LASTEXITCODE -eq 0 -or $wrong.ok -ne $false -or $wrong.code -ne 'invalid') {
            throw 'Expected the wrong endpoint digest to be refused'
        }
        $wrong.message
    }
    if (Test-Path -LiteralPath (Join-Path $trial 'catchment/rest-at-7')) { throw 'Refusal wrote a child' }

    $rows = & $bin @forkArgs --source-digest $menu.source_digest
    if ($LASTEXITCODE -ne 0) { $rows; throw 'Fork failed' }
    $finish = $rows | Select-Object -Last 1 | ConvertFrom-Json
    if ($finish.type -ne 'end' -or -not $finish.replace_input.complete) { throw 'Replacement did not reach step 7' }
    $child = & $bin --json show --root "$trial" --world catchment --history rest-at-7 --at 7 | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or -not $child.verified -or $child.head -ne 7) { throw 'Cannot replay the child' }
    $pair = & $bin --json compare --root "$trial" --world catchment --history main --other rest-at-7 --at 7 | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or -not $pair.research) { throw 'Cannot read the paired actions' }
    $pair.research | ConvertTo-Json -Depth 5
    $after = & $bin --json show --root "$source" --world catchment --history main | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or -not $after.verified -or $after.digest -ne $main.digest) { throw 'Source main no longer matches' }
    "Trial kept at $trial"
}
~~~

**Linux (Bash)**

~~~bash
(
  set -eu
  source_root="$work/handoff-check/source"
  trial_home=$(mktemp -d "$work/replay.XXXXXXXX")
  trial="$trial_home/source"
  cp -R -- "$source_root" "$trial"

  "$bin" --json show --root "$source_root" --world catchment --history main --at 7 > "$trial_home/main.json"
  "$bin" --json actions --root "$trial" --world catchment --history main --at 6 --to 7 > "$trial_home/menu.json"
  wrong_digest=$(python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["head"] == 16; print(row["digest"])' < "$trial_home/main.json")
  endpoint=$(python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["step"] == 7; print(row["source_digest"])' < "$trial_home/menu.json")
  input=$(python3 -B -c 'import json, sys; menu = json.load(sys.stdin); print(json.dumps(next(option["replace_input"] for option in menu["options"] if option["id"] == "rest")))' < "$trial_home/menu.json")
  fork_args=(--json fork --root "$trial" --world catchment --history main --at 6 --to 7 --name rest-at-7 --replace-input "$input")

  if "$bin" "${fork_args[@]}" --source-digest "$wrong_digest" > "$trial_home/refusal.json"; then
    printf '%s\n' 'Expected the wrong endpoint digest to be refused' >&2
    exit 1
  fi
  python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["ok"] is False and row["code"] == "invalid"; print(row["message"])' < "$trial_home/refusal.json"
  test ! -e "$trial/catchment/rest-at-7"

  "$bin" "${fork_args[@]}" --source-digest "$endpoint" > "$trial_home/fork.jsonl"
  python3 -B -c 'import json, sys; row = json.loads(sys.stdin.readlines()[-1]); assert row["type"] == "end" and row["replace_input"]["complete"]' < "$trial_home/fork.jsonl"
  "$bin" --json show --root "$trial" --world catchment --history rest-at-7 --at 7 > "$trial_home/child.json"
  python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["head"] == 7' < "$trial_home/child.json"
  "$bin" --json compare --root "$trial" --world catchment --history main --other rest-at-7 --at 7 > "$trial_home/pair.json"
  python3 -B -c 'import json, sys; print(json.dumps(json.load(sys.stdin)["research"], indent=2))' < "$trial_home/pair.json"
  "$bin" --json show --root "$source_root" --world catchment --history main > "$trial_home/after.json"
  python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["digest"] == sys.argv[1]' "$wrong_digest" < "$trial_home/after.json"
  printf 'Trial kept at %s\n' "$trial_home"
)
~~~

The `research` object should report:

~~~json
{
  "at": 7,
  "parent": {"choice": "collect", "outcome": "denied"},
  "child_original": "collect",
  "external": {"choice": "rest", "outcome": "granted"},
  "autonomous": {"status": "none"}
}
~~~

Both branches can record `rest/granted`, but only `learner` shows the policy using a borrowed lesson. In `rest-at-7`, the resident still proposed `collect`; an external research input substituted `rest`. `autonomous.status: "none"` means the comparison contains no later choices, not that later choices matched.

To try another offered action, use a fresh trial, select its `id` from the same menu, and compare the new child. Check the original proposal, replacement, and ruling separately. The new ruling need not be `granted`.

See [replacement admission](../../cmd/origin-world/entry/replace_input.go) and [the direct parent and child checks](../../cmd/origin-world/entry/compare_proposal.go).

## Ask two sources from the same native history

Use the installed Catchment world and its ordinary decision seat. You do not need a separate Catchment executable, model connection, provider credentials, or history conversion. Set `$bin` to `origin-world.exe` and `$source` to your Catchment history library. Use fresh branch names:

```powershell
& $bin decide --root "$source" --world catchment --history main --branch response-a
& $bin decide --root "$source" --world catchment --history main --branch response-b --same-cut-as response-a
```

Run each as a separate exchange. The first uses the verified parent head unless you specify an earlier committed step with `--at N`. The sibling uses the first branch's actual fork cut and checks that the complete public question matches byte for byte before issuing it. The parent may advance in the meantime, but the inherited prefix must still verify. Neither question includes the other source's reply. This mode needs a built-in world with a native decision seat, not an arbitrary rule or a replacement-action menu.

Give each source only the JSON question line on stdout. It contains the seat's authorized observation and choices, not the full journal or the host's private resume mark. Return one complete seat reply line on stdin, for example `{"choice":"inspect"}` only if the seat offers that ID and the source picked it. The host settles the reply with the same native law. Keep stderr with the operator; it contains branch and recovery information rather than the question.

Read the saved branches in fresh invocations:

```powershell
& $bin --json show --root "$source" --world catchment --history response-a
& $bin --json show --root "$source" --world catchment --history response-b
```

Compare the verified choices and outcomes. Matching choices are a valid result. `decide --history response-a --review-step N` with the same root and world re-projects the seat at the recorded response without asking again. It does not prove which question bytes were delivered to the source. The native journal can establish what reply was admitted and how the world ruled, not the source's identity or hidden reasoning.

To compare two saved Catchment histories step by step, see [Compare timeline states](../reference/timeline-comparison.md). The Go API covers only shared steps: for two full histories, step 0 through the shorter history's head. It compares native state bytes, not the JSON printed by `show`. The report lists each stretch of different state bytes and the next equal step, if observed. Compare siblings as separate verified snapshots; the single-capture check is for a direct parent and child only. Matching state bytes do not prove matching actions.

If preflight finds a different question, it does not create a child. If the child exists but checking its question failed before issue, repeat the same `--branch` command only for the same parent, cut, and question. The host verifies the untouched preparation and never replaces the child. If native publication is incomplete or the custody record is unreadable, preserve the files; this command does not repair them.

Once the host has claimed the question for issue, a disconnect is not evidence that nobody was asked. Keep the branch and its local control files. Do not reissue the question under another command or from a copied branch. Use `show` to look for the recorded step. Only if you already hold the original unsubmitted reply may you use the existing `decide --resume` invocation described on stderr. Resume checks the original mark and cut and does not send a question. If the outcome cannot be confirmed, report it as unknown.

## Verify received evidence and recover without changing it

Before you run a verifier, identify the runner and rule, and [check whether replay can write files or contact an external service](#does-replay-call-a-model-or-repeat-external-actions). Do not run a build or rule you do not trust.

Get the exact source revision and rule, the histories with their required parent prefixes, and separately recorded expected heads and digests. Replay the supplied record with the matching build; a fresh run with a similar outcome is not a check of that record. The [standalone Catchment host](../../hosts/catchment/README.md) shares the water rules but uses a different journal format. Do not point `origin-world` at that standalone journal or assume another build can interpret it.

1. **Match the comparison.** Check the world, rain schedule, policy, direct parent, cut, and range. When a choice changes, compare the observations from before the action and identify the changed input and who supplied it. The first divergent record can be the fork itself, before the first changed action.
2. **Keep the first failure and check the cut.** Record the exact command, exit code, first diagnostic, and any confirmed boundary under `replace_input.child`. A command may exit with an error after advancing the committed cut. Once the writer stops, use a fresh `show` to check the saved head. A stopped or incomplete replacement does not establish what would happen later. If the endpoint was stale or wrong, reopen the selected source and get `actions` for that exact interval again. Use a fresh trial if a partial child may exist.
3. **Diagnose on a copy.** Preserve the stopped history and the required parents. `cut.json` binds the committed extent of `history.jsonl`. Use the [native recovery guide](../../worldpack/timeline/recovery.md); do not edit the marker or force the lock.

   - **Extra records after a pending cut:** Even a complete record beyond that boundary is uncommitted. Ordinary `show` rejects the extra bytes. For an interrupted modern built-in append, a matching-rule resume on a writable copy can replay the retained prefix and archive an admissible tail before advancing. Verify the result again.
   - **Committed bytes or parent missing, changed, or unverifiable:** Tail recovery does not fix this. Obtain the matching intact archive and parent prefixes. Replay them in a new directory.
   - **Replay passes but the independent head or digest differs:** You have a different record, not a recovery of the expected one.

The check script's portable export can replay `learner` at step 7 when you use its `histories` directory as `--root`. The built-in rule reconstructs and checks the recorded lesson source without a donor directory. The export carries `main` only to step 0. To compare both at step 7, get the full source `main`.

For this Catchment export, [match an independent bundle receipt](../start/README.md#check-a-whole-bundle-with-one-reference) before continuing. A matching learner alone cannot distinguish a parent prefix from a full parent history.

If your build lacks the receipt options, [check both histories on a copy](../start/README.md#verify-the-export-and-the-resumed-copy). Get both head–digest pairs from the sender's successful receipt through a separate trusted channel. Run `show` without `--at` for each history and require `verified: true`. For `learner`, match `head` and `digest` to `handoff.learner_head` and `handoff.learner_digest`; for `main`, use `handoff.parent_head` and `handoff.parent_digest`. Do not use `recipient.digest` from step 16. For your own `carry` export, match its own receipt for every included history.

[Native replay](../../worldpack/timeline/branch.go) checks committed inputs, events, observations, checkpoints, and fork lineage. The [JSON view](../../cmd/origin-world/entry/read.go) is a projection, not a substitute journal. `payload: {}` can be the default input of a step that took an action, and the historian's `state.store` is not necessarily part of the resident's observation. A verified record cannot recover unrecorded actions or private reasoning, authenticate a sender, prove that no later suffix exists elsewhere, or validate the world's realism.

[Workflows](../workflows/README.md) · [Reference](../reference/README.md)
