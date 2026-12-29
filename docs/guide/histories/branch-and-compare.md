# Branch and compare Catchment

Turn a three-step Catchment run into a comparison that separates a learned decision from an imposed one.

Start with the exact `catchment/main` history at step 3 in [First run](../start/first-run.md). Use the same trusted `origin-world` executable and `$history`, outside the source checkout. Work on your own trial library; for a received history, [verify and keep the export first](handoff.md). The examples use PowerShell 7.3+ or Linux Bash with Python 3 for JSON extraction. Neither route uses a model or requires network access once the executable is ready.

## Keep the control and borrow a verified lesson

In the same shell as the first run, advance the control to 16, make a donor with a different policy, and pin the donor's verified digest when forking the learner. Close any writers before making or reading a transfer copy. In a fresh first-run library, `donor` and `learner` do not exist yet.

**PowerShell**

```powershell
$PSNativeCommandArgumentPassing = 'Standard'
$first = & $bin --json show --root "$history" --world catchment --history main | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $first.verified -or $first.head -ne 3) { throw 'Expected a verified step-3 main' }

& $bin --json run --root "$history" --world catchment --history main --to 16
if ($LASTEXITCODE -ne 0) { throw 'Main did not run' }
$control = & $bin --json show --root "$history" --world catchment --history main --at 3 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $control.verified -or $control.head -ne 16 -or $control.step -ne 3) { throw 'Main did not verify at the target' }

& $bin --json fork --root "$history" --world catchment --history main --at 0 --name donor --to 16 --change '{"policy":"baseline"}'
if ($LASTEXITCODE -ne 0) { throw 'Donor fork failed' }
$donor = & $bin --json show --root "$history" --world catchment --history donor | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $donor.verified -or $donor.head -ne 16) { throw 'Donor did not verify' }

& $bin --json fork --root "$history" --world catchment --history main --at 0 --name learner --to 7 --lesson-from donor --lesson-digest $donor.digest
if ($LASTEXITCODE -ne 0) { throw 'Lesson fork failed' }
```

**Linux Bash**

```bash
(
  set -euo pipefail
  "$bin" --json show --root "$history" --world catchment --history main |
    python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["head"] == 3'
  "$bin" --json run --root "$history" --world catchment --history main --to 16
  "$bin" --json show --root "$history" --world catchment --history main --at 3 |
    python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["head"] == 16 and row["step"] == 3'
  "$bin" --json fork --root "$history" --world catchment --history main --at 0 --name donor --to 16 --change '{"policy":"baseline"}'
  donor_digest=$(
    "$bin" --json show --root "$history" --world catchment --history donor |
      python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["head"] == 16; print(row["digest"])'
  )
  "$bin" --json fork --root "$history" --world catchment --history main --at 0 --name learner --to 7 --lesson-from donor --lesson-digest "$donor_digest"
)
```

`--at` tells `fork` how many parent steps are already complete; `--to` is the requested child endpoint, not a count of additional steps. This experiment branches at genesis to add the lesson to the policy before any choices are made. The learner's direct parent is `main`, not `donor`. The donor uses `baseline` to supply evidence of a refusal under the same rain profile. The learner and control both use `adaptive`. The pinned input is the donor's verified lesson, not the donor's action at step 7. The built-in Catchment lesson reader checks the named donor and digest before making a branch (`cmd/origin-world/packs/catchment/lesson.go` from the source root).

## Compare the observation before the action

```powershell
$plain = & $bin --json show --root "$history" --world catchment --history main --at 7 --from 1 --to 7 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $plain.verified -or $plain.head -ne 16) { throw 'Control could not be read' }
$taught = & $bin --json show --root "$history" --world catchment --history learner --at 7 --from 1 --to 7 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $taught.verified -or $taught.head -ne 7) { throw 'Learner could not be read' }
$pair = & $bin --json compare --root "$history" --world catchment --history main --other learner | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { throw 'Comparison failed' }
$pair.comparisons[0].rows[7]
```

With Bash, read the same windows and comparison, and check the exit codes:

```bash
"$bin" --json show --root "$history" --world catchment --history main --at 7 --from 1 --to 7 &&
  "$bin" --json show --root "$history" --world catchment --history learner --at 7 --from 1 --to 7 &&
  "$bin" --json compare --root "$history" --world catchment --history main --other learner
```

Both views show `step: 7`; require `verified: true`, `head: 16` on `main` and `head: 7` on `learner`. Only `learner` ends there. The `state` and the step `events[].details` show `collect/denied` for the control and `rest/granted` for the learner. The resident policy makes the choice; the world rule returns the outcome. A denied action in a verified view is not an error from the CLI.

