# Adapt a standalone Catchment host

Generate your own Go executable, change its rain schedule, and verify that the changed rule cannot replay the original journal.

## Build and run the original host

Use the root of a complete ORIGIN source tree, Go 1.26.7, Python 3.9 or later, and PowerShell 7 on Windows. Use an ordinary local directory outside the source tree, with no symlinks or junctions in its path. The experiment itself needs no model, server, account, or `origin-world` executable. Go needs the pinned dependencies available to build.

The generator at `scripts/new-catchment-host.py` copies the production host sources from `hosts/catchment` into a new Go module. The generated module is separate from the source checkout but still uses it through a local `replace` in `go.mod`. Keep that checkout available at the recorded path. The module name `example.invalid/catchment-host` is a local identifier, not a dependency download address.

```powershell
$lab = Join-Path ([IO.Path]::GetTempPath()) ('origin-rain-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $lab -ErrorAction Stop
$hostSource = Join-Path $lab 'host'
python -B scripts/new-catchment-host.py "$hostSource"
if ($LASTEXITCODE -ne 0) { throw 'Could not generate the host' }

function Build-Catchment([string]$OutputPath) {
    $previousGoWork = $env:GOWORK
    try {
        $env:GOWORK = 'off'
        go -C "$hostSource" build -mod=readonly -p=1 -o "$OutputPath" ./cmd/catchment
        if ($LASTEXITCODE -ne 0) { throw "Catchment build failed: $OutputPath" }
    } finally {
        $env:GOWORK = $previousGoWork
    }
}

function Invoke-Catchment([string]$Executable) {
    $lines = & $Executable @args
    if ($LASTEXITCODE -ne 0) { throw ($lines -join [Environment]::NewLine) }
    $lines
}

$original = Join-Path $lab 'catchment-original.exe'
$originalRun = Join-Path $lab 'original-run'
Build-Catchment "$original"
Invoke-Catchment "$original" new -out "$originalRun"
$originalReport = Invoke-Catchment "$original" run -out "$originalRun"
Invoke-Catchment "$original" verify -out "$originalRun"
```

The runner reads its own journal, not a history library from `origin-world`. This example uses the `new`, `run`, and `verify` paths, not the separate `experiment-*` configuration.

## Give the host a different rain schedule

The original host rains at zero-based moments 2, 7 and 11. Change the schedule to rain every four moments starting at moment 2: **2, 6, 10, 14** over the 16-moment run. Edit only the **generated** `law.go`. The callback is passed to `worldpack/catchment.DefaultPlan` and wired into `BindingsForRain`; it changes when it rains, not the quantity of rain or the resident's policy.

```powershell
$law = Join-Path $hostSource 'law.go'
$source = [IO.File]::ReadAllText($law)
if (-not $source.Contains('return RainMoments[moment]')) { throw 'The original rain callback was not found' }
[IO.File]::WriteAllText($law, $source.Replace('return RainMoments[moment]', 'return moment%4 == 2'),
                       [Text.UTF8Encoding]::new($false))

$periodic = Join-Path $lab 'catchment-periodic.exe'
$periodicRun = Join-Path $lab 'periodic-run'
Build-Catchment "$periodic"
Invoke-Catchment "$periodic" new -out "$periodicRun"
$periodicReport = Invoke-Catchment "$periodic" run -out "$periodicRun"
Invoke-Catchment "$periodic" verify -out "$periodicRun"
```

Both matching verifications should report `verified deeds=65` and `provider_route=disabled`. A successful verification does not say which schedule you built. Check the actual per-moment receipts before drawing a conclusion.

## Check water at the first changed moment

The run prints JSON receipts and a plain-text summary. Read moments 5 and 6 from each report, original first:

```powershell
foreach ($report in $originalReport, $periodicReport) {
    $report | Where-Object { $_.StartsWith('{') } | ConvertFrom-Json |
        Where-Object { $_.moment -in 5, 6 } |
        Select-Object moment, rain_input, proposed, outcome, transfer,
            @{Name='store';Expression={$_.world.store}},
            @{Name='reserve';Expression={$_.world.reserve}} |
        Format-Table
}
```

| Build | Moment | Rain | Proposal and ruling | Transfer | End store | End reserve |
| --- | ---: | ---: | --- | ---: | ---: | ---: |
| Original | 5 | 0 | `rest/granted` | 0 | 1 | 1 |
| Periodic | 5 | 0 | `rest/granted` | 0 | 1 | 1 |
| Original | 6 | 0 | `collect/denied` | 0 | 1 | 0 |
| Periodic | 6 | 4 | `collect/granted` | 2 | 3 | 2 |

Moment 5 is the control. At moment 6 with periodic rain, the world has `1 + 4 = 5` store units before the action and `5 - 2 = 3` after collection. The original has only one store unit and denies the two-unit transfer. `world.store` is an observer's reading, not a value given to the resident. If the builds do not differ at moment 6, check that the edited file is inside `$hostSource`, then check that you built a second executable and ran it with a fresh journal.

Try reading the original journal with the periodic build:

```powershell
& {
    $PSNativeCommandUseErrorActionPreference = $false
    & $periodic verify -out "$originalRun"
    if ($LASTEXITCODE -ne 1) { throw 'Expected wrong-rule verification to exit 1' }
}
```

Expect `replay diverged` at `world_time` 6, when the original rain-forcing deed records store 1 and the modified rule computes 5 **before** the collection decision. A missing file or permission error is not the expected refusal. Keep each runner, source snapshot, and rule input together with its own journal. If you are unsure of a pairing, verify before resuming. Repeat comparisons in fresh directories, not by editing a saved run.

For your own deterministic schedule, use an immutable table of Boolean rain samples and document its time unit and zero point. Save the table and its inputs with the build. If you want to alter the amount rather than the timing, start from `forceRain` and `collect` in `worldpack/catchment/law.go` and make a separate stock-balance check. This authored scenario shows a local change in transfers, not calibrated hydrology or a generally better schedule.
