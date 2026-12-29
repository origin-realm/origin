# Edit a Starlark rule

Change a cistern's inflow on a branch, compare both resulting histories, and give another reader the rule files needed to replay it.

## Start in an empty directory

Use PowerShell 7.3+ on Windows or Linux. Start a new session; you do not need a previous Catchment run. Use a local path without symlinks or junctions. If your system's temporary directory does not qualify, substitute a suitable absolute local path for `$work`.

```powershell
$PSNativeCommandArgumentPassing = 'Standard'
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-task-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work -ErrorAction Stop
$library = Join-Path $work 'histories'
$original = Join-Path $work 'original.star'
```

Choose **one** way to create `original.star`:

### With a trusted executable

Run this from any directory. Enter the full path to your compatible `origin-world` executable, without surrounding quotes. This writes the rule directly into the new workspace; no source checkout or Go installation is needed.

```powershell
$bin = (Get-Item -LiteralPath (Read-Host 'Full path to trusted origin-world executable') -ErrorAction Stop).FullName
$rule = @'
# origin-world: task-v1

def advance(frame):
    inflow = 1
    phase = frame["phase"]
    if phase == "initial":
        stored = 0
    else:
        stored = frame["state"]["stored"]
        if phase == "step":
            stored = stored + inflow
    return {
        "state": {"stored": stored},
        "view": {"stored": stored},
        "actions": ["tick"],
        "done": False,
    }
'@
Set-Content -LiteralPath $original -Value $rule -Encoding utf8NoBOM -ErrorAction Stop
```

### With a full source checkout instead

Start at the module root, next to `go.mod`. Use Go 1.23 or later (reference toolchain 1.26.7). The example at `docs/extend/task-v1-cistern.star` is supplied in source; the Windows executable does **not** include this template.

```powershell
$name = if ($IsWindows) { 'origin-world.exe' } else { 'origin-world' }
$bin = Join-Path $work $name
go -C cmd/origin-world build -mod=readonly -trimpath -buildvcs=false -o "$bin" .
if ($LASTEXITCODE -ne 0) { throw 'origin-world build failed' }
Copy-Item -LiteralPath './docs/extend/task-v1-cistern.star' -Destination $original -ErrorAction Stop
```

## Run the original rule

Both routes now have `$bin` and `$original` set. Read `original.star` before running it. The file is UTF-8 without a byte-order mark; the first line must be exactly `# origin-world: task-v1`. In `advance(frame)`, this rule initializes the stock to zero, increments it by `inflow` on `step` and preserves it on `fork`. Keep that distinction when writing your own rule, or the fork itself could introduce the difference you meant to test after it.

The frame carries `phase`, `step`, previous `state`, `action` and `data`. Return JSON-compatible `state` and `view` objects, a list of unique action names, and a Boolean `done`. Supply an empty action list only when done. This rule offers `tick`, the action the host tries when no input is given. The evaluator is bounded Starlark; it does not give rules file, network or model access.

```powershell
function Invoke-TaskWorld {
    $lines = & $bin --json @args
    if ($LASTEXITCODE -ne 0) { throw ($lines -join [Environment]::NewLine) }
    $lines | ForEach-Object { ConvertFrom-Json -InputObject $_ }
}

$world = (Invoke-TaskWorld list --root $library --trusted-rule $original).worlds[0].id
$parent = @('--root', $library, '--world', $world, '--history', 'main', '--trusted-rule', $original)
Invoke-TaskWorld run @parent --to 2
$before = Invoke-TaskWorld verify @parent
if (-not $before.verified -or $before.head -ne 2 -or $before.state.view.stored -ne 2) {
    throw 'Expected the original rule to store two units at head 2'
}
```

The world ID comes from the catalogue, not from the filename.

## Change the law from a verified cut

Write a second file that changes only `inflow = 1` to `inflow = 3`. Even a comment or line-ending edit changes rule identity. Leave `original.star` and its history alone.

