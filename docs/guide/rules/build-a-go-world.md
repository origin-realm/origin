# Build a local Go world

Write an alternate counter rule, compare its saved results with the original, and check what happens when the wrong source tries to replay it.

## Start with two author directories

Use a trusted `origin-world` executable, Go 1.23 or later on `PATH`, and PowerShell 7.3+. Follow [First run](../start/first-run.md) for `$bin` and `$work`. Keep both directories on an ordinary local filesystem outside the checkout. `new` uses a template shipped in the executable and refuses to overwrite a destination.

```powershell
$lab = Join-Path $work ('go-world-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $lab -ErrorAction Stop
$plain = Join-Path $lab 'plain'
$pulse = Join-Path $lab 'pulse'

function Invoke-AuthorWorld {
    $lines = & $bin @args
    if ($LASTEXITCODE -ne 0) { throw ($lines -join [Environment]::NewLine) }
    $lines | ForEach-Object { ConvertFrom-Json -InputObject $_ }
}

Invoke-AuthorWorld new "$plain" --json
Invoke-AuthorWorld new "$pulse" --json
```

The generated `world.json` declares the world ID, step limit, a `total` stock in `point`, and a numeric `rate` control in `point/step`. `world.go` implements `initial`, `advance`, `change` and `view`. The rule computes each next state from a step number, the previous state and recorded input. `change` is for a fork without advancing the clock; `view` returns the public values without committing anything.

Keep the declarations and the original source in `$plain` unchanged. Open only `$pulse/world.go` and, in `advance`, replace `s.Total += s.Rate` with:

```go
if step%2 == 0 && s.Rate < 9 {
    s.Rate++
}
s.Total += s.Rate
```

The rate starts at 2, rises to 3 on step 2 and stays at 3 on step 3. Leave the template's nonempty step-input rejection in place: no input is needed for this edit.

## Run both rules and replay their histories

```powershell
$plainRun = Invoke-AuthorWorld --json run --trusted-author "$plain" --history main --to 3
$pulseRun = Invoke-AuthorWorld --json run --trusted-author "$pulse" --history main --to 3
$plainRun, $pulseRun | ForEach-Object {
    $_ | Where-Object { $_.type -eq 'step' -and $_.step -eq 3 }
}

$left = Invoke-AuthorWorld --json show --trusted-author "$plain" --history main --at 3
$right = Invoke-AuthorWorld --json show --trusted-author "$pulse" --history main --at 3
if (-not $left.verified -or $left.head -ne 3 -or $left.state.total -ne 6 -or
    -not $right.verified -or $right.head -ne 3 -or $right.state.total -ne 8) {
    throw 'Expected verified totals of 6 and 8 at head 3'
}
```

In `run` output, the committed `step` row contains `state`, while an `end` row with `reason: "reached"` reports completion. The separate `show` replays from disk. Expect `state.rate` 2 in `plain` and 3 in `pulse`. Through step 3 the totals are **0, 2, 4, 6** versus **0, 2, 5, 8**.

The history root is `histories/<world-id>/main` inside each author directory. Do not pass `--root` with `--trusted-author`. Both `run` and `show` compile and execute native Go code, not a sandboxed rule. Use sources you trust even for a read, and do not put network calls, clocks or mutable outside files inside rule callbacks. Record external inputs before they become part of a replayable rule.

## Find the first observed difference

```powershell
$comparison = Invoke-AuthorWorld compare-authors --left-trusted-author "$plain" --left-history main --right-trusted-author "$pulse" --right-history main --json
$report = $comparison.report
$difference = $report.declared_quantities.first_observed_difference
if ($comparison.type -ne 'author-comparison' -or $report.overlap.from -ne 0 -or
    $report.overlap.to -ne 3 -or $difference.quantity -ne 'total' -or
    $difference.step -ne 2 -or $difference.left -ne 4 -or $difference.right -ne 5) {
    throw 'Expected the first total difference at step 2, with 4 versus 5'
}
$difference
```

Each side is verified with its own source. The report pins `source_digest` and `history_digest` on each side. These reads are separate snapshots, so stop live writers before comparing. The command pairs step numbers, not clocks, raw events, or actions; equal world IDs do not prove shared ancestry. On other worlds, incompatible or missing declarations can produce `declared_quantities.unavailable`. A `first_gap` before a reported difference means it may not be the earliest real difference. For a refusal, use `show` with the exact directory and history on the refused side.

The source pin covers the exact file bytes and their package-relative paths, sorted with `/` as the path separator. Earlier Windows builds used native separators for nested paths in this pin, so an older comparison receipt can report a different source digest for the same files. This does not invalidate a native history digest. Matching source pins do not establish that the same code behaves identically on different platforms.

## Refuse the wrong source, then restore the match

In `$pulse/world.go`, remove the added `if` block, leaving the original addition. Run:

```powershell
& $bin --json show --trusted-author "$pulse" --history main --at 3
```

Expect exit 1: the rule no longer reproduces step 2. A compile error is not the expected replay refusal. Restore the `if` block and run the same read again. It should verify with `head: 3`, `state.total: 8` and the same digest as `$right.digest`. Do not repair this mismatch by editing a journal. If you want to keep the incompatible law, give it a fresh directory and history. Under the matching pulse law, you can use `run --to 4` and a separate `show --at 4` to check rate 4 and total 12.

This author directory is not a new built-in world. It can run headlessly with `--trusted-author` or in its own local session via `open`. For a separate executable with its own control and history boundary, [build a standalone host](build-a-catchment-host.md).
