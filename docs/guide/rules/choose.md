# Choose how to change a world

Decide whether to change an input, write a new rule, build a host, or check whether a host declares the contracts your world needs.

## Pick the smallest change that answers your question

| What needs to change? | Use | What to keep |
| --- | --- | --- |
| A setting the installed world already offers | Start with the Catchment branch below. | The verified parent and the exact change |
| One small deterministic rule with JSON inputs and no outside services | [Edit a Starlark rule](edit-a-task.md). A compatible executable runs it; the example template comes from the source tree. | Original and successor rule bytes, in order, and the history |
| Your own world mechanics, written in Go | [Build a local Go world](build-a-go-world.md). The executable compiles and runs trusted Go source. | The author directory, its inputs, and its matching histories |
| A standalone application built on existing Go rules | [Generate and adapt a Catchment host](build-a-catchment-host.md). Build its own executable; it does not use the installed world's history format. | The host build and source, its dependencies, and its own journal |
| A Realm declaration that needs to match a host's installed contracts | [Check an Aion declaration](prepare-a-worldpack.md). A roster check does not run a world. | The declaration and the intended host's roster |

If only the decision-maker changes, keep the law. A chooser selects a permitted action; the law settles it. Installed decision seats are wired into specific worlds, not supplied by adding a key to a world declaration. You do not need to add anything to the compiled catalogue to experiment locally.

## Check what can accept your input

- **Compiled worlds.** `cmd/origin-world/packs/installed.go` registers ten built-ins. Run `origin-world --json list` and look for the exact ID in the `catalog` row's `worlds`. An absent ID means it is not installed in that executable, not that a local rule is incompatible. See [Installed worlds](../reference/worlds.md).
- **Local Go.** `new` writes a template. `run`, `show`, and `fork` with `--trusted-author` compile and execute Go you explicitly trust; even a read is not sandboxed. If source or compilation fails, check for `world.json`, the Go rule, and declared data files. The advisory exam in `open` can pass the checks it ran while reporting that `conserves` was absent and conservation was not checked. It is not an external package safety review.
- **Installation plans.** `ExplainPlanned` matches caller-compiled `InstallationOffer` values by `world`, `resident_profile`, `device_profile`, and allowed `phase_limit`. A missing tuple or out-of-range limit reports `no matching offer`. A successful preflight assembles static configuration without opening stores, creating devices, calling providers, or running phases. It neither discovers offers nor certifies outside packages. See [Installation and call budgeting](../runtime/installation-and-callbudget.md).

Service startup and recovery on an existing `supervision.Host` are a different boundary: `ServiceStatus` has `pending` and `revoked` fields, and pending work or revocation can hold recovery. That is not an installation eligibility check.

## Test a setting without writing code

Follow [First run](../start/first-run.md) through the three-step Catchment readback. Keep its PowerShell 7.3+ session, with `$bin` and `$history` set. The following uses the fresh `main` at head 3 and assumes no other writer is active. Call the child `shifted`; if you have already used that name, start in a fresh history root or use a new child name throughout.

Catchment's `profile` selects one of four authored schedules. Change it from `current` to `shifted` at step 0; this is a new child, not a change to the running parent. The policy stays `adaptive`.

```powershell
function Read-Catchment([string]$Name) {
    $row = & $bin --json show --root "$history" --world catchment --history $Name --at 3 |
        ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or -not $row.verified -or $row.step -ne 3 -or $row.head -ne 3) {
        throw "Could not verify $Name at head 3"
    }
    $row
}

$before = Read-Catchment main
& $bin --json fork --root "$history" --world catchment --history main --at 0 --name shifted --change '{"profile":"shifted"}' --to 3
if ($LASTEXITCODE -ne 0) { throw 'Fork did not reach step 3' }
$child = Read-Catchment shifted
$after = Read-Catchment main

if ($before.state.profile -ne 'current' -or $after.digest -ne $before.digest -or
    $child.state.profile -ne 'shifted' -or $child.state.policy -ne $before.state.policy -or
    $before.state.rain -le 0 -or $child.state.rain -ne 0) {
    throw 'The readback does not show the expected schedule change on an unchanged parent'
}
```

Step 3 corresponds to zero-based moment 2. In the current schedule it rains at that moment; in the shifted schedule the first rain is at moment 4. This check uses `state.rain`, not the resident's later water reserve, which can also depend on its actions.

Trying `--at 1` instead of `--at 0` with a fresh child name must fail: `profile` is a start-only control. A refusal means the edit is not available at that cut. If you want a schedule the installed world does not offer, [change the host's rain callback](build-a-catchment-host.md) rather than trying to put a new schedule in `--change`.