```powershell
$changed = Join-Path $work 'wider.star'
$source = [IO.File]::ReadAllText($original)
if (-not $source.Contains('inflow = 1')) { throw 'Original rule has no inflow to replace' }
[IO.File]::WriteAllText($changed, $source.Replace('inflow = 1', 'inflow = 3'), [Text.UTF8Encoding]::new($false))
$law = (Invoke-TaskWorld list --root $library --trusted-rule $changed).worlds[0].id
if (-not $law -or $law -eq $world) { throw 'Expected a different law ID' }
$change = @{ law = $law } | ConvertTo-Json -Compress

$cut = Invoke-TaskWorld fork @parent --at 2 --name wide --trusted-fork $changed --change $change
if ($cut.parent_digest -ne $before.digest -or $cut.state.view.stored -ne 2) {
    throw 'The branch does not inherit the intended cut'
}
$child = @('--root', $library, '--world', $world, '--history', 'wide',
           '--trusted-rule', $original, '--trusted-fork', $changed)
Invoke-TaskWorld run @child --to 3
$wider = Invoke-TaskWorld verify @child
$parentAfter = Invoke-TaskWorld verify @parent
if (-not $wider.verified -or $wider.head -ne 3 -or $wider.state.view.stored -ne 5 -or
    -not $parentAfter.verified -or $parentAfter.head -ne 2 -or $parentAfter.digest -ne $before.digest) {
    throw 'Expected five units in wide and no change to main'
}
```

The original ID stays in `--world`. The edited rule's ID appears in `--change`; `--trusted-fork` selects the actual source bytes for that successor. This fork mode does not accept `--seen-parent`. Use a fresh library with no other writers. The `parent_digest` check is **after** the fork, so do not continue a child that fails it. A catalogued rule ID alone does not specify which saved cut to use.

## Read the two outcomes at the same step

Make an unchanged-law control as a child at step 2, setting no new law. This keeps `main` at the cut you verified.

```powershell
Invoke-TaskWorld fork @parent --at 2 --name same-law
$control = @('--root', $library, '--world', $world, '--history', 'same-law', '--trusted-rule', $original)
Invoke-TaskWorld run @control --to 3
$same = Invoke-TaskWorld verify @control
if (-not $same.verified -or $same.head -ne 3 -or $same.state.view.stored -ne 3 -or
    $wider.state.view.stored - $same.state.view.stored -ne 2) {
    throw 'Expected three units in the control and a two-unit difference'
}
$same, $wider | Select-Object history, head, @{Name='stored'; Expression={$_.state.view.stored}}, digest
```

Both children start with 2 units, then one gains 1 and the other gains 3. Comparing verified views at the same step is enough to test this one edit. It does not establish conservation or validate a model of real water flow.

As a negative check, select the same branch without its successor source:

```powershell
& {
    $PSNativeCommandUseErrorActionPreference = $false
    $refusal = & $bin --json verify --root $library --world $world --history wide --trusted-rule $original | ConvertFrom-Json
    if ($LASTEXITCODE -ne 1 -or $refusal.ok -ne $false) { throw 'Expected a verification error' }
    $refusal.message
}
```

Read the printed `message` yourself. The check passes only if `wide` first verified with both sources and the error now identifies the required successor rule (the law ID in `$law`, normally in a message about `--trusted-fork`). Exit 1 and `ok: false` are generic and do not establish why replay failed. An unrelated error does not confirm the dependency; if verification succeeds without the successor, it contradicts the check. In either case, investigate before carrying the branch. Selecting the edited rule alone selects a new world ID, not an update of `main`.

## Send the branch and the rules that make it replayable

```powershell
$destination = Join-Path $work 'cistern-handoff'
$carried = Invoke-TaskWorld carry --root $library --history wide --references-only --allow-parent main --trusted-rule $original --trusted-fork $changed --out $destination
$carried.path
[ordered]@{
    world = $world
    successor = $law
    parent_head = $parentAfter.head
    parent_digest = $parentAfter.digest
    child_head = $wider.head
    child_digest = $wider.digest
} | ConvertTo-Json -Compress
```

Transfer the **whole directory** at `$carried.path` to an authorized reader, not its outer `--out` directory or just the files you recognize. The publication row gives the directory path; the next line is a JSON receipt you make from your replay results. Share that line separately over a trusted channel, along with the executable build used. The `main` prefix ends at the fork at step 2, where this example's original `main` also ends. `wide` ends at step 3. The unrelated `same-law` control is not included.

