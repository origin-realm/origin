# Check an authored Cistern declaration against a host roster

Keep the Cistern world definition fixed and change only the roster the checker sees. You should get three distinct results: the matching contracts are admitted, the bundled roster refuses this declaration, and an explicitly missing roster is an input error. None of these checks runs the world.

## Author the two inputs

From the root of a complete source tree containing [`cmd/sanctify-aion`](../../cmd/sanctify-aion/README.md), use Go 1.26.7 and PowerShell 7. The commands below were checked on Windows; the binary names also accommodate Linux, where this sequence has not been run. No model, account, endpoint, journal, or provider key is needed. Build from one source revision; an older tree without the checker package is not interchangeable with this one.

~~~powershell
$checkWork = Join-Path ([IO.Path]::GetTempPath()) ('origin-cistern-check-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $checkWork -ErrorAction Stop
$suffix = if ($IsWindows) { '.exe' } else { '' }
$cistern = Join-Path $checkWork "cistern$suffix"
$checker = Join-Path $checkWork "sanctify-aion$suffix"
$authored = Join-Path $checkWork 'authored'

go -C hosts/cistern build -p=1 -mod=readonly -o "$cistern" ./cmd/cistern
if ($LASTEXITCODE -ne 0) { throw 'Cistern build failed' }
go build -p=1 -mod=readonly -o "$checker" ./cmd/sanctify-aion
if ($LASTEXITCODE -ne 0) { throw 'Declaration checker build failed' }
& $cistern author -out "$authored"
if ($LASTEXITCODE -ne 0) { throw 'Cistern author failed' }

$aion = Join-Path $authored 'aion.json'
$roster = Join-Path $authored 'host-roster.json'
~~~

`author` should print two `wrote` lines in the fresh directory. `aion.json` is the sealed declaration: the world identifies the laws and implementations it requires. `host-roster.json` is the Cistern host's written offering in `origin-host-roster/2` format, generated from [the host's own contract table](../../hosts/cistern/host.go). Pass both files directly; no extraction or conversion is needed. If authoring fails, use the first error, keep any partial output, and try a fresh directory after fixing the error. Do not author over a previous trial.

## Compare three results on the same declaration

Keep the same shell and run the checker binary directly to observe its own exit codes. `go run` can wrap a tool's nonzero exit and return 1 even when the tool returned 2.

~~~powershell
& {
    $PSNativeCommandUseErrorActionPreference = $false
    & $checker -roster "$roster" "$aion"
    if ($LASTEXITCODE -ne 0) { throw 'Expected admission with the Cistern roster' }

    & $checker "$aion"
    if ($LASTEXITCODE -ne 1) { throw 'Expected refusal with the bundled roster' }

    $absent = Join-Path $checkWork 'host-roster-absent.json'
    & $checker -roster "$absent" "$aion"
    if ($LASTEXITCODE -ne 2) { throw 'Expected an input error for the missing roster' }
}
~~~

| Roster selection | Exit | What to check |
| --- | ---: | --- |
| Explicit `host-roster.json` from the authoring step | 0 | `1 admitted, 0 refused`. The report names the selected roster, the declaration seal, and four laws in dependency order. This establishes declared correspondence with that roster. |
| No `-roster` | 1 | `0 admitted, 1 refused` and `no roster entry installs` in the diagnostic. Omitting the flag selects this build's bundled roster, which lacks Cistern's bindings. The declaration did not change. |
| Explicit nonexistent roster | 2 | A roster-path error naming `host-roster-absent.json`, with no admission count. Once named, the roster must be usable: the checker does not fall back to its default. |

On a refusal with an intended roster, read the first reported declaration or binding mismatch. Confirm that the roster came from the intended host operator and compare the named implementation and declared contract. On an input error, check the arguments, file paths and roster format first. Keep the original files; don't rewrite a seal or a contract to turn a refusal into an admission. To isolate **one** missing binding rather than switching the whole roster, use [the checker's copied-roster exercise](../../cmd/sanctify-aion/README.md#try-it-from-the-source-root): it removes `cistern/wait-v1` from a copy and names `law.cistern.wait` in the refusal.

## What to check next

- **Declaration inspection:** `sanctify-aion` is the file-level command. In Go, the corresponding loader is [`genesis.SummonRealmFile`](../../genesis/aion_loader.go); the Cistern author obtains the written roster from [`HostRoster`](../../hosts/cistern/host.go). A matching roster is not executable code or proof of who supplied it. Roster formats 1 and 2 cannot supply executable value readers; those belong to a [typed Go host](../../hosts/hosted-values/world.go).
- **Execution and journal verification:** The [Cistern handoff walkthrough](../workflows/README.md) supplies the real host, runs the scripted choices, and checks a closed journal with `cistern verify`. There is no journal after `author`, and the checker does not make one or pass the roster file into `cistern` at runtime. A later successful journal verification concerns recorded deeds under the specified host, not what the checker saw.
- **A control run:** Compare the history digest from [a scripted handoff](../workflows/README.md#cistern-resume-a-saved-decision) with the Cistern runner's uninterrupted `control` using the same scripted choices. Agreement concerns the history produced by those two execution paths, not why a person or model chose an action or whether an intervention would work outside the simulation.

These are Cistern's standalone declaration and journal tools, not [Catchment's history interface](../replay/README.md). Use the same source revision to revisit the experiment; do not infer compatibility from a shared filename or a declaration version such as `0.1.0`.
