# Check a Cistern declaration before running it

The [Cistern handoff](../../docs/workflows/README.md) starts by authoring an
`aion.json` and an independently defined `host-roster.json`. Use
`sanctify-aion` to check that a declaration matches the intended host's roster
before creating a journal or starting a provider. You don't have to compile
the target host into the checker. For a real handoff, get the roster directly
from the intended host's operator. Two matching files sent together do not
establish who made them.

## Try it from the source root

Use Go 1.23+ and PowerShell 7 on Windows or Linux. No model, endpoint, or key is
needed. The second check removes one binding from a temporary copy of the
roster; the original declaration and roster stay intact.

~~~powershell
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-aion-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work
$cistern = Join-Path $work $(if ($IsWindows) { 'cistern.exe' } else { 'cistern' })
$checker = Join-Path $work $(if ($IsWindows) { 'sanctify-aion.exe' } else { 'sanctify-aion' })

go build -p=1 -mod=readonly -o $cistern ./hosts/cistern/cmd/cistern
if ($LASTEXITCODE -ne 0) { throw 'cistern build failed' }
go build -p=1 -mod=readonly -o $checker ./cmd/sanctify-aion
if ($LASTEXITCODE -ne 0) { throw 'sanctify-aion build failed' }

$trial = Join-Path $work 'authored'
& $cistern author -out $trial
if ($LASTEXITCODE -ne 0) { throw 'cistern author failed' }
$aion = Join-Path $trial 'aion.json'
$roster = Join-Path $trial 'host-roster.json'

& $checker -roster $roster $aion
if ($LASTEXITCODE -ne 0) { throw 'the authored declaration was refused' }

$altered = Join-Path $work 'host-roster-missing-wait.json'
$document = Get-Content -LiteralPath $roster -Raw | ConvertFrom-Json
$remainingBindings = @($document.bindings | Where-Object { $_.implementation -cne 'cistern/wait-v1' })
if ($remainingBindings.Count -ne ($document.bindings.Count - 1)) { throw 'expected one wait binding' }
$document.bindings = $remainingBindings
ConvertTo-Json -InputObject $document -Depth 20 | Set-Content -LiteralPath $altered -Encoding utf8NoBOM
& $checker -roster $altered $aion
if ($LASTEXITCODE -ne 1) { throw 'expected declaration refusal (exit 1)' }
~~~

Expect `1 admitted, 0 refused` (exit 0), then `0 admitted, 1 refused`
(exit 1) with `cistern/wait-v1` named in the refusal. Exit 2 instead means
the arguments, input path, or roster itself could not be used. If you pass
one or more `-roster` files, they replace the bundled default.

Each directory argument must contain an `aion.json` somewhere beneath it. A
`manifest.json` does not count, and verification does not install the world.

**What it proves.** The strict loader accepted the declaration against those
written contracts. It did not inspect or run the host implementations, verify
a journal, or authenticate the roster's author. To run a world and verify its
history, see the [Cistern handoff](../../docs/workflows/README.md). Roster
formats 1 and 2 cannot supply executable value readers. For declarations that
need them, see the [typed Go host](../../hosts/hosted-values/world.go).