The bundle includes `READ-ME.txt`, `histories`, the original rule as `task.star` and its successor as `task-2.star`. `--references-only` means no work book, **not** redaction: the files contain original rule text and committed history. Inspect what you are sharing. There is no executable in the bundle, and the bundle is unsigned.

## Verify the bundle on another machine

Open a new PowerShell 7.3+ session. Use your own trusted `origin-world` executable matching the sender's build for your platform. Enter full paths without surrounding quotes. Make a fresh local copy of the directory that directly contains `READ-ME.txt`. Copy everything, including `owner.lock` files inside the history directories, and leave the received original unchanged.

```powershell
$bin = (Get-Item -LiteralPath (Read-Host 'Full path to your trusted matching origin-world executable') -ErrorAction Stop).FullName
$received = (Get-Item -LiteralPath (Read-Host 'Full path to the received bundle directory') -ErrorAction Stop).FullName
$copy = Join-Path ([IO.Path]::GetTempPath()) ('origin-task-read-' + [guid]::NewGuid().ToString('N'))
Copy-Item -LiteralPath $received -Destination $copy -Recurse -ErrorAction Stop
$library = Join-Path $copy 'histories'
$original = Join-Path $copy 'task.star'
$successor = Join-Path $copy 'task-2.star'

Get-Content -LiteralPath (Join-Path $copy 'READ-ME.txt') -ErrorAction Stop
Get-Content -LiteralPath $original -ErrorAction Stop
Get-Content -LiteralPath $successor -ErrorAction Stop
```

**Review both rules before continuing.** For this example they differ only in `inflow`, 1 versus 3. `READ-ME.txt` identifies the world, each rule file's SHA-256, and the bundled cuts. It is part of the received package, not an independent receipt. Stop if the sources are unexpected or you cannot decide whether to trust them.

Paste the sender's separate one-line JSON receipt. Verify `main` using only `task.star` and verify `wide` using both rules in order. Keep the **original** world ID for both histories.

```powershell
$expected = Read-Host 'Paste the separate one-line JSON receipt' | ConvertFrom-Json -ErrorAction Stop
if (-not $expected.world -or -not $expected.successor -or $expected.parent_head -ne 2 -or
    $expected.child_head -ne 3 -or -not $expected.parent_digest -or -not $expected.child_digest) {
    throw 'The receipt does not describe this handoff'
}

function Invoke-ReceivedTask {
    $lines = & $bin --json @args
    if ($LASTEXITCODE -ne 0) { throw ($lines -join [Environment]::NewLine) }
    $lines | ForEach-Object { ConvertFrom-Json -InputObject $_ }
}

$rootRule = @('--root', $library, '--world', $expected.world, '--trusted-rule', $original)
$branch = @('--history', 'wide', '--trusted-fork', $successor)
$main = Invoke-ReceivedTask verify @rootRule --history main
$wide = Invoke-ReceivedTask verify @rootRule @branch
if (-not $main.verified -or $main.world -cne $expected.world -or $main.history -cne 'main' -or
    $main.head -ne $expected.parent_head -or $main.digest -cne $expected.parent_digest -or
    $main.state.law -cne $expected.world -or $main.state.view.stored -ne 2 -or
    -not $wide.verified -or $wide.world -cne $expected.world -or $wide.history -cne 'wide' -or
    $wide.head -ne $expected.child_head -or $wide.digest -cne $expected.child_digest -or
    $wide.state.law -cne $expected.successor -or $wide.state.view.stored -ne 5) {
    throw 'The copied histories do not match the expected cuts or rules'
}
$main, $wide | Select-Object world, history, head, @{Name='stored'; Expression={$_.state.view.stored}}, digest
```

A match means `main` reads **head 2 / stock 2**, and `wide` reads **head 3 / stock 5**, with the expected digests. This checks replay under the selected sources; it does not authenticate the sender. If it fails, stop and check the build, source bytes, and transfer. Do not edit the received files to make a check pass.

To check that the successor is actually required, omit it while leaving all other selections unchanged:

```powershell
& {
    $PSNativeCommandUseErrorActionPreference = $false
    $refusal = & $bin --json verify @rootRule --history wide | ConvertFrom-Json
    if ($LASTEXITCODE -ne 1 -or $refusal.ok -ne $false) { throw 'Expected a verification error' }
    $refusal.message
}
```

