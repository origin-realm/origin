# Author a Starlark world

Make a cistern that gains one unit per step. After two steps, change the inflow to three on a new branch, leaving the original history intact. Then give someone the branch and the rules needed to replay it.

On Windows, use PowerShell 7.3+ and a compatible native `origin-world.exe`. The commands below start at the source checkout root so you can copy the [cistern rule](task-v1-cistern.star). If you only have source, follow the [build instructions](../../README.md#first-five-minutes-make-a-history-and-check-it) to get the executable first. Running this rule with the existing executable requires no Go toolchain, server, model, or account. This is a local rule and history, not a standalone application.

Want to run both outcomes from the same cut and take them away together? See [Compare two futures under different rules](rule-futures.md).

## Write and run the first rule

A `task-v1` rule is a `.star` file that starts with the exact marker `# origin-world: task-v1` in UTF-8 without a byte-order mark. It defines one `advance(frame)` function:

- On `initial`, the cistern is empty.
- On `step`, it takes the amount from the saved state and adds the inflow. With no explicit input, the host takes the `tick` action; this example offers only `tick`.
- On `fork`, it keeps the saved amount without advancing a step.

The function returns `state` for the next call, a public `view`, the available `actions`, and `done`. In this example, both state and view contain `stored`. ORIGIN runs these rules in a bounded Starlark evaluator, not as general-purpose Python or native Go code.

Set `$bin` to your trusted executable and create an isolated working directory. Keep this terminal for the sender's commands.

~~~powershell
$bin = (Resolve-Path -LiteralPath 'C:/path/to/origin-world.exe').Path
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-cistern-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $work -ErrorAction Stop | Out-Null
$library = Join-Path $work 'histories'
$original = Join-Path $work 'original.star'
Copy-Item -LiteralPath './docs/extend/task-v1-cistern.star' -Destination $original

function Invoke-World {
    $lines = & $bin --json @args
    if ($LASTEXITCODE -ne 0) { throw ($lines -join [Environment]::NewLine) }
    $lines | ForEach-Object { ConvertFrom-Json -InputObject $_ }
}

$catalog = Invoke-World list --root $library --trusted-rule $original
$world = $catalog.worlds[0].id
$parent = @('--root', $library, '--world', $world, '--history', 'main', '--trusted-rule', $original)
Invoke-World run @parent --to 2
$before = Invoke-World verify @parent
$before | Select-Object verified, head, @{Name='stored'; Expression={$_.state.view.stored}}, digest
~~~

The catalog reports the rule's world ID; use the returned ID instead of inventing a name. The verified `main` head is **2** and `state.view.stored` is **2**.

## Change the law without changing the past

Make a second file with one different line: `inflow = 3`. Keep the exact bytes of `original.star`; changing even a comment or line ending changes the rule's identity.

~~~powershell
$changed = Join-Path $work 'wider.star'
$text = [IO.File]::ReadAllText($original).Replace('inflow = 1', 'inflow = 3')
[IO.File]::WriteAllText($changed, $text, [Text.UTF8Encoding]::new($false))

# This is meant to fail: changed bytes cannot stand in for the original rule.
& $bin --json verify --root $library --world $world --history main --trusted-rule $changed
if ($LASTEXITCODE -eq 0) { throw 'The changed rule unexpectedly verified the original world' }
~~~

Discover the edited rule's ID by listing it on its own. Then fork at the verified step using both rule files. This mode does not accept `--seen-parent` with `--trusted-fork`. In this fresh library you are the only writer. Compare the returned cut with your earlier read before advancing. This is a check after the fork, not a precondition that locks the parent.

~~~powershell
$nextCatalog = Invoke-World list --root $library --trusted-rule $changed
$law = $nextCatalog.worlds[0].id
$change = @{ law = $law } | ConvertTo-Json -Compress

$cut = Invoke-World fork @parent --at 2 --name wide --trusted-fork $changed --change $change
if ($cut.parent_digest -ne $before.digest -or $cut.state.view.stored -ne 2) {
    throw 'The branch did not inherit the observed cut'
}

$child = @('--root', $library, '--world', $world, '--history', 'wide',
           '--trusted-rule', $original, '--trusted-fork', $changed)
Invoke-World run @child --to 3
$branch = Invoke-World verify @child
$branch | Select-Object verified, head, @{Name='stored'; Expression={$_.state.view.stored}}, digest
$parentAfter = Invoke-World verify @parent
if ($parentAfter.digest -ne $before.digest) { throw 'The original history changed' }
~~~

The cut is still at step **2**, storing **2**. One new step under the changed rule gives **5** in `wide`; `main` stays at step 2 with the same digest. For the branch, keep the **original world ID** and select both laws in order. Selecting the edited rule by itself selects a different world ID; it does not rewrite `main` or replace the ancestor rule needed to replay `wide`.

## Hand off the branch

Carry the branch plus its inherited parent prefix and both selected rule sources. Give `--out` a new absolute directory. For this fork use `--references-only` and specifically allow `main`; an ordinary main-history carry is not the command for a branch.

~~~powershell
$destination = Join-Path $work 'cistern-handoff'
$carried = Invoke-World carry --root $library --history wide --references-only --allow-parent main --trusted-rule $original --trusted-fork $changed --out $destination
$carried.path
$branch.digest
~~~

Give the whole directory in `$carried.path` to an authorized reader. It is the bundle inside the `--out` directory and contains `READ-ME.txt`. Despite its name, `--references-only` carries original committed history and rule text, not a sanitized report; it does not include a work book. A bundle contains no executable and grants no permissions. The reader should copy it to a new local directory, keep the received original unchanged, review both files, and use their own trusted executable.

In the copied bundle directory, use the `verify` command in `READ-ME.txt`, with your executable in place of `origin-world` if needed. It selects `task.star`, `task-2.star`, `histories`, and `wide`. Check `verified: true`, head **3**, and the digest against the sender's separately supplied value. This checks replay of the supplied history with the selected rules; the bundle is unsigned and does not prove who supplied it. To test the received **copy** further, use the same flags with `run --to 4`; the next verified view stores **8**.
