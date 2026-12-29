# Run a world and check its history

Run three steps of Catchment, then use a second process to check the record and read an earlier decision without rewinding it.

Catchment is a water-management world. A resident chooses an action; the rules decide whether to grant it. The **history** stores what happened. Your first result is a record you can reopen, not just a trace printed by a running process. No model, account or web server is involved.

## Choose a starting point

| You have | What to do |
| --- | --- |
| A trusted `origin-world` executable for your system | Use the binary route in your shell below. No Go installation is needed for this check. |
| A complete source tree | Start in the module root, next to `go.mod`. The module declares Go 1.23; the reference toolchain is Go 1.26.7. A first build may need to fetch dependencies. |
| Someone else's history | Keep it separate. The commands below create a **new** history and cannot validate someone else's result. |

Use **Windows or non-Android Linux** for this persistent journal. Pick one shell and keep it open. Use a new, absolute, local working directory outside the source tree. It must allow executables; avoid symlinks and Windows reparse points. Substitute a suitable temporary directory if the system default does not qualify.

## Windows with PowerShell

Set up a fresh work area:

```powershell
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work -ErrorAction Stop
$history = Join-Path $work 'history'
```

**Binary route:** in the directory containing the executable, set its absolute path.

```powershell
$bin = (Get-Item -LiteralPath './origin-world.exe' -ErrorAction Stop).FullName
```

**Source route instead:** build from the module root.

```powershell
$bin = Join-Path $work 'origin-world.exe'
go -C cmd/origin-world build -mod=readonly -trimpath -buildvcs=false -o "$bin" .
if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
```

Run the world, then reopen the record:

```powershell
& $bin --json run --root "$history" --world catchment --history main --to 3
if ($LASTEXITCODE -ne 0) { throw 'Read the saved head before retrying' }
& $bin --json show --root "$history" --world catchment --history main
if ($LASTEXITCODE -ne 0) { throw 'Could not verify this history' }
```

## Linux with Bash

Set up a fresh work area. Stop if directory creation fails.

```bash
bin=''
history=''
if work=$(mktemp -d /tmp/origin.XXXXXXXX); then
  history="$work/history"
else
  work=''
  printf '%s\n' 'Could not create a working directory' >&2
  false
fi
```

**Binary route:** in the directory containing the executable, set its absolute path.

```bash
bin="$PWD/origin-world"
```

**Source route instead:** build from the module root. Continue only if the build succeeds.

```bash
go -C cmd/origin-world build -mod=readonly -trimpath -buildvcs=false \
  -o "${work:?Create a working directory first}/origin-world" . &&
  bin="$work/origin-world"
```

Run the world, then reopen the record:

```bash
"${bin:?Select a working binary first}" --json run \
  --root "${history:?Create a working directory first}" --world catchment --history main --to 3 &&
  "$bin" --json show --root "${history:?Create a working directory first}" --world catchment --history main
```

## Read the result

Read one JSON object per line. Do not parse all of stdout as one array. The final `show` command should exit successfully and produce a `view` with these fields:

| Field | What to check | Why it matters |
| --- | --- | --- |
| `ok`, `verified` | Both are `true` | The read succeeded and the rules reconstructed the record. |
| `head` | `3` | This is the last committed step. |
| `step` | `3` | With no `--at`, you asked for the latest view. |
| `digest` | Present and nonempty | Keep this value for the comparison below. |

`--to 3` is an absolute target, not a request for three more steps. The directory named by `$history` is the store; `main` selects one history inside it. Keep both the path and the name.

## Check an earlier decision

Ask for step 1 in the **same** history. Do not run it again.

**PowerShell**

```powershell
& $bin --json show --root "$history" --world catchment --history main --at 1
```

**Bash**

```bash
"${bin:?Select a working binary first}" --json show \
  --root "${history:?Complete the first run}" --world catchment --history main --at 1
```

You should now see `step: 1` and `head: 3`. Compare `state.choice` with `state.outcome`: an action can be attempted without being granted. The digest still describes the entire verified history and should match your previous value. An earlier view is not a branch.

For a negative check, change only `--at 1` to `--at 4`. Expect exit status 1, `ok: false` and `code: "invalid"`. Repeat the original `show` without `--at`: the head and digest should be unchanged. If you get a valid fourth step, check for another writer or a different root before drawing a conclusion.

## If the run stopped

Do not assume a failed command wrote nothing. Repeat only the unqualified `show` against the same root, world and history to find the last verified head. If the history cannot be verified, keep the files and the diagnostic. Do not rebuild over the only copy.

The result establishes that this implementation can replay this record. It does not identify who supplied it, validate a scientific model or prove that an action was a good choice. A history read can run rule code: only use implementations you trust.

[Choose the next task](../README.md)