Read the printed `message` yourself. The check passes only if the complete selection verified first and the error now identifies the required successor rule (the law ID in `$expected.successor`, normally in a message about `--trusted-fork`). Exit 1 and `ok: false` alone are not enough. An unrelated failure does not confirm the dependency; success without the successor contradicts it. Do not advance another copy until you have resolved either result.

### Optional: advance a separate copy

After the readback matches, copy the **verified working copy** again before advancing. Leave both the received original and the verification copy at their original heads.

```powershell
$next = Join-Path ([IO.Path]::GetTempPath()) ('origin-task-next-' + [guid]::NewGuid().ToString('N'))
Copy-Item -LiteralPath $copy -Destination $next -Recurse -ErrorAction Stop
$nextBranch = @('--root', (Join-Path $next 'histories'), '--world', $expected.world, '--history', 'wide',
                '--trusted-rule', (Join-Path $next 'task.star'), '--trusted-fork', (Join-Path $next 'task-2.star'))
Invoke-ReceivedTask run @nextBranch --to 4
$advanced = Invoke-ReceivedTask verify @nextBranch
if (-not $advanced.verified -or $advanced.head -ne 4 -or $advanced.state.view.stored -ne 8) {
    throw 'Expected the new copy to verify at head 4 with eight units'
}
$advanced | Select-Object history, head, @{Name='stored'; Expression={$_.state.view.stored}}, digest
```

The extra step adds 3 only to the new copy, giving **head 4 / stock 8**. Its digest belongs to a different head; keep the sender's receipt for step 3 unchanged.

## Compare and carry both futures together

