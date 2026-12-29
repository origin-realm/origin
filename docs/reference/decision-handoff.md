# Make a decision someone else can challenge

Use a [task-v1 rule](../guide/rules/edit-a-task.md) when the next person needs to **change one fact without erasing the first decision**. If you only need a total, use a calculator. Replay checks the calculation, not whether a supplier told the truth.

## Start with the choice, not a score

State the goal, eligible options, limits and tie-breaker. Check prerequisites **before** ranking options. Return the choice, units and rejection reasons in `view`. Allow “none works.” Copy only expected facts from reports; a field named `decision` must not get to set the decision.

For an offline archive of historical Linux 6.6.12 source, assume clean 6.6 and 6.6.10 trees. Minimize compressed payload bytes, with a maximum of 65,536. Check each file’s advertised `Content-Length` by HTTP `HEAD` under [releases](https://cdn.kernel.org/pub/linux/kernel/v6.x/) or [increments](https://cdn.kernel.org/pub/linux/kernel/v6.x/incr/).

| Route | Required start | Compressed bytes | Result |
| --- | --- | ---: | --- |
| `linux-6.6.12.tar.xz` | None | 140,062,260 | Over cap |
| `patch-6.6.12.xz` | 6.6 | 685,336 | Over cap |
| `patch-6.6.10-11.xz` then `patch-6.6.11-12.xz` | 6.6.10 | 46,428 + 1,144 | 47,572; 17,964 left |

The [patches require different starting points](https://www.kernel.org/doc/html/latest/process/applying-patches.html). Without the 1,144-byte file, the first increment stops at 6.6.11. **No listed route qualifies**, even with spare capacity.

## Put the fork before the disputed input

Write two actions in your rule; neither is built in. Have `configure` store the catalogue, starting points, target and limit. Have `assess` take the disputed report and compute the decision. On `fork`, preserve state without assessing it.

In PowerShell 7.3+, use a fresh library and **your** source. From [the guide](../guide/rules/edit-a-task.md#run-the-original-rule), take only the setup, `Invoke-TaskWorld`, `$world` and `$parent`. Skip its `run`. Set `$plan` to a hashtable of the facts your rule expects. The outer `--input` carries `data` as a **string encoding a JSON object**, not a nested object.

```powershell
$PSNativeCommandArgumentPassing = 'Standard'
function New-DecisionInput ($action, $facts) {
    $json = ConvertTo-Json -InputObject $facts -Depth 16 -Compress
    @{action = $action; data = $json} | ConvertTo-Json -Compress
}
Invoke-TaskWorld run @parent --to 1 --input (New-DecisionInput configure $plan)
$prefix = Invoke-TaskWorld verify @parent
$report = @{final_part_available = $true}
Invoke-TaskWorld run @parent --to 2 --input (New-DecisionInput assess $report)
$main = Invoke-TaskWorld verify @parent
```

1. Check `verified`, heads 1 and 2 and the expected `state.view`. Carry the **completed** decision: `Invoke-TaskWorld carry --root $library --history main --references-only --trusted-rule $original --out $destination`, where `$destination` is a fresh path. Send the whole returned directory. This is **not redaction**. Separately send build identity, world ID, history, both heads and digests, and the evidence for your inputs.
2. Use a [fresh copy](../guide/rules/edit-a-task.md#verify-the-bundle-on-another-machine) and a matching executable. This handoff has only one rule. Review `task.star`, rebuild `$parent` with the copied `histories`, copied source and original world ID, and verify `main` against the separate receipt.
3. Run `Invoke-TaskWorld fork @parent --at 1 --name disputed`. Check `parent_digest` against the step-1 digest before proceeding. Repeat only the assessment with `--history disputed` instead of `main` and `$false` instead of `$true`. Verify both at head 2 under the same rule. The digest of `main` at head 2 must not change. A verified refusal is a valid result, not a replay error.

**Challenge the shortlist too.** With a clean 6.6.11 tree and the last file available, just 1,144 bytes suffice. A rule that only compares the three routes above would miss that option. [Revise it separately](../guide/rules/edit-a-task.md#change-the-law-from-a-verified-cut). Replay cannot detect missing alternatives or prove that patches were applied.
