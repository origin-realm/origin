# Explore installed worlds

List the worlds in your executable, pick one by its exact ID, and read or branch a saved run without confusing it with a separate model or host.

## Ask the executable what is installed

Use the PowerShell variables from [First run](../start/first-run.md). For the examples that pass JSON to the executable, use PowerShell 7.3 or later with default native argument passing.

```powershell
& $bin --json list --root "$history"
& $bin --json list --root "$history" --world catchment
```

Read the `catalog` row's `worlds`. The world ID selects its rule; the display name does not. For that ID, check its `histories`, `controls`, `seats`, and `steps` before calling `run` or `fork`. A seat is an offered role, not an active external model connection. Use `show` to verify an installed history and select an earlier state without moving the head. See [World CLI](../runtime/cli.md) for exact selectors, output rows, and write failures.

## Choose a world by the decision you want to test

These are the IDs in the compiled catalogue. Use your executable's `list` if it differs.

| ID | What to read | What you can change |
| --- | --- | --- |
| `catchment` | Follow 16 steps of rainfall, collection, and refusals. Read `reserve`, `store`, `effort`, and the last `choice`, `outcome` and `reason`. | Fork at step zero to set `policy` (`baseline` or `adaptive`) or `profile` (`current`, `shifted`, `clustered` or `sparse`). The [Catchment comparison](../histories/branch-and-compare.md) separates a learned decision from a one-step intervention. |
| `cistern` | Follow six actions that fill, drain, wait, or try to overfill a vessel. Read `level`, `choice`, `outcome` and `reason`. A valid but denied action spends one turn without exceeding capacity. | Set the next action with `--input '{"choice":"fill"}'` on a one-step run, or `--change '{"choice":"fill"}'` when forking. This is not the standalone host's declaration or attempt journal. |
| `bellquay` | In four turns, see Ren and Mira claim, attend, fulfil or withdraw from scheduled bell duties. Read `low_holder`, `low_status`, `high_holder`, `high_status` and `register`. | Choose a public action such as `mira-claim-low` with the `choice` field of `run --input` or `fork --change`; a rejected choice still uses one turn. The public view is not either keeper's private record. |
| `press` | Count the remaining `ink` and `printed` sheets across up to 12 shifts, starting with 13 ink units. | On a child history, set the Boolean `light_plate`. The ordinary shift does not accept manual run input. |
| `sensory` | Follow a model cell for 28 steps. Read `site`, `energy`, `signal`, `vigor`, `uptake` and `drawn` separately. The signal is a ligand, not food. | Fork at step zero with `{"policy":"baseline"}` or `{"policy":"adaptive"}`. The installed shifting habitat is fixed; use the [Go pack](worldpacks.md) for other scenarios and controls. |
| `tidewatch` | Step the authored tide rule for up to 64 watches and read `tide`, `stage` and `watches`. | No adjustable controls or manual input. The point scale is part of the simulation, not measured tide heights or a local forecast. |
| `snowpass` | Follow a guided crossing through 60 five-day steps of generated weather. Inspect `alive`, `distance`, `score` and committed direction or blocked-step events. | Set `direction` on a one-step run or on an ordinary fork for the next step only. On a fork you can instead set `route` to exactly all remaining space-separated moves through step 60. `Z` means stay. A changed step does not replan subsequent default actions. When an attempted move is blocked, the rule tries the current cell; if both are barred, dates advance without further travel. Use [the CLI's replacement mode](../runtime/cli.md) to replace an already recorded input rather than changing the remaining route. |
| `witness` | Record a controller's observation, choice and observed result. Read `status`, `observation`, `choice`, `receipt`, `cognition` and encounter counts. | Supply one input operation with its exact current cursor. Empty turns do not create observations; forks must be empty and cannot cut through an unfinished encounter. The ledger does not run the outside world or prove the truth of a reported observation. |
| `solar` | Track the SF3 star over 100 steps of 45.7 Myr. Read `luminosity_W`, `radius_m`, `alpha` and `daily_mean_TOA_W_m2` under fixed glacial orbital geometry. | Fork to turn `cno` off (not back on), or set `alpha` from 1.01 to 2.99. Changing controls affects later steps, not the star's structure already saved at the cut. |
| `orbit` | Read `eccentricity`, `obliquity_deg`, `perihelion_deg` and `years_before_start` in a frozen ten-body integration, up to 210 steps of 100 Julian years backward. | No adjustable controls or step input. This run changes the orbit; the `solar` world does not. See [Solar evolution and orbital light](../worlds/solar.md) for model inputs and limits. |

## Run both plates from the same starting state

Use a fresh history library under the work directory from First run. In this example the standard plate takes five sheets and leaves one unit of ink. The light plate uses two units per sheet, so its branch takes six sheets and also leaves one unit. Both histories record six shifts.

```powershell
$plateHistory = Join-Path $work 'plates'
if (Test-Path -LiteralPath $plateHistory) { throw 'Choose a new history path.' }
& $bin --json run --root "$plateHistory" --world press --history standard --to 6
if ($LASTEXITCODE -ne 0) { throw 'Read the saved head before retrying.' }
& $bin --json fork --root "$plateHistory" --world press --history standard --at 0 --name light --change '{"light_plate":true}' --to 6
if ($LASTEXITCODE -ne 0) { throw 'Check whether the child was created before retrying.' }
& $bin --json show --root "$plateHistory" --world press --history standard --other light --at 6 --keys "ink,printed"
if ($LASTEXITCODE -ne 0) { throw 'Paired reading failed.' }
```

Check the `paired-view` row: each side should have head 6 and a different history digest. Compare `parent.state` and `child.state`; the light plate changing output does not mean it changed the parent. On an interrupted write, [inspect the saved history](../histories/recover.md) before reusing a name.

## Write one encounter in Witness

The outer input object has one `event` string; that string contains the operation as JSON. This example records one Boolean observation, then explicitly skips the offered action. It does not contact an external system. Use PowerShell 7.3 or later with default native argument passing and the same `$work` and `$bin` setup.

```powershell
$witnessHistory = Join-Path $work 'encounters'
if (Test-Path -LiteralPath $witnessHistory) { throw 'Choose a new history path.' }
& $bin --json run --root "$witnessHistory" --world witness --history main --to 1 --input '{"event":"{\"op\":\"observe\",\"at\":0,\"frames\":[[false]],\"reading\":\"recent\"}"}'
if ($LASTEXITCODE -ne 0) { throw 'Check the saved cursor before choosing.' }
& $bin --json show --root "$witnessHistory" --world witness --history main
if ($LASTEXITCODE -ne 0) { throw 'Observation read failed.' }
```

Continue only if the saved `head` is 1, `state.status` is `offered`, and `state.observation.id` is 1. Use the observed ID, not the number of encounters, to choose.

```powershell
& $bin --json run --root "$witnessHistory" --world witness --history main --to 2 --input '{"event":"{\"op\":\"choose\",\"at\":1,\"observation\":1,\"choice\":\"skip\"}"}'
if ($LASTEXITCODE -ne 0) { throw 'Check the saved cursor before retrying.' }
& $bin --json show --root "$witnessHistory" --world witness --history main
```

Look for head 2, `state.status: "closed"`, and `state.choice.kind: "skip"`. To record an actual external action, `choose` with `act` instead records a pending request; the controller later supplies `settle` with the `state.choice.request` value as `request`, the current `at` cursor, and `result` of `success`, `failure`, or `unseen`. Match the cursor and pending request before writing; a successful write of a choice does not mean the action ran.

For Go applications, [Witness from Go](../../../cmd/origin-world/witnessbook/README.md) is a package for the built-in `witness` world, not a CLI command. Use `witnessbook.Open` on your library and history, record a window with `Observe`, and pass its `Cursor` to `Choose`. `skip` closes the observation; for `act`, save the pending `Ticket` with your job ID before dispatch, then pass it and the observed result to `Settle`. After a restart or unconfirmed write, reopen the same book and reconcile `Read` with your dispatch record; if the head moved past the attempted write, inspect its reported step with `ReadAt` before retrying. The package neither executes the external action nor authenticates its outcome.

## When the world is not in the list

- `winter` is not an installed ID. The installed `snowpass` world does not read or migrate the older winter experiment; its weather and default route are generated. The source command `winter-lab` takes its own weather and run files.
- Standalone Catchment, Cell, Cistern, and Sun commands do not add worlds to `list`. Their files and verification procedures belong to their own hosts. For example, use [a standalone Catchment host](../rules/build-a-catchment-host.md) to change the rain schedule itself.
- Earth climate packs and temperature histories belong to the [Earth and solar model tools](../worlds/explore.md). They are not mounted by `origin-world list` or `run`.
- Reservoir, Realm additions, and Oh are not installed worlds. Start with [native Go packs](worldpacks.md) for the first two, or [source commands](commands.md) for Oh and other separate tools. An [author's Go world](../rules/build-a-go-world.md) uses an explicit trusted local entry and need not appear in the compiled catalogue.