Use `fork-rules` to package both outcomes together. This works in a new PowerShell 7.3+ session: enter the full paths to a trusted compatible executable and two distinct `task-v1` files you have reviewed. Use your own files, or start at [the cistern setup](#start-in-an-empty-directory) and use its `original.star` and `wider.star` files. The command does not open any existing history or take `--root`.

```powershell
$pairBin = (Get-Item -LiteralPath (Read-Host 'Full path to trusted origin-world executable') -ErrorAction Stop).FullName
$pairOriginal = (Get-Item -LiteralPath (Read-Host 'Full path to the original .star file') -ErrorAction Stop).FullName
$pairRevision = (Get-Item -LiteralPath (Read-Host 'Full path to the revised .star file') -ErrorAction Stop).FullName
$pair = Join-Path ([IO.Path]::GetTempPath()) ('origin-rule-pair-' + [guid]::NewGuid().ToString('N'))
$pairResult = & $pairBin --json fork-rules --trusted-original "$pairOriginal" --trusted-revision "$pairRevision" --at 4 --steps 8 --out "$pair" |
    ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $pairResult.status -ne 'created') { throw 'The pair was not created' }
$pairResult | ConvertTo-Json -Depth 10 -Compress
```

Use a new output path under an existing ordinary local parent, outside any history, installation, or pair. If creation leaves an incomplete directory, retry at a different path. `--steps 8` requests up to eight more steps on each side; a rule that finishes early can leave a shorter history. A successful run with this cut records `report.cut.step: 4`. **For the cistern example**, expect both heads at 12 and `report.public_view.first_observed_difference: 5`: stock 5 under `main` versus 7 under `changed`. For your own rules, choose a cut the original can reach and predict an observable difference before reading the report. `first_gap` can hide an earlier difference, and `unpaired_tail` is not compared. A change of law ID alone does not count as a change of public behavior.

Send the whole `path` from the result and share its JSON receipt separately for comparison. A pair contains `original.star`, `revision.star`, `histories/`, `READ-ME.txt`, and `rule-futures.json`. Do not substitute `task.star` and `task-2.star` from a single-branch carry.

### Verify both futures after transfer

Use a fresh local copy of the entire received pair, including the native lock files. In a new PowerShell 7.3+ session, enter the full paths to your trusted matching executable and the copied pair:

```powershell
$bin = (Get-Item -LiteralPath (Read-Host 'Full path to trusted matching origin-world executable') -ErrorAction Stop).FullName
$receivedPair = (Get-Item -LiteralPath (Read-Host 'Full path to the copied rule pair') -ErrorAction Stop).FullName
Get-Content -LiteralPath (Join-Path $receivedPair 'original.star') -ErrorAction Stop
Get-Content -LiteralPath (Join-Path $receivedPair 'revision.star') -ErrorAction Stop
```

Review and trust both sources before running the verifier. It replays both histories, checks the native fork at the requested cut, and checks the completion record against replay. It does not advance either history, execute programs from the package, or authenticate the sender.

```powershell
$read = & $bin --json verify-rules --trust-local-rules --at 4 "$receivedPair" | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $read.status -ne 'verified') { throw 'The pair did not verify' }
$read | ConvertTo-Json -Depth 10
```

Use the sender's expected cut in `--at` if it is not 4. Match `world`, `report.cut.step` and `report.cut.prefix`, and both `head` and `history_digest` values under `report.original` and `report.changed` with the separately supplied receipt. As a countercheck, use a wrong cut, such as `--at 5` for the cistern pair. The message must identify the actual cut and say that it differs from the requested step. An unrelated error or a changed completion record does not confirm the cut check.

To continue `changed`, make another full copy and use its `READ-ME.txt` command with the original world ID and both sources. For this cistern pair the next step is `--to 13`; otherwise use the next step after your verified head. Replay the new head with ordinary `verify`, not `verify-rules`: the latter checks the pair at its delivered heads.

## Preview the rules in a local browser page

This is a source-built preview kit, not a feature automatically enabled on a website or supplied by the native executable. From a complete source tree containing `cmd/origin-world/previewkit` and `cmd/origin-world/wasm`, use Python 3.10+, a compatible Go toolchain, and the pinned dependencies already in your local Go module cache. With `$work` from the setup above, run from the source root:

```powershell
$previewDir = Join-Path $work 'browser-preview'
python -B cmd/origin-world/previewkit/build.py --out (Join-Path $previewDir 'rule-glass')
if ($LASTEXITCODE -ne 0) { throw 'The local preview bundle did not build' }
Join-Path $previewDir 'index.html'
```

The builder creates `browser-preview/rule-glass` if needed. Save this page as the printed `index.html` path, next to `rule-glass`. Open the file directly in a browser that permits local classic scripts, WebAssembly and Blob-backed Workers. No site, server, or Node installation is needed. If the script or Worker is blocked, check the browser's file and Worker settings rather than treating it as a rule rejection.

```html
<!doctype html>
<meta charset="utf-8">
<title>Preview two cistern rules</title>
<label>Original rule <input id="original" type="file" accept=".star"></label>
<label>Revised rule <input id="revision" type="file" accept=".star"></label>
<button id="preview">Preview</button>
<pre id="output"></pre>
<script src="./rule-glass/origin-preview.js"></script>
<script>
  const output = document.querySelector("#output");
  const decoder = new TextDecoder("utf-8", {fatal: true, ignoreBOM: true});

  document.querySelector("#preview").onclick = async () => {
    try {
      const original = document.querySelector("#original").files[0];
      const revision = document.querySelector("#revision").files[0];
      if (!original || !revision) throw new Error("Choose both rule files.");
      const left = decoder.decode(await original.arrayBuffer());
      const right = decoder.decode(await revision.arrayBuffer());
      const result = await window.OriginPreview.start({left, right, cut: 4, steps: 8}).result;
      const show = branch => [
        branch.status, branch.error, branch.frames.at(-1)?.view
      ].filter(Boolean).join(" ");
      output.textContent = [
        "First difference: " + result.firstDifference,
        "Original: " + show(result.left),
        "Revision: " + show(result.right)
      ].join("\n");
    } catch (error) {
      output.textContent = error.message;
    }
  };
</script>
```

Choose your `original.star` and `wider.star`. Expect `First difference: 5`, both branches at `limit`, and last public stocks of 12 and 28. To test a rejected request, set `cut: 33` in your page and reload; the bridge rejects it since `cut` must be 0-32. A source without the task marker on the right instead produces a `rejected` branch. The result can also report `ended` for a rule that finishes early. Its public `view` is exact JSON text; displaying it as text avoids changing large integers.

The Worker applies default `tick` steps to the supplied text. It does not open a saved history, select native law identities, or produce a journal or verification receipt. A `null` difference means no shared public difference was observed, not that the rules or their private states agree. To save and verify a real history, use the native commands above.
