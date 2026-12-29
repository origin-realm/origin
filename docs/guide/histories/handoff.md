# Receive a history and continue it

Verify both histories in a carried Catchment export, then continue the learner without changing the export.

A history handoff is the record and the parts of its ancestry needed to reopen it. It is not a saved picture of a state and it does not include an executable. Use a trusted `origin-world` build of the sender's exact source revision on Windows or Linux. If you need to build it, use the source setup in [First run](../start/first-run.md). Don't run code from a received folder just because it contains a receipt.

## Ask the sender for the export and how to verify it

The sender stops writing before carrying. For a Catchment learner with `main` as direct parent, the sender can use the following from the same PowerShell shell as [the branch walkthrough](branch-and-compare.md), or point `$history` at another completed library with these history names. The destination must not exist.

```powershell
$destination = Join-Path $work 'carry-out'
& $bin --json carry --root "$history" --world catchment --history learner --references-only --allow-parent main --out "$destination"
if ($LASTEXITCODE -ne 0) { throw 'Carry failed; do not send a partial result' }
```

Use the `path` from the successful `type: "carried"` record, not its enclosing output directory. Send that **whole directory**, including `histories/` and the files below it. Separately, through a trusted channel, send the exact source revision and either [a bundle receipt](#verify-the-whole-export-with-a-bundle-receipt) or the world name and each `histories[]` entry's `history`, `head` and `digest` for [manual verification](#manually-check-both-whole-heads). In this example the leaf `learner` is at 7 and the direct-parent `main` is at 0. The entries label these scopes `full-head` and `dependency-prefix`, respectively. If using the [example script](#what-the-end-to-end-example-checks), the two manual pins are `handoff.learner_head` / `handoff.learner_digest` and `handoff.parent_head` / `handoff.parent_digest`. Do not send the resumed `recipient.digest` as the digest of this export.

For another branch, use its own receipt; don't assume that it has the same two heads. For longer ancestry, supply `--allow-parent` for each ancestor in order, from direct parent to root, and identify each exported head separately. Default export scope for ancestors is the dependency prefix. For an authorized comparison requiring a direct parent's full head, the sender can explicitly select it with `--parent-head` naming that parent, but that is a different export. Review **all** the bytes being shared: `--references-only` limits what the exporter selects; it does not redact the selected record. This Catchment export leaves out the donor directory but contains the learner's borrowed lesson. A longer parent can help a comparison while disclosing more than the recipient needs.

For either verification route, set the executable path in the recipient's own shell. Use the absolute path to your trusted build as `$bin` in PowerShell or `bin` in Bash. Do not point it at a file in the received bundle.

## Verify the whole export with a bundle receipt

Use this instead of the manual head-by-head check if both sides have a matching `origin-world` build that supports `open --bundle` with `--receipt-for` and `--expect-receipt`. Build that revision using [First run](../start/first-run.md) if needed. Do not assume an older executable that supports ordinary `open --bundle` also supports these receipt modes. The receipt modes check a native installed-world carry with portable inputs; they are not readers for arbitrary history directories, external rules, trusted-rule branches, or text excerpts.

**Sender:** In the shell used to carry, use the absolute `path` printed by `carry` (or `handoff.path` from the example script below) as `$bundle`. Select what you intend to share independently of what the bundle happens to contain: here, Catchment's `learner` at 7 and its `main` dependency at 0, in that order.

```powershell
$bundle = 'ABSOLUTE_BUNDLE_PATH_FROM_CARRY'
& $bin --json open --bundle "$bundle" --receipt-for 'catchment/learner:7:full-head/main:0:dependency-prefix'
if ($LASTEXITCODE -ne 0) { throw 'The intended export did not verify; do not send it' }
```

Require `ok: true` and `type: "world-bundle-receipt-issued"`. The reply lists `world` and each entry's `name`, `role`, `scope`, `head` and `digest` under `histories`, then gives a single `receipt_digest`. Send that receipt and the source revision separately through a trusted channel, not inside the export. Send the whole export as before. Do not substitute one history's digest, a script's continuation digest, or a hash of a manifest you have not verified. The shorthand `catchment/learner:7/main:0` issues the same receipt for this export; it is allowed only when all ancestors are dependency prefixes. If you deliberately carried a full `main` at 16, the selection must be `catchment/learner:7:full-head/main:16:full-head`. Do not change the intended scope just to get the command to pass.

**Recipient:** Copy the whole bundle to a fresh local directory and use its absolute path as `$copy`. Keep the original untouched. Set `$expectedReceipt` to the separately supplied `receipt_digest`, whose form is `sha256:` followed by 64 lowercase hex digits. Pass the bundle root containing `world-bundle.json`, `READ-ME.txt`, and `histories/`, not the `histories` subdirectory.

```powershell
$bin = 'ABSOLUTE_PATH_TO_TRUSTED_ORIGIN_WORLD_EXE'
$copy = 'ABSOLUTE_PATH_TO_YOUR_FRESH_COPY'
$expectedReceipt = 'RECEIPT_DIGEST_FROM_SENDER'
$matched = & $bin --json open --bundle "$copy" --expect-receipt "$expectedReceipt" | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $matched.ok -ne $true -or
    $matched.type -cne 'world-bundle-receipt-matched' -or
    $matched.receipt_digest -cne $expectedReceipt) { throw 'The agreed bundle did not verify' }
```

In a new Bash shell, set the same three inputs and check the exit code and the same JSON fields:

```bash
bin='ABSOLUTE_PATH_TO_TRUSTED_ORIGIN_WORLD'
copy='ABSOLUTE_PATH_TO_YOUR_FRESH_COPY'
expected_receipt='RECEIPT_DIGEST_FROM_SENDER'
"$bin" --json open --bundle "$copy" --expect-receipt "$expected_receipt"
```

Use exactly one receipt option at a time, without `--no-browser` or `--exit-on-stdin-eof`. These modes finish after emitting a receipt or refusal; they do not start a browser or listener, read stdin, or advance the history. Ordinary `open --bundle` starts a read-only loopback JSON service, not a browser page or a receipt check. Use `--json` to get the startup line, then send a GET to its `url` with its `headers`.

The command checks the bundle layout and replays the carried histories, including the required parent, before comparing the canonical manifest digest. It binds those names, roles, scopes, heads and history digests, not every byte of the surrounding package or a sender's identity. For example, receipt matching accepts a relocated copy. It refuses a separately valid full-parent export with the same learner when the expected receipt is for the shorter parent. It also refuses a missing parent or manifest and a later committed suffix not covered by the manifest. On a refusal, preserve the copy and contact the sender; do not edit the manifest or replace the trusted expectation with a new digest from the received files.

## Manually check both whole heads

Use this route when the sender supplied separate head–digest pairs, not to override a failed receipt match. Make a fresh local copy of the whole incoming directory. Keep the incoming export untouched. The following example accepts the two Catchment pins from the separate sender message; it does not trust a digest bundled with the received files. Set `$copy` to the directory you copied, not to `histories` or `catchment` inside it.

```powershell
$bin = 'ABSOLUTE_PATH_TO_TRUSTED_ORIGIN_WORLD_EXE'
$copy = 'ABSOLUTE_PATH_TO_YOUR_FRESH_COPY'
$carried = Join-Path $copy 'histories'
$expectedLearner = 'LEARNER_DIGEST_FROM_SENDER'
$expectedMain = 'PARENT_DIGEST_FROM_SENDER'
$learner = & $bin --json show --root "$carried" --world catchment --history learner | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $learner.type -cne 'view' -or $learner.verified -ne $true -or
    $learner.head -ne 7 -or $learner.digest -cne $expectedLearner) { throw 'Learner does not match' }
$main = & $bin --json show --root "$carried" --world catchment --history main | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $main.type -cne 'view' -or $main.verified -ne $true -or
    $main.head -ne 0 -or $main.digest -cne $expectedMain) { throw 'Parent does not match' }
```

In Bash, set `bin` to the trusted executable, `copy` to the absolute path of your fresh copy, and `carried="$copy/histories"`. Run `"$bin" --json show --root "$carried" --world catchment --history learner` and the same command with `--history main`. Check both exit codes and the same fields. Check all named heads on a real export, using the actual names, heads and digests you were sent. A mismatched or unreadable history is a reason to stop, preserve the copy and check the transfer, not to rewrite it.

There is deliberately no `--at`. That option selects a view, not a head: a longer `main` can support exactly the same learner yet violate the agreed handoff. `main` at step 0 is its committed genesis, not a missing file. It cannot show the control's step 7; ask for a separately authorized verified control history if you need the comparison. A successful replay says the committed record can be reconstructed with these rules. It does not identify the sender, establish that no further steps exist elsewhere, or authorize you to disclose or continue the record.

## Continue only the verified copy

After the whole-bundle receipt matches or both manual heads and digests match, advance `learner`, not `main`. In the same shell, use the same trusted executable and leave `$copy` (PowerShell) or `copy` (Bash) pointing to your verified copy. This runs the built-in Catchment rules locally; no model is needed.

```powershell
$carried = Join-Path $copy 'histories'
& $bin --json run --root "$carried" --world catchment --history learner --to 16
if ($LASTEXITCODE -ne 0) { throw 'Stop and inspect the saved head' }
& $bin --json show --root "$carried" --world catchment --history learner
if ($LASTEXITCODE -ne 0) { throw 'Cannot verify the continued learner' }
& $bin --json show --root "$carried" --world catchment --history main
```

With Bash, set `carried` to the copied bundle's `histories` directory and use the same `run` and `show` arguments with `"$bin"`. Require a verified learner at head 16 with a new digest and the same verified `main` pin at head 0. The advanced directory is a working history, not the unchanged export to which the old receipt applies. `run` may return a successful stop before the target; the subsequent `show` is the check of what actually committed. To check whether step 7 was preserved, compare the `state` and `events` from `show --at 7 --from 1 --to 7` on the continued copy and the untouched export. The full-head digests in those two views should differ. Keep the original head–digest pair as the handoff pin and label the new pair as your continuation.

## What the end-to-end example checks

From the source root, with the setup from [First run](../start/first-run.md), run `python -B scripts/check-backend.py --bin "$bin" --work (Join-Path $work 'handoff-check')` in PowerShell, or `python3 -B scripts/check-backend.py --bin "$bin" --work "$work/handoff-check"` in Bash. Use Python 3 and a new path whose parent exists. The script uses its own history library, not your three-step `$history`. It needs an absolute local work path through real directories, not symlinks or Windows reparse points.

On exit 0 it prints one JSON receipt. `restarted_main` reports 3 to 16. `step_7.same_percept` is true, and its `main` and `learner` values are `collect/denied` and `rest/granted`. `handoff` gives the untouched export at 7 with its required parent at 0; `recipient` gives a different copy at 16. The check temporarily makes the source and export paths unavailable, opens and advances that copy, checks its earlier step and parent, then checks the source and export against their earlier file snapshots (`source_and_handoff_unchanged: true`). This tests portability for these records; the source script does not issue or match a bundle receipt. To check an actual transfer, use the receipt or both manual head–digest pairs from the sender. Do not use a successful example run in place of that check.

If the script fails, keep its first `backend check failed: ...` diagnostic and the workspace, including any `source-parked` or `handoff-parked` directories left by interruption. Do not rerun in place or overwrite a remaining original. See [Recover an interrupted history](recover.md) before using one of those directories.

For the decision evidence, see [Branch and compare](branch-and-compare.md); for a standalone or older journal, [choose its own reader](migrate-and-replay.md).
