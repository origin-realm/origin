# Tidewatch operator

Run these PowerShell 7 commands from the module root. The command only accepts `-profile reservoirwork`. It uses a bounded offline provider; each grant covers one paired phase.

With the defaults shown, `create` enables services and runs and verifies one initial `fill-first` phase. This initial work is separate from the later phases authorized by grants.

```powershell
$ErrorActionPreference = 'Stop'
$work = Join-Path ([IO.Path]::GetTempPath()) ('reservoirwork-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $work | Out-Null
$exe = Join-Path $work 'tidewatch-operator.exe'
$installation = Join-Path $work 'installation'
go build -o $exe ./cmd/tidewatch-operator
if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
$common = @('-profile', 'reservoirwork', '-dir', $installation, '-trusted-operator')
$createRaw = & $exe @common -mode create
if ($LASTEXITCODE -ne 0) { throw 'Creation not confirmed; inspect before retrying.' }
$report = $createRaw | ConvertFrom-Json
if (-not $report.operator.cut) { throw 'Creation returned no cut; inspect.' }
```

Save only `operator.cut` in the cut file, outside the installation. `prepare` verifies that retained cut and prints a uniquely named request without granting work or changing the installation. Examine the request before submitting it.

```powershell
$requestId = 'restore-1'
$cutBefore = Join-Path $work "cut-before-$requestId.json"
$request = Join-Path $work "request-$requestId.json"
$cutAfterGrant = Join-Path $work "cut-after-grant-$requestId.json"
if ((Test-Path -LiteralPath $cutBefore, $request, $cutAfterGrant) -contains $true) {
    throw 'Use a fresh request ID; retain the existing cut and request files.'
}
$report.operator.cut | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $cutBefore -Encoding utf8NoBOM
$requestRaw = & $exe @common -mode prepare -cut $cutBefore -request-id $requestId
if ($LASTEXITCODE -ne 0) { throw 'Request preparation failed; do not submit.' }
$requestRaw | Set-Content -LiteralPath $request -Encoding utf8NoBOM
Get-Content -LiteralPath $request
```

Submit to record authority, not completion. Use a separate cut file and the actual grant ID from the receipt for `continue`. JSON in a refused submission can contain the observed cut, not an authorized replacement for the retained cut.

```powershell
$grantRaw = & $exe @common -mode submit -cut $cutBefore -request $request
if ($LASTEXITCODE -ne 0) { throw 'Grant not confirmed; inspect before retrying.' }
$grant = $grantRaw | ConvertFrom-Json
$receipt = $grant.operator.receipt
if ($grant.recovery -or -not $grant.operator.cut -or -not $receipt.receipt_id -or
    -not $receipt.grant_id -or $receipt.request_id -cne $requestId) {
    throw 'No usable cut and matching grant receipt; inspect before continuing.'
}
$grantRaw | Set-Content -LiteralPath (Join-Path $work "grant-$requestId.json") -Encoding utf8NoBOM
$grant.operator.cut | ConvertTo-Json -Depth 12 | Set-Content -LiteralPath $cutAfterGrant -Encoding utf8NoBOM

$advanceRaw = & $exe @common -mode continue -cut $cutAfterGrant -grant $receipt.grant_id
if ($LASTEXITCODE -ne 0) { throw 'Advance not confirmed; inspect before retrying.' }
$advance = $advanceRaw | ConvertFrom-Json
if ($advance.recovery -or -not $advance.operator.cut -or
    $advance.operator.progress.completed -ne 1 -or -not $advance.operator.progress.fresh_replay_completed) {
    throw 'No verified advance; inspect before continuing.'
}
$advanceRaw | Set-Content -LiteralPath (Join-Path $work "advance-$requestId.json") -Encoding utf8NoBOM
$report = $advance
$report.goal
```

If the goal still needs work, use the new report and a fresh ID (for example, `restore-2`) in the prepare and submit steps so the files stay distinct. After a refusal, interruption or recovery, stop and retain the original cuts, request bytes and available reports. Run `& $exe @common -mode inspect` and check its exit status, `goal.state` and `goal.remaining_paired_phases`. Failure is not proof that nothing was recorded, and recovery is not an advance. Compare the inspected cut with the retained evidence before deciding how to resume; do not overwrite an independent cut with an observed one. For an exact retry, use the original request bytes, not a newly prepared request with a reused ID. To resume a granted phase, use the current verified cut and a matching unfinished grant.

`-trusted-operator` attests local operator access; it is not a login. Without it there is no goal evidence or effect. `-private` is unnecessary for ordinary work and is not accepted by `prepare`.