Compare `state.receipt.memory.experiment.actions` on both sides. Entries 0–5 match; entry 6 has the same `percept` immediately **before** the seventh choice. The learner's `baseline_choice` at entry 6 is `collect`. Its `state.handoff_changed_choice` reports that the policy chose differently when it could use the borrowed lesson. A fork is already a record difference: the general comparison reports `through: 7` and `first_event: 0`, not that the first action changed at 0. Row 7's `delta.collect_denials` is `-1` (learner minus control), a difference in recorded denials, not evidence of improved survival or of model training. If the earlier actions, observation or profile differ in your experiment, do not attribute the whole difference to the lesson.

A `show` JSON object is an observation of the record. It cannot be supplied as the record itself; for example a step's `events[].payload: {}` is compatible with a decision computed by the default policy, and `state.store` need not represent what the resident perceived. For a portable copy of this learner and the genesis it requires, continue to [Receive a history](handoff.md).

## Replace just the seventh proposal instead

The same `rest/granted` outcome can be obtained without changing what the resident originally proposes. Keep the comparison above. With no writer active, make a separate copy and branch from six completed steps. The `actions` command offers legal replacements for the next recorded action and provides the source digest for the **selected endpoint**.

```powershell
$trial = Join-Path $work ('replacement-' + [guid]::NewGuid().ToString('N'))
Copy-Item -LiteralPath $history -Destination $trial -Recurse -ErrorAction Stop
$menu = & $bin --json actions --root "$trial" --world catchment --history main --at 6 --to 7 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $menu.step -ne 7 -or -not $menu.source_digest) { throw 'Cannot read the step-7 action menu' }
$rest = $menu.options | Where-Object id -CEQ 'rest'
if (-not $rest) { throw 'rest is not offered' }
$change = $rest.replace_input | ConvertTo-Json -Compress -Depth 10
$rows = & $bin --json fork --root "$trial" --world catchment --history main --at 6 --to 7 --name rest-at-7 --replace-input "$change" --source-digest $menu.source_digest
if ($LASTEXITCODE -ne 0) { $rows; throw 'Replacement failed; preserve the trial' }
$finish = $rows | Select-Object -Last 1 | ConvertFrom-Json
if ($finish.type -cne 'end' -or $finish.replace_input.complete -ne $true) { throw 'Replacement did not finish' }

$child = & $bin --json show --root "$trial" --world catchment --history rest-at-7 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $child.verified -or $child.head -ne 7) { throw 'Replacement child does not verify' }
$result = & $bin --json compare --root "$trial" --world catchment --history main --other rest-at-7 --at 7 | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $result.research) { throw 'Proposal comparison failed' }
$result.research | ConvertTo-Json -Depth 5
```

**Linux Bash**

```bash
(
  set -euo pipefail
  trial_home=$(mktemp -d "$work/replacement.XXXXXXXX")
  trial="$trial_home/source"
  cp -R -- "$history" "$trial"
  "$bin" --json actions --root "$trial" --world catchment --history main --at 6 --to 7 > "$trial_home/menu.json"
  endpoint=$(python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["step"] == 7; print(row["source_digest"])' < "$trial_home/menu.json")
  change=$(python3 -B -c 'import json, sys; row = json.load(sys.stdin); print(json.dumps(next(option["replace_input"] for option in row["options"] if option["id"] == "rest")))' < "$trial_home/menu.json")
  "$bin" --json fork --root "$trial" --world catchment --history main --at 6 --to 7 --name rest-at-7 --replace-input "$change" --source-digest "$endpoint" > "$trial_home/fork.jsonl"
  python3 -B -c 'import json, sys; row = json.loads(sys.stdin.readlines()[-1]); assert row["type"] == "end" and row["replace_input"]["complete"]' < "$trial_home/fork.jsonl"
  "$bin" --json show --root "$trial" --world catchment --history rest-at-7 |
    python3 -B -c 'import json, sys; row = json.load(sys.stdin); assert row["verified"] and row["head"] == 7'
  "$bin" --json compare --root "$trial" --world catchment --history main --other rest-at-7 --at 7
)
```

Look for `research.at: 7`, `parent.choice: "collect"` and `parent.outcome: "denied"`, `child_original: "collect"`, and `external.choice: "rest"` with `external.outcome: "granted"`. `autonomous.status: "none"` means this comparison has no later autonomous choices; it does not say later choices would be equal. The `compare --at 7` form asks for the replacement comparison for a direct parent and child. Use plain `compare` for the earlier lesson experiment.

The `show --at 7` digest of the 16-step control is still a whole-head digest; it is **not** the endpoint pin from `actions`. If you substitute it for `$menu.source_digest`, replacement is refused as invalid rather than creating the child. Reread the action menu after changing the source or range. To investigate a longer range, keep in mind that the replacement path can reuse eligible **recorded inputs**, not saved outcomes; it refuses inputs such as model calls, direct resident answers and one-time material rather than repeating them. Check the child boundary before interpreting any suffix. See [Recover an interrupted history](recover.md) on a refusal or incomplete execution.
