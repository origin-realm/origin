# Oh: answer a question and carry the evidence

Claim an exact question, submit your answer for independent review, and check what a handoff proves without treating it as permission.

Oh is a local tool, separate from `origin-world`. Use a trusted Oh executable that matches the ledger's format. If none was supplied, build from the matching Go source and its dependencies, from the module root with Go 1.23 or later. In PowerShell, use the absolute path rather than the bare `oh` name, which can resolve to `Out-Host`.

To use an existing executable:

```powershell
$ohExe = Read-Host 'Absolute path to your trusted Oh executable'
```

Or, to build a new executable instead (on Windows):

```powershell
$ohExe = Read-Host 'New absolute path for oh.exe in an existing directory'
if (Test-Path -LiteralPath $ohExe) { throw 'Choose a new executable path.' }
go build -o $ohExe ./cmd/oh
if ($LASTEXITCODE -ne 0) { throw 'Oh build failed.' }
```

Choose the right entry:

- **You were invited to work on a question:** use the original writable ledger, not a copy. The following workflow is for an independent ordinary materials ledger, not a Git task, a continued ledger, or a host-owned volume.
- **You want to see how an accepted answer changed:** [Trace its formal adoptions](#trace-how-a-passed-answer-was-adopted) in the original volume, with permission to read it in full.
- **You received a bundle:** inspect or extract it read-only. It does not authorize claims on the source ledger.
- **You only want to send one file:** skip to [Send and check one text file](#send-and-check-one-text-file). No ledger or account is needed before you start.

## Answer a question in a local ledger

The operator gives you the **absolute path of the original local volume**, one task ID, and permission to read and write that task. Use your actual declared seat, model family and model version as agreed with the operator. These identify who the ledger records for the work, not who has logged in; the surrounding filesystem access controls are still required. A fingerprint is not a credential. Do not use another claimant's name or ticket, and do not put service keys or credentials into a question, body, or evidence file.

### Find and claim the task

Use PowerShell 7 for these examples. Provide an ordinary local path without links and check the task and original with the person who invited you. One task ID can exist in more than one volume.

```powershell
$volume = Read-Host 'Absolute path to the original authorized local volume'
$taskId = Read-Host 'Task ID supplied by the operator'
$seat = Read-Host 'Your declared seat'
$family = Read-Host 'Your authorized model family'
$model = Read-Host 'Your actual model version'
$local = @('--ledger', $volume, '--material')

& $ohExe @local resident handoff "--id=$taskId"
if ($LASTEXITCODE -ne 0) { throw 'Could not read the selected task.' }
```

Check `task.task`, `task.question.words`, `original` and `originalSha256`. If you were handed an expected original hash separately, compare it before claiming. If work already exists for you or a submission is pending, inspect it rather than getting a new ticket. The operator must have recorded a zero-dollar release for the declared family; registering a question alone is not release.

```powershell
$expectedOriginal = Read-Host 'Verified full originalSha256 (lowercase)'
$selectionRaw = & $ohExe @local resident next "--by=$seat" "--family=$family" "--model=$model" "--original-sha256=$expectedOriginal"
if ($LASTEXITCODE -ne 0) { throw 'Could not list authorized claim choices.' }
$selection = $selectionRaw | ConvertFrom-Json
$choices = @($selection.availableClaims | Where-Object {
    $_.task -ceq $taskId -and $_.originalSha256 -ceq $expectedOriginal
})
if ($choices.Count -ne 1 -or !$choices[0].ticket) { throw 'No exact selectable task; read the original handoff.' }
$pick = $choices[0].ticket

$claimRaw = & $ohExe --write-receipt @local resident claim "--pick=$pick" "--by=$seat" "--family=$family" "--model=$model" "--original-sha256=$expectedOriginal"
if ($LASTEXITCODE -ne 0) { throw 'Claim did not return success; check the original task read-only.' }
$claim = $claimRaw | ConvertFrom-Json
$claimTicket = $claim.task.claimRef
if (!$claimTicket) { throw 'No claim ticket returned; inspect the same task.' }
```

The `availableClaims[].ticket` is a selection ticket; it does not authorize submission. Keep the original hash filter with `--pick` and do not add `--id` to that claim. A stale selection does not claim another question.

The full claim view contains `claimPacket` and, when applicable, `upstreamMaterials`. An upstream `takeBody` command uses the bound body fingerprint rather than the latest text that happens to share that task's name. Review the original and those prerequisites before answering. For a claim already held by your original seat and family, read `resident handoff --id` and confirm the holder before recovering that claim ticket. A claim held by someone else is not yours to continue.

### File the answer and hand it to the reviewer

Write the complete response as UTF-8 in a file outside the volume that you have permission to share with its readers. `--body` takes a **path**, not answer text. Optional `--evidence 'label=/absolute/path/to/file'` flags attach exact file bytes to an ordinary manual submission without a fixed contract: up to 16 distinct short ASCII labels, 256 KiB total, and 2 MiB including the response. Attachments are visible to readers of the complete ledger; a label does not restrict access.

```powershell
$ticket = $null
$body = Read-Host 'Absolute path to your UTF-8 response file'
$submitRaw = & $ohExe --write-receipt @local resident submit "--id=$taskId" "--claim=$claimTicket" "--by=$seat" "--family=$family" "--body=$body"
if ($LASTEXITCODE -ne 0) { throw 'Submit did not return success; check the original task read-only.' }

$submitted = $submitRaw | ConvertFrom-Json -ErrorAction Stop
$submittedTicket = $submitted.task.submissionRef
if ($submitted.task.task -cne $taskId -or $submittedTicket -isnot [string] -or $submittedTicket -cnotmatch '\A[0-9a-f]{64}\z') {
    throw 'No exact submission ticket returned; check the original task read-only.'
}
$ticket = $submittedTicket
```

Give the authorized reviewer the ledger location, task ID and **full submission ticket from the submit response**, not your claim ticket. A task can receive a replacement submission. If the response or ticket is lost, [recover the exact submission](#recover-before-attempting-another-write); do not substitute the ticket currently listed under that task ID. Review is a separate act by a different person and model family. If you have not submitted and must step away, the current claimant can use `resident return "--id=$taskId" "--claim=$claimTicket" "--by=$seat" "--family=$family" "--reason=$reason"` with an actual reason. A return doesn't guarantee that somebody will pick it up.

### Review what was actually filed

The reviewer sets up `$ohExe`, `$local` and `$taskId` in their own shell, then enters the exact ticket from the handoff:

```powershell
$ticket = Read-Host 'Full submission ticket from the handoff'
if ($ticket -cnotmatch '\A[0-9a-f]{64}\z') { throw 'Use the full submission ticket from the handoff.' }
& $ohExe @local resident pending-review "--id=$taskId" "--submission=$ticket"
if ($LASTEXITCODE -ne 0) { throw 'Could not open the handed-off submission; do not review a replacement.' }
```

This refuses an old ticket rather than showing a replacement. If it refuses, stop before extracting or reviewing; an authorized reader can use `replay --submission` with the original ticket to check its historical record. Use `reviewGuide.takeOriginalCommand` and `reviewGuide.takeBodyCommand` to obtain exact bytes in new files. The latter uses `resident extract --kind body --submission` with the pending ticket, not the body hash. For the ordinary external-review route, run your trusted validator separately against those inputs. Capture its original stdout bytes, a single UTF-8 JSON object without BOM, without reformatting or re-encoding them. Retain its actual exit code. Then record your verdict:

```powershell
$reviewer = Read-Host 'Independent reviewer seat'
$reviewFamily = Read-Host 'Independent reviewer model family'
$exitCode = Read-Host 'Actual validator exit code'
$stdoutFile = Read-Host 'Absolute path to the verifier original JSON stdout file'
$reason = Read-Host 'Your actual verdict and reason'
$decision = Read-Host 'Type --approve or --reject for your verdict'
if ($decision -cnotin @('--approve', '--reject')) { throw 'Choose one verdict.' }
& $ohExe --write-receipt @local resident review "--id=$taskId" "--submission=$ticket" "--by=$reviewer" "--family=$reviewFamily" "--exit=$exitCode" "--stdout=$stdoutFile" "--reason=$reason" $decision
```

A nonzero validator exit cannot pass. Do not infer the meaning of arbitrary verifier JSON. On an unpinned ordinary task the optional `--check-input` approval gate checks the report's `taskId`, `submissionRef`, `originalSha256` and `bodySha256` against the exact submitted inputs, and requires `verifierSha256`, `ok:true` and a nonempty `checks` list. This checks the report's declarations, not what a program read or how it ran. For a task that instead specifies a supported **native** check, follow its own `reviewGuide`: Oh replays that verifier against the bound input, and the reviewer must omit `--exit`, `--stdout` and an external `--contract`.

Replay in the original ledger with `& $ohExe @local replay --submission $ticket`. External review replay checks the original material, receipt, and ticket bindings; it does not rerun the external verifier, establish identity, or independently prove its exit code or verdict. A receipt is for **that** submission, not its replacement. For authorized reviewed evidence exports, add `--export-dir` with a new absolute directory and `--include-evidence`; the export's `evidence.json` binds the numbered files to that ticket. It does not execute or verify a claim inside an attachment.

### Carry a volume or recover a missing export receipt

Use `replay --carry` to copy an existing local materials volume you are authorized to carry in full. This is not the [one-text-file package](#send-and-check-one-text-file): check what the whole volume will disclose, including task titles and any verified page notes that travel with it. For an ordinary standalone volume, use the same `$ohExe` and `$local` as above, with a **new absolute destination** in an existing ordinary local parent, outside the source volume:

```powershell
$carryDestination = Read-Host 'Absolute path to a new carry destination'
& $ohExe @local replay --carry $carryDestination
```

A successful stdout receipt contains `readCommand` and `meaning`. The bundle root is a **generated child** of the destination, directly containing `this-ledger`. The outer destination is not the bundle root. An optional `--include-notes`, if supplied, must come last and is only for a standalone ordinary volume. A continuation requires an explicit `--parent-volume` before `replay` and carries a `parent-proof` alongside `this-ledger`; permission must cover the complete parent history, even though only needed attachments are copied. Locally retained independent materials do not travel.

If the command reports **“The bundle was published, but writing the receipt failed”**, the nonzero exit does not undo the copy. The diagnostic names the bundle's child directory under the original `--carry` destination. If stdout is missing or incomplete and there is no conclusive diagnostic, inspect only that original destination before deciding whether another export is needed. A directory name alone is not verification. With the same trusted Oh version, read the identified child without reopening it for writes:

```powershell
$carryBundle = Read-Host 'Absolute path to the generated child containing this-ledger'
& $ohExe read-bundle $carryBundle summary
if ($LASTEXITCODE -ne 0) { throw 'Could not verify the carried bundle; preserve it for inspection.' }
```

The source is still authoritative. A carry is for read-only use; it does not transfer exclusive authority, merge changes, register a work scope, or prove that anyone received the bundle.

A `replay --submission … --export-dir …` export has the same publication/receipt distinction, including the two-ticket `--with-upstream` form. On success, `filesDir` is the generated child. **“The submission files were exported, but writing the receipt failed”** identifies that child under the original `--export-dir` destination even without usable stdout. Keep the files and, before sharing or retrying, match them to the exact ticket and its recorded material fingerprints in the authorized source volume. This child contains exported ticket files, not a `read-bundle` ledger. Neither the output location nor the publication diagnostic proves a passing verdict, reruns the verifier, or grants access.

### Trace how a passed answer was adopted

To see what was formally adopted from an accepted answer, query the **original standalone local ordinary materials volume**. You must be authorized to read the **entire** volume, not just one assigned question. This is not a bundle, a work-scope query, a continued volume, a parent-volume mount, a Git ledger, or a native-checker volume. You do not need to open or claim a downstream task.

Use the intended task ID and that task's exact passing submission ticket, for example from `task.submissionRef` in an authorized handoff where `task.status` is `passed`. Use the full 64 lowercase hexadecimal characters. A claim ticket, body hash, review reference, or another submission for the same task is not a substitute.

```powershell
$basisTask = Read-Host 'Task ID for the exact passed submission'
$passedTicket = Read-Host 'Full submission ticket for that passed task'
$basisRaw = & $ohExe @local resident handoff "--id=$basisTask" "--basis-history=$passedTicket"
if ($LASTEXITCODE -ne 0) { throw 'No verified adoption history returned.' }
$basis = $basisRaw | ConvertFrom-Json
$basis | ConvertTo-Json -Depth 12
```

Use just those two handoff options. In the result:

- `queried` is the exact answer you asked about; `original` is the first approved ticket in its family. `digest` and `throughStep` identify the checked snapshot.
- `adoptions` lists verified `prior` and `successor` tickets in approval order, with their `reviewRef` and `reviewStep`. An optional `reviewBasis` is the separately bound basis for that review. `disposition: "keep"` retains exactly the same body bytes; `"change"` records adoption of a changed answer.
- `verifiedBranchEnds` shows competing verified endpoints without ranking or merging them, even if their bodies match. For an original with no verified adoption, expect an empty `adoptions` list and the original as the branch end.

`coverage: "verified-only"` applies to this snapshot. If the ticket does not match a passed task, required evidence is missing, or the volume changes while reading, the command refuses; a refusal is not an empty history. The response contains no original, answer, or verdict text. To inspect a selected ticket separately, use its `sameLedgerReplayArgs`, equivalent to `replay --submission` with that full ticket, only in this same volume and only with permission. Full replay can refuse because unrelated material is missing.

Adoption here means an explicit, verified record linking work; it does not prove anyone read or used the answer elsewhere. The lookup neither chooses a branch for you nor changes claims, tickets, verdicts or access.

### Recover before attempting another write

Use `resident handoff --id` with no extra handoff options to read `recovery` and the current task state. This is not the receipt for your last command. If your submit response was lost, recover a ticket only from an accepted submission that matches your original claim ticket, seat and family. For example, if `recovery.lastAccepted` records that exact `submit`, use its `submissionRef`. If you cannot identify it, stop before handing off or retrying. Do not use a task-ID-only pending read to obtain a replacement ticket. With the exact ticket, use `resident pending-review --id … --submission …` or, if authorized, `replay --submission …` to inspect its recorded status. An interrupted command or missing receipt does not mean the action failed.

`--write-receipt` must go first after the executable; for these three commands it gives a restricted diagnostic on stderr and does not change stdout or the exit code. `not_started` means writing did not begin. `unknown` means check first. `committed_reply_failed` means do not repeat the recorded operation. `committed_rejected` means a negative verdict was recorded despite a nonzero exit; don't review twice. Stdout can still contain the work, so do not publish it as a sanitized log.

## Open a volume for someone else's question

If you are the authorized operator, set `$local` to `@('--ledger', $volume, '--material')` for a **new or empty** absolute materials directory and choose the actual `$taskId` to give the responder. Save one authorized UTF-8 original outside the volume. The manual `resident question` can store it before release:

```powershell
$words = Read-Host 'Exact wording of the question'
$original = Read-Host 'Absolute path to the UTF-8 question material'
& $ohExe @local resident question "--id=$taskId" "--words=$words" "--original=$original"
```

After that succeeds, put an authorized release in a separate JSON file: `release` contains a positive integer `households`, an array `families` of the actual allowed names, `maxUsdCents` set to `0`, and a nonempty `decidedBy` naming the person who authorized it. Give it to `& $ohExe @local release --file $releaseFile`. A release records authorization; it does not pay, launch a model, expand filesystem permissions, or file a review. Give the intended claimant the actual task ID and path after access is in place.

## Send and check one text file

This is a different operation from submitting an answer. Choose one shareable, nonblank UTF-8 file of at most 2 MiB. Use trusted matching source for `cmd/oh/pack_text.py` plus a trusted Oh executable and Python 3.8 or later; the helper is **not** part of `oh.exe`. It does not need Git or credentials. From the source root, point it to an ordinary absolute input path and a new preparation directory with an existing parent, outside any existing volume or bundle:

```powershell
$sourceFile = Read-Host 'Absolute path to the shareable UTF-8 file'
$prepDir = Read-Host 'Absolute path to a new private preparation directory'
python -I -B cmd/oh/pack_text.py --oh "$ohExe" --file "$sourceFile" --out "$prepDir"
```

Only on exit 0, send the directory reported under `bundle`, the one directly containing `this-ledger`. Keep the preparation directory and working ledger private. Send `taskId`, `bytes`, and `sha256` separately through a trusted channel. Nothing uploads automatically or redacts the original file. On failure, keep your original and use a different new directory after resolving the cause.

The recipient uses the matching Oh executable; no Python or sender-local path is needed:

```powershell
$bundle = Read-Host 'Absolute path to the received directory containing this-ledger'
$taskId = Read-Host 'Task ID received separately'
$expectedBytes = Read-Host 'Positive byte count received separately'
$expectedSha = Read-Host 'Full SHA-256 received separately'
$outFile = Read-Host 'Absolute path to a new file outside the received bundle'
& $ohExe read-bundle $bundle extract "--id=$taskId" "--bytes=$expectedBytes" "--sha256=$expectedSha" "--out=$outFile"
if ($LASTEXITCODE -ne 0) { throw 'Extraction failed; do not use the output.' }
```

Use a new absolute output path in an existing writable local directory outside the bundle, without links, on a filesystem supporting hard links. Success is silent. The check refuses anything other than one standalone ordinary task without a fixed verifier, and refuses a mismatched task ID, byte count or digest, or an existing output. After interruption use a new output path. A match establishes exact original bytes, not sender identity, permission, claims in the file, or a review. This package carries no earlier work, page notes or answers.

## Source interfaces and other ledger modes

- `worldpack/oh` is the ledger library (`NewLedger`, `Ledger.Open`, `Ledger.Append`, `Ledger.Replay`, `Snapshot`). `worldpack/oh/rules` defines the record types and transitions; `worldpack/oh/resident` manages the material archive and evidence checks (`Open`, `Check`, `PortableBundleLedger`, `Archive.BasisHistory`). These are local Go interfaces, not remote account APIs.
- `cmd/oh` is the CLI and binds workflows to local storage and, only in its Git mode, to tracked scope. Its `house` subpackage powers separate host-owned operations; `tenant` is the client used by the opt-in `resident once` path for an already-running local provider; `precedent` selects read-only method leads. None of those is needed for manual claim and review, and a method lead is not a proof or a write ticket. This guide does not authorize paid-provider use.
- Git mode and materials mode are not interchangeable. A materials receipt does not satisfy `inspect --require` for a clean Git HEAD. Use the matching tool and the actual operator's workflow for Git, hosted or continued volumes. Don't rename or edit older ledger data to bypass format or authorization checks.
