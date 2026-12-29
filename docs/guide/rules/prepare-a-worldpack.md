# Check and run an Aion declaration

Check a Cistern declaration against your intended host, show why a missing binding is refused, then run and verify the world with the real host.

## Know what the three files mean

- `aion.json` is a sealed Genesis Realm declaration. It defines the initial world and names the contracts its laws need. It does not contain the implementation of those laws.
- `host-roster.json` is the host operator's written offer, not the host itself. The Cistern authoring command writes a sample of both sides. For someone else's deployment, obtain the roster independently from the intended host operator.
- `world.json` in a local Go author directory or a built-in `origin-world` pack declares that world's controls, quantities and other presentation metadata. It is not an Aion file, and a catalogue entry is not required to run a standalone Cistern.

## Author a fresh declaration and roster

Use PowerShell 7, Go 1.23 or later (reference toolchain 1.26.7), and the root of a complete ORIGIN source tree on Windows or Linux. Build both commands from the same source. This exercise needs no provider, network service, or account.

```powershell
$lab = Join-Path ([IO.Path]::GetTempPath()) ('origin-aion-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $lab -ErrorAction Stop
$suffix = if ($IsWindows) { '.exe' } else { '' }
$cistern = Join-Path $lab "cistern$suffix"
$checker = Join-Path $lab "sanctify-aion$suffix"
$trial = Join-Path $lab 'authored'

go build -p=1 -mod=readonly -o "$cistern" ./hosts/cistern/cmd/cistern
if ($LASTEXITCODE -ne 0) { throw 'Cistern build failed' }
go build -p=1 -mod=readonly -o "$checker" ./cmd/sanctify-aion
if ($LASTEXITCODE -ne 0) { throw 'Declaration checker build failed' }

& $cistern author -out "$trial"
if ($LASTEXITCODE -ne 0) { throw 'Cistern author failed' }
$aion = Join-Path $trial 'aion.json'
$roster = Join-Path $trial 'host-roster.json'
```

Expect two `wrote` lines. At this point there is no world journal. If authoring fails, preserve any partial output and use a fresh directory after correcting the error.

## Refuse a host offer that is missing a law

Run the checker with the intended roster. Then remove only `cistern/wait-v1` from a working copy of the offer and check exactly the same declaration again.

```powershell
& $checker -roster "$roster" "$aion"
if ($LASTEXITCODE -ne 0) { throw 'The matching roster was refused' }

$changedRoster = Join-Path $lab 'host-roster-missing-wait.json'
$offer = Get-Content -LiteralPath $roster -Raw -ErrorAction Stop | ConvertFrom-Json
$bindings = @($offer.bindings | Where-Object { $_.implementation -cne 'cistern/wait-v1' })
if ($bindings.Count -ne ($offer.bindings.Count - 1)) { throw 'Expected one matching wait binding' }
$offer.bindings = $bindings
$offer | ConvertTo-Json -Depth 20 | Set-Content -LiteralPath $changedRoster -Encoding utf8NoBOM -ErrorAction Stop
& {
    $PSNativeCommandUseErrorActionPreference = $false
    & $checker -roster "$changedRoster" "$aion"
    if ($LASTEXITCODE -ne 1) { throw 'Expected a declaration refusal' }
}
```

| Result | What it means |
| --- | --- |
| Exit 0, `1 admitted, 0 refused`, four laws in dependency order | The declaration matches the supplied written offer. |
| Exit 1, `0 admitted, 1 refused`, with `cistern/wait-v1` and `law.cistern.wait` in the diagnostic | The edited offer is usable but does not supply the named law. |
| Exit 2 | The checker could not use the command arguments, input paths, or roster. This is not a ruling about the declaration. |

Supplying `-roster` replaces the bundled roster; an absent explicit path is an error, not a fallback. With no flag, the bundled roster does not supply this Cistern's contracts. When a real declaration is refused, check the law, binding, version and declared read/write contract against the host operator's offering. Do not edit a seal to force admission.

