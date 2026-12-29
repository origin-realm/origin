# Operate a bounded world task or study

Authorize reservoir work one phase at a time, or run a camp study using your own weather and plans.

Both commands are separate source-build tools. Run from the Go module root with Go 1.23 or later and matching dependencies. Their files are not interchangeable with each other or with an ordinary `origin-world` history.

## Tidewatch: authorize one paired phase

`tidewatch-operator` handles only the built-in `reservoirwork` profile. The default experiment first records incomplete reservoir work. Each later grant allows one paired phase of the offline fixture. There is no external provider or automatic renewal. `-trusted-operator` attests pre-existing local authority; it is not a login and cannot grant a resident access. Without it, inspection reports unavailability and effect commands refuse.

In PowerShell 7, build the executable and create a fresh installation. Use ordinary local paths, keeping cuts and request files **outside** the installation and distinct from each other.

```powershell
$study = Join-Path ([IO.Path]::GetTempPath()) ("reservoir-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $study | Out-Null
$tide = Join-Path $study 'tidewatch-operator.exe'
$installation = Join-Path $study 'installation'
go build -o $tide ./cmd/tidewatch-operator
if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
$base = @('-profile', 'reservoirwork', '-dir', $installation, '-trusted-operator')
$raw = & $tide @base -mode create
if ($LASTEXITCODE -ne 0) { throw 'Creation did not return a verified cut.' }
$report = $raw | ConvertFrom-Json
$report.goal | Select-Object state, remaining_paired_phases
```

When the default setup reports two remaining paired phases, retain its cut. **Prepare** authors the request; this verifies the cut but grants nothing and consumes no provider work. Examine the resulting request before submitting it.

```powershell
$cutBefore = Join-Path $study 'cut-before-1.json'
$request = Join-Path $study 'request-1.json'
$cutAfterGrant = Join-Path $study 'cut-after-grant-1.json'
$report.operator.cut | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $cutBefore -Encoding utf8NoBOM
$requestJson = & $tide @base -mode prepare -cut $cutBefore -request-id restore-1
if ($LASTEXITCODE -ne 0) { throw 'Request preparation failed; no grant was made.' }
$requestJson | Set-Content -LiteralPath $request -Encoding utf8NoBOM
Get-Content -LiteralPath $request
```

```powershell
$grantRaw = & $tide @base -mode submit -cut $cutBefore -request $request
if ($LASTEXITCODE -ne 0) { throw 'Grant not confirmed; inspect before retrying.' }
$grant = $grantRaw | ConvertFrom-Json
$grantId = $grant.operator.receipt.grant_id
if (!$grantId -or !$grant.operator.cut) { throw 'No usable grant and cut; inspect.' }
$grant.operator.cut | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $cutAfterGrant -Encoding utf8NoBOM

$raw = & $tide @base -mode continue -cut $cutAfterGrant -grant $grantId
if ($LASTEXITCODE -ne 0) { throw 'Advance not confirmed; inspect before retrying.' }
$report = $raw | ConvertFrom-Json
$report.goal | Select-Object state, remaining_paired_phases
$report.recovery
```

**Submit** records authority, not completion. **Continue** is where a paired phase can happen. Use the cut **after** the grant with its actual grant ID, not the pre-submit cut. To run the second phase, return to prepare using the new report, a new file for each cut and request, and `restore-2` or another fresh ID. Normal completion of the default profile shows `goal.remaining_paired_phases` moving from 2 to 1 to 0 after verified advances. Evidence in `goal.members` ties effects to actual writers; a grant ID alone is not that evidence.

If a command refuses, is interrupted, or returns `recovery`, retain the reports and original request bytes. Ask `& $tide @base -mode inspect` to check the current `goal.state` and `remaining_paired_phases`. A nonzero exit may have JSON diagnostics; a report without verified goal evidence is not proof of no progress. Recovery may establish a new cut without invoking advance. Compare the result with your retained cut and request before using the new cut; don't overwrite independent evidence with the result of inspecting a suspect copy. A stale cut doesn't authorize work, and reusing a request ID for different work is not a retry. `-private` is not needed for the ordinary exercise and is refused by `prepare`.

## Winter Lab: study a camp with your own weather

Use `winter-lab` to compare prescribed decisions in a small authored camp. The same weather and run settings make a useful comparison; changing the rules, weather, or planner is a different case. This is not field evidence, a weather or survival prediction, or a bundled historical experiment.

### Prepare the weather and select rules

Use a UTF-8 JSON object containing exactly these fields:

| Field | What to supply |
| --- | --- |
| `schema` | Integer `1`. |
| `rules` | Integer `1` or `2`, matching the run argument's suffix. |
| `days` | 1–90 rows. Each has exactly `day` (consecutive integers starting at 1), `air_millikelvin` (positive signed 32-bit integer), and `snow_water_micrometres` (nonnegative signed 32-bit integer). |