The checker calls `genesis.SummonRealmFile` under the supplied registry. It checks the declaration and contract correspondence, not executable behavior, journal continuity, or who authored the roster. The roster formats `origin-host-roster/1` and `origin-host-roster/2` do not supply executable value readers. A Go host that needs those supplies real readers to `genesis.SummonRealmFileWithValues`; see `hosts/hosted-values/world.go`.

## Run with the actual Cistern host

Keep the original declaration and run the built host, not the checker. The host supplies compiled Cistern bindings; it does not accept the edited roster from the experiment. Use the built-in scripted choices so this exercise never contacts a provider.

```powershell
$journal = Join-Path $trial 'world.jsonl'
$attempts = Join-Path $trial 'attempts'
$run = @('-aion', $aion, '-journal', $journal, '-attempts', $attempts)

& $cistern prepare @run -provider scripted
if ($LASTEXITCODE -ne 0) { throw 'Could not prepare the first decision' }
& $cistern continue @run -provider scripted
if ($LASTEXITCODE -ne 0) { throw 'Could not finish the scripted run' }
& $cistern verify -aion "$aion" -journal "$journal"
if ($LASTEXITCODE -ne 0) { throw 'The saved journal did not verify' }
& $cistern why -aion "$aion" -journal "$journal" -event prayer-cistern-004
if ($LASTEXITCODE -ne 0) { throw 'Could not read the recorded denial' }
```

The verifier should print `verified deeds=13`, `Level:6` and `provider_route=disabled`. The `why` record identifies the denied `overfill` with `reason_class: "invariant-violation"`, `law_id: "law.cistern.overfill"` and `state_unchanged: true`. Admission did not establish these results: the real host settled the actions and verification independently recalculated the recorded effects. Keep `aion.json`, `world.jsonl` and `attempts/` together to revisit a saved execution. Do not give these files to the CLI's installed `cistern` pack and expect it to mount them.

## Connect the right layer in your own Go project

- To change actual Cistern rules, start from `worldpack/cistern/world.go` and `worldpack/cistern/law.go`. The standalone adapter in `hosts/cistern/host.go` provides `HostRoster` and binds the rules in Go. Point a fresh host run at its matching declaration. A roster edit alone cannot change the outcome of a law.
- For trusted additions to an existing Realm, `worldpack/realm` is a Go library, not the catalogue or the Aion checker. `Capture` takes already obtained bytes and independently supplied identities; `Resolve` takes the captured closure, expectations, and a `*kernel.Host`. Its `origin-realm-additions/1` format allows new components, archetypes and initial entities against an exact base. It does not accept law replacement or alter a running history. A resolved package can `BeginFresh` in a new carrier; it is not an installer for an existing binary.
- To integrate a built-in world in a custom executable, maintainers provide a trusted Go package in `cmd/origin-world/packs/<id>/`. The ordinary adapter requires `New() pack.World`; `worldpack/pack.World` includes Go callbacks as well as declarations. To develop without rebuilding the catalogue, use [a local Go author directory](build-a-go-world.md).

For catalogue maintainers only, the source-only registry tool in `cmd/origin-world/packs/internal/installgen/cmd/install` has three modes: omitting the mode flag checks the active registry, `-out` renders a new candidate, and `-verify` checks a reviewed candidate without adopting it. From the source root, render to a fresh absolute `.go` path in an existing scratch directory outside the checkout. Review the diff, then use `-verify` with the same path instead of `-out`:

```text
go -C cmd/origin-world run -mod=readonly -buildvcs=false ./packs/internal/installgen/cmd/install -root ./packs -verify /absolute/scratch/installed-candidate.go
```

`Registry candidate verified; installed.go unchanged.` means the candidate matched the pack layout and markers, and `./packs` built with the checked bytes temporarily in place of `installed.go`. The verification build is offline and needs cached dependencies plus ordinary local cache and temporary directories outside the checkout. A mismatch calls for a fresh render and review; on a build failure, inspect the compiler diagnostic before adopting anything. The check does not run pack code, validate world IDs or replay, or load a plug-in into an existing executable.