Air temperature in Celsius is `(air_millikelvin - 273150) / 1000`. Rules 1 requires a multiple of ten millikelvin; Rules 2 accepts each millikelvin. Snow is **snow-water equivalent**, not depth; one millimetre of water equals 1,000 micrometres. Zero snow is allowed and does not melt into water. Files over 64 KiB, duplicate or unknown fields, invalid numbers, wrong key case and extra JSON are refused. The exact parsed weather, including future days, is bound to the journal. Fixing one input value means starting a new run.

Choose `pilot-v1` or `pilot-v2` for eight residents; `speaking-v1`, `silent-v1`, `speaking-v2` and `silent-v2` use 24. Silent camps still allow gifts and shared work. Rules 1 commits plans in batches of five days with up to two actions per day. Rules 2 commits two days at a time, up to eight actions per day, and accounts for time and fresh meat. Exact lists and site names are printed in the resident prompts. Do not use a Rules 1 action or site in a Rules 2 run.

### Use the source study driver for fixed plans

For a reproducible plan without a model or a custom client, use Python 3 and the trusted source helper `cmd/winter-lab/study.py`. It starts the native executable you give it and does not implement the camp's rules. Supply a UTF-8 plan with `schema: 1`, a nonempty `question`, a `default` pick and optional `overrides`. Each override selects `day` and resident `id` with a full replacement `pick`. Here is the built-in documentation's Rules 1 comparison plan, with no weather substituted:

```json
{
  "schema": 1,
  "question": "Does access to a shared fire change which resident runs out of water?",
  "default": {"days": ["rest", "rest", "rest", "rest", "rest"]},
  "overrides": [
    {"day": 1, "id": 1, "pick": {"days": ["light-fire", "rest", "rest", "rest", "rest"]}},
    {"day": 1, "id": 4, "pick": {"days": ["get-water+sew-coat", "rest", "rest", "rest", "rest"]}}
  ]
}
```

In Bash, set these variables to your actual absolute paths (in particular `result` must **not** exist):

```bash
read -r -p 'Absolute path to a new Winter Lab executable: ' engine
read -r -p 'Absolute path to your weather JSON: ' weather
read -r -p 'Absolute path to your plan JSON: ' plan
read -r -p 'Absolute path to a nonexistent results directory: ' result
go build -o "$engine" ./cmd/winter-lab
python3 cmd/winter-lab/study.py --engine "$engine" --weather "$weather" --plan "$plan" --run pilot-v1 --out "$result"
```

Keep `forcing.json`, `plan.json` and the `.winterlab.journal` together. `study.json` includes fingerprints and unused overrides and is written only after `replay.json` and `effects.json` return successfully. An unused override is not a plan the resident carried out. Take the same route with a new output directory for another plan. The report alone cannot reopen a journal.

### Connect your own controller

The executable accepts `serve|replay|replay-prefix|effects WEATHER.json DIRECTORY RUN`, with the same file, directory and run on every invocation. Start `serve` on a new empty directory. It exchanges JSON lines on stdin and stdout, not over a socket:

1. Read each `asks` line. Forward only the intended resident's `prompt` to its planner. Each ask has `day`, `id`, `lane` and `input_sha256`. The caller is trusted with all asks; individual planners need not see each other's.
2. Send one JSON array and a newline, in **the same order**, with one object per ask. Each object echoes `day`, `id`, `input_sha256` and supplies `pick`. `pick.days` has exactly five strings for Rules 1 or two for Rules 2, even near the season's end. Each string is at most 120 code points. Optional `note` and `say` are at most 400 code points; `to` and `teach` name recipient IDs. Interactions require a different, living resident at the same site. Do not add client metadata. The input line buffer is 1 MiB.
3. Save the full array before sending. If disconnected after a durable dawn, reopen `serve` on the original inputs. It emits the same asks and `applied` count. Send the full array with those already applied choices intact. A changed applied answer is refused before new plans are written.
4. A final line has `done: true` and a `prefix` anchor. Now use `replay` and `effects`. If the run is intact but unfinished, `replay-prefix` shows `Complete: false` and the open dawn if present. It doesn't repair a torn journal or invent missing decisions.

### Check what the effect actually shows

Use `Rounds[].LookPositions`, `EventPositions` and `SettlePosition` in the replay to tie plans and settlements to native records. Match an effects row's `SourceDeed` to its settlement. `Source` identifies the removed provider, or zero for all other providers to that receiver. `WouldDie` is the modeled death day under the recorded plans; zero means no death **within the checked prefix**. `CensoredAt` marks the dawn where a resident is now alive but has no recorded plan, so the shadow stops.

In Rules 1 a lit accessible fire can waive snow and wood for water; a waiver is not melting. In Rules 2 a staffed fire does not substitute for snow and wood. The effects check omits selected direct aid under the same recorded plans. It does not remove a campmate, let anyone replan, or support a real-world causal claim. Older recordings with a different rule identity do not reopen under this tool; retain their matching reader rather than editing the journal.
