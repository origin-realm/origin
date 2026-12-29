# Using Oh

## Send one text file

Start with a file you already have. Package one set of measurements, a
review note, or a source file so someone else can recover the **exact
bytes** and check them against the copy you chose. You don't need a Git
repository, an account, or an existing task. Nothing is uploaded.

### Prepare the file

Use a trusted local Oh executable and Python 3.8 or later (standard
library only). Choose one nonblank UTF-8 file up to 2 MiB. Check that
you may share its entire contents: the tool does not redact text. Use
absolute local paths without links, in directories you control. Keep the
file and directories stable while packing. The output directory must be
new, with an existing parent. Pick a private location **outside any
existing ledger or bundle**. The tool does not search for other ledgers.

From the source tree root, replace the placeholders, quoting paths with
spaces. Use `python3` instead of `python` if needed.

```text
python -I -B cmd/oh/pack_text.py --oh "<absolute-path-to-oh>" --file "<your-file>" --out "<new-preparation-directory>"
```

The tool makes a fresh one-item ledger, copies it into a portable bundle,
and checks the packaged task, byte count and SHA-256 against the selected
file. It doesn't bring along neighboring files, earlier tasks or notes.
It preserves the file's bytes, including line endings. It never runs the file.

On exit **0**, the receipt tells you what to pass on:

- **`bundle`**: send only this directory, including its contents. It
  directly contains `this-ledger`. Keep the preparation directory private;
  it includes a separate working copy. Don't forward the local path.
- **`taskId`, `bytes`, `sha256`**: pass these three values separately
  through a trusted channel. Don't make the recipient infer them from the
  copy they're checking.

If packing fails or stops, don't send any output. Keep your original and
try again with a new directory after correcting the problem.

### Recover the file on another machine

Use a trusted copy of the same Oh version. Python and the sender's
original paths aren't needed. Point to the received folder that directly
contains `this-ledger`. Choose a **new** file outside that folder, in an
existing local directory that supports hard links. Use the three values
received separately.

```text
oh read-bundle "<received-directory>" extract --id "<taskId>" --bytes "<bytes>" --sha256 "<sha256>" --out "<new-file>"
```

In PowerShell, use `& $ohExe` instead of `oh`, with `$ohExe` set to the
trusted executable's absolute path. The bare name can invoke `Out-Host`.

Success is silent. Use the file only after exit **0**. A mismatched
value, a second task, or an existing output file causes refusal. After
an interruption, use a different new path. A match verifies the bytes,
not authorship, permission, or the claims inside them. For instance,
receiving a table of measurements does not repeat the experiment.

Already have a note kept on a task page instead of a file? See
[Hand over one kept text](../../docs/workflows/README.md#hand-over-one-kept-text).

## Using Oh in a Git repository

From ORIGIN's `cmd/oh` directory, run `go install .`. Run the commands below from the project's Git repository. By default, the ledger is under `oh/` in the Git directory; put `--repo <path> --ledger <path>` before the verb to choose both locations.

## English edition and legacy data

This handbook documents OH English edition 1. English command spellings, localized record tokens, machine-readable names, scope consent, Counter headers, and portable package members belong to a new interface edition; they are not aliases for the withdrawn localized version. Open old histories only with their matching old tools in their original environment. Do not rename or convert old ledger entries, treat a fresh directory as if it carried old authorization, import consent by text substitution, or start paid work from old evidence. Keep new English work separate from the withdrawn localized history. Initialize a new English volume in a new or empty directory. An existing volume of the matching English edition or a recoverable scaffold may be reopened only under that volume's rules. There is no automatic migration.

Replay reports the last state recorded in the selected ledger; offline replay does not check current Git scope. It can recompute supported native evidence from the bound material. For externally reported reviews, replay checks the material, receipt, and ticket bindings only: it does not independently verify the reported verdict or exit code, and it does not rerun an external validator. The legacy Counter proof DSL, winning lines, and old ledgers can be interpreted only by their matching legacy version. To retest old proof text, put a new copy in a fresh English-edition ledger, express it with the `let`/`shape` syntax, and verify it again. Never modify old signatures, history, credentials, or accepted verdicts.

## Manual resident handoff

Use `oh --ledger <volume> resident` to find available, claimed, pending-review, or rejected tasks. An operator must first use `release` below to authorize a zero-dollar volume for new manual tasks. A volume that already has a submission but was not released cannot be released retroactively. The ordinary Git entry point is unchanged. Manual residents do not start a model, incur charges, or execute commands in the task. When writing, explicitly specify `--repo <repository> --at <commit>`.

- `resident question --id <task-id> --words <original-words> --original <self-contained.json> [--needs <upstream-task-id>]` stores the original bytes and a separate task statement. `--needs` may be repeated. Use `--contract counter.check/v1` or `--contract counter.relay/v1` to pin the result semantics of the counter checker.
- `resident claim --id <task-id> --by <person> --family <model-family> --model <version>` returns the original, a claim ticket, and exact upstream references. `resident handoff --id <task-id>` retrieves the claim packet.
- `resident submit --id <task-id> --claim <claim-ticket> --by <person> --family <model-family> --body <UTF-8-body>` stores the complete submission. To return a claim before handing it to someone else, use `resident return` with the same claim ticket, identity, and `--reason`.
- A reviewer from a different person and model family first runs `resident pending-review --id <task-id>`, then runs a validator they trust. Record the result with `resident review --id <task-id> --submission <current-ticket> --by <person> --family <model-family> --exit <validator-exit-code> --stdout <verbatim-single-JSON-file> --reason <verdict>`. Explicitly choose exactly one: `--approve` or `--reject`.
  A nonzero exit cannot be approved. A specified counter contract also requires `accepted:true` and a `verdict` allowed by that contract. For older tasks without a contract, `resident review` may state one explicitly; it cannot override a contract already set. Do not guess what fields in ordinary external-validator JSON mean. The command records a failed verdict and returns nonzero; unproven is not disproven.
- `resident extract --id <task-id> --kind original|body|stdout|receipt --out <new-file>` extracts bytes without conversion and does not overwrite an existing file. In a handoff packet, `takeBody` includes `--ref` and extracts only the referenced upstream version.

To take just one piece on the local machine without first reading the full body, use the same extraction entry point (you still need permission to read the full body):

- `resident extract --id <task-id> --kind body --piece=list` lists only the full body's `sourceSha256` and each piece's index, kind, byte range, and length. Add `--ref <full-body-SHA256>` to inspect an earlier body for this task. Do not use `--out` in list mode.
- `resident extract --id <task-id> --kind body --piece=2 --ref <full-body-SHA256> --out <new-file>` saves only piece 2 as its original bytes. Indices start at 1. Supply the complete body SHA-256 from the listing so a resubmission cannot make an old piece index select bytes from a newer body. The piece receipt also gives the piece's `sha256`. Byte ranges are zero-based and half-open. Do not combine either mode with other extraction modes. If an old command value happens to look like the `--piece` option, use equals syntax to pass it literally (for example, `--out=--piece`); the ambiguous space-separated form is rejected to prevent accidentally extracting the whole item.

Piece boundaries use only simple top-level markers; Markdown structure is not parsed. A line with at least three `─` characters at both ends (a label may appear between them), or a horizontal rule containing only at least three identical `-`, `*`, or `_` characters (spaces and tabs may separate them), separates `text` pieces.
A top-level run of at least three identical backticks or tildes opens a `code` piece. Its closing line must use the same character at least as many times, followed only by spaces or tabs. An opening backtick fence's label cannot contain a backtick. Separators inside a fence are ignored. Separators, fences, and labels are not part of a piece.
LF and CRLF are recognized, and bytes inside pieces are preserved. Pure-whitespace pieces are not listed. No marker returns an empty list. An unclosed fence is neither listed nor extracted; extraction never falls back to the whole body. A piece is not a whole submission, does not inherit its verdict, is not run automatically, and is not a confidentiality boundary. Listing and piece receipts do not verify identity or grant permission to forward.

By default, a task follows only its resident material and upstream tasks; an unrelated HEAD change does not invalidate it. Add `--scope <Git-path>` when opening a task to make Git-path changes trigger the existing expiry mechanism. When carrying a volume, preserve `materials/resident`. The newer `replay` checks attachments for every manual history record. `inspect --require <task-id>` still requires that task's passing commit to be the clean HEAD. Both check ledger, attachments, and ticket bindings; neither independently verifies a claimed identity, verdict, or program exit code.

Use `oh --ledger <source> --material [--parent-volume <parent-volume>] replay --carry <new-absolute-directory>` to create a locally readable working copy that can be replayed independently (read-only is recommended).
Use local absolute paths for the source, parent volume, and destination. The destination must not exist, its parent must exist, it must not be a directory junction, and it must not be inside the original ledger. On success, the command returns a same-version `readCommand` only; it does not return a claim ticket or submission ticket.
To move the copy to another machine, transfer the entire output directory and use the same Oh version. Set `--ledger` to the new absolute path of `this-ledger` inside the output bundle; for a continued volume, also set `--parent-volume` to the new absolute path of `parent-proof` in that bundle.
A parent proof carries only necessary attachments, but its complete history still includes metadata such as every task title; permission to carry the entire history is required. A parent proof is not an independently writable ledger.
The original remains authoritative. A copy does not transfer exclusive rights, merge automatically, or become registered in the work scope. Read-only use is recommended.

For example, after moving the output directory as a whole on Windows, use PowerShell 7.3+ to explicitly select a trusted local executable of the same version and the copy's subdirectory containing `this-ledger`:

```powershell
$ohExe = Read-Host 'Local absolute path to a trusted oh.exe of the same version'
$carryBundle = Read-Host 'Local absolute path to the copy subdirectory containing this-ledger'
if (![IO.Path]::IsPathFullyQualified($carryBundle)) { throw 'The bundle root must be a local absolute path' }
$carryParent = Join-Path $carryBundle 'parent-proof'
$carryMount = @()
if (Test-Path -LiteralPath $carryParent -PathType Container) { $carryMount = @('--parent-volume', $carryParent) }
if (![IO.Path]::IsPathFullyQualified($ohExe) -or ![IO.Path]::IsPathFullyQualified($carryBundle)) { throw 'The executable and bundle root must both be local absolute paths' }; & "$ohExe" --ledger (Join-Path $carryBundle 'this-ledger') --material @carryMount replay
```

`resident handoff --id <task-id> --precedents` shows eligible read-only method precedents from this volume on its own; it does not automatically put a precedent into a claim packet, task statement, or verdict.

**Without Git**, use `oh --ledger <volume> --material resident` in an explicitly separate local directory. `resident question` can record the original words and original before a volume is released: without a verification contract it accepts non-empty UTF-8 text; with a contract it accepts one JSON object.
Registering a question does not fill in identity, authorize work, or issue a claim. An authorized operator then opens claim slots with `oh --ledger <volume> --material release --file <zero-dollar-release.json>`. Later `resident claim/submit/review/return/extract` commands keep using `--material`; do not use `--repo`, `--at`, or `--scope`.
A material receipt binds only the actual submitted-material fingerprint. Use `--material replay` to verify attachments; it cannot satisfy Git's `inspect --require`.
For a permitted full-ledger copy of an independent material volume with no parent volume, replay of external review records checks only the bindings among materials, receipts, and tickets. It does not independently verify the reported verdict or exit code and does not rerun the external program.
For records with native proofs, replay reruns the built-in checker against the original, submitted body, and prerequisite bound in that same independent volume, then checks the result fingerprint. You do not need to extract each item separately or request another external review.
Replay does not write a new verdict or decide whether to adopt the work.

### Keep one item of material without opening a task

Use `oh --ledger <local-absolute-volume-path> --material resident keep --new-ledger --body <UTF-8-file-outside-the-volume>`. This does not release a volume, issue a claim, or review anything.
Use `--new-ledger` only for a new or completely empty local directory; omit it when keeping material in an existing ordinary material volume. Use `--label` for your own one-line description if useful.
Ordinary `resident` output lists only descriptions and fingerprints. Use the listed `readCommand` to explicitly retrieve the original. If an ordinary volume later gets a native task, existing keeps remain readable, but no new keeps can be added.
A keep is bound to the original local location. It is not carried with a full-volume copy or a piece; it is not a migration backup. Keep your own original file.

**Voluntarily co-keep new material:** agree on a dedicated ordinary material ledger and have each author explicitly consent that material they newly keep there may be read and retained by authorized participants.
The organizer first keeps a self-authored agreement using `keep --new-ledger` above, then gives authorized people `oh --ledger <absolute-path-to-shared-ledger> --material resident`.
Do not add `--work-scope`, and do not open a task, release a volume, use shared inspection, or create separate private ledgers. Other authors may contribute through the menu's “independent keep” only if they are authorized to write and willing to co-keep. Readers choose by `label` and explicitly retrieve the body with `readCommand`; it is not saved automatically. This does not verify identity or grant permission. Existing personal keeps or an older shared-reading permission do not replace consent to co-keep this new material.

### Add one note to the original page of an ordinary material task

On an independent local ordinary material volume you are authorized to read and write, use `resident handoff --id` to explicitly open the original task page first. Save the note body in an ordinary UTF-8 file outside the volume.
You do not need to know who wrote it, who you are, or who currently holds the claim. The quoted text must occur exactly once in `original` (at most 1 KiB); the note body can be at most 8 KiB.
A task fingerprint alone cannot identify its volume. In PowerShell, pass the task fingerprint and source-page anchor obtained from the same handoff on the original volume:

```powershell
$q = & "$ohExe" --ledger "$volume" --material resident handoff --id="$taskId" | ConvertFrom-Json
$q.original
$quote = Read-Host 'Exact quote that occurs once in the original'
$noteFile = Read-Host 'UTF-8 note file outside the volume'
& "$ohExe" --ledger "$volume" --material resident note --id="$taskId" --question-ref="$($q.questionRef)" --page-anchor="$($q.pageAnchor)" --quote="$quote" --body="$noteFile"
```

The old form without a source-page anchor is rejected. A volume change (including using a separately saved copy) cannot reuse the old anchor. Adding tasks, claims, or reviews later in the same volume does not invalidate the source-page anchor.
To leave a note on a copy, open that page again on the copy, then explicitly leave the note there.

When you have permission to read the full page for a task in the same volume and know its ID, use
`oh --ledger <local-absolute-path> --material resident handoff --id=<task-id> --page-notes` to read only the verbatim quotes and notes on that page.
It returns the page anchor, `pageNotes`, and `fullHandoff` for returning to the full page. It does not show submissions, external-validator stdout, attachments, or personal keeps.
If a note cannot be verified, a warning says it was not shown; an empty result with a warning does not mean there were no notes. This entry point does not change the ledger, record that you read it, or grant permission to read the full page.
Without `--page-notes`, `resident handoff --id` still shows the full page and includes the original text and notes in `pageNotes`.
You do not need to guess the author's identity or find a separate mailbox. A note may be signed by its author, but the signature does not verify identity. Resubmitting the same text on the same page does not add a duplicate; it does not change the original, claim, review, or ticket and does not mean anyone has read it.
The newer `replay --carry` includes notes verified against the same page; if a note cannot be verified, no copy is published. Older Oh versions can still read the original ledger, but cannot show or carry page notes. Use the newer version to write or carry notes; do not use it to modify a live volume still used by an older version. Copies do not merge automatically with the original.
When carrying an independent ordinary material volume, you may explicitly add `--include-notes` after `replay --carry <new-absolute-directory>`. An older version that does not recognize this flag will reject the command.
Whether or not the flag is used, the newer version checks every page note it retrieves against the copy before publication; it does not guarantee inclusion of notes added during copying.

If you do not remember the task ID but have permission to read the entire ordinary material volume, use `oh --ledger <local-absolute-path> --material resident notes` with no other parameters.
It lists only task IDs, original task statements, and verbatim quotes that it verified; it does not list the note bodies. Choose a `pageNotesCommand` to read notes on one page. The command's `--page-notes=<page-anchor>` binds it to that source volume and page and cannot be used against another volume. The original `readCommand` remains available to open the full page.
This does not filter by person, record that you read anything, or create a task. If the output warns that results may be incomplete, do not conclude that no notes exist.

### Keep a local copy only on the original task page

When authorized to read and write an ordinary local material volume, first use `resident handoff --id <task-id>` to explicitly open the original task page. Keep the local copy using the task ID, fingerprint, and page anchor returned by that same handoff. You do not need to attach the original or a quote, and you may keep a copy even if the original submission was rejected:

```powershell
$q = & "$ohExe" --ledger "$volume" --material resident handoff --id="$taskId" | ConvertFrom-Json
& "$ohExe" --ledger "$volume" --material resident keep --id="$taskId" --question-ref="$($q.questionRef)" --page-anchor="$($q.pageAnchor)" --body "$localTextFile"
```

Provide all three location values together; do not combine them with `--new-ledger`. To send the body through a byte pipe, set the `--body` value to `-`. An interactive terminal or ordinary file redirection is not a substitute for a pipe.
Open the same page again in the same volume to see `localPageKeeps`, which lists only retrievable indices. Use each `readCommand`, or explicitly retrieve the full text with `resident original --ref <fingerprint> --id <original-task-id>`.
These items are not listed among global keeps or by `resident notes`, and are not carried with a full-ledger copy or a piece. They are not submissions, verdicts, or read receipts. Ordinary page notes are still carried as described above.

**Confidential failure receipts (optional):** put `--write-receipt` first after `oh`. It is only for explicit `--ledger <volume> --material resident claim|submit|review` commands. A review must still explicitly choose `--approve` or `--reject`. For a continued volume, explicitly specify `--parent-volume` as usual. This does not accept the default volume, `--work-scope`, or any other action, and it does not change existing write checks.
For example, submit a claimed material task like this:

```powershell
& "$ohExe" --write-receipt --ledger "$volume" --material resident submit --id "$task" --claim "$claim" --by "$seat" --family "$family" --body "$body"
```

Putting `--write-receipt` among the options to `resident claim/submit/review` is rejected before writing; move it to the first position after `oh`.
Normal stdout is preserved verbatim and may contain ledger material. The optional receipt changes stderr only, not the original exit code.
On command failure, stderr attempts to write one JSON line only. It has a fixed `status` and English `meaning`, and contains no path, original error, or task content.

| `status` | Meaning |
| --- | --- |
| `not_started` | The arguments were rejected; writing did not begin. |
| `unknown` | A write may have happened. Check the ledger first; do not retry. |
| `committed_reply_failed` | The action was recorded, but writing the normal stdout reply failed. Do not repeat the action. |
| `committed_rejected` | An explicit failed verdict was recorded. Do not review again; normal stdout is still preserved and the exit code is nonzero. |

For example: `{"status":"unknown","meaning":"The write may have happened. Check the ledger first; do not retry."}`. Treat an interrupted command, broken pipe, or missing/incomplete receipt that leaves the result uncertain as `unknown` too. First check the same volume read-only:
`resident handoff --id <task-id>` checks the claim packet or latest state, `resident pending-review --id <task-id>` checks the current pending submission, and `replay --log` checks recorded verdicts. Do not probe by doing the action again.

In an explicit independent local ordinary material volume, use the selected task's `resumeCommand` directly (`resident handoff --id <task-id>`, with no extra handoff options).
The output's opening `recovery` identifies the last volume step, whether the same claim ticket can still be used, whether a submission is waiting for an independent review, and whether a verdict or state change exists.
Check the public seat name, family, and full claim or submission ticket. Seeing the same number in the ledger does not prove that the last request succeeded. A newly issued claim ticket can coexist with an older task state; continue by checking the current ticket.
`lastAccepted` summarizes only the most recent accepted action for this task and its state at that step. A review's `approved` field means the reviewer approved or rejected it; it does not mean the checker passed.
`lastRefusedStep` marks only a request that was not accepted; it is not a submission or a recorded failed verdict. Not finding a matching action does not prove that nothing was written.
Do not resubmit a submission that is pending review or review a ticket that already has a verdict. A newly issued ticket after a returned claim is not the old ticket. When authorized to inspect a specific historical ticket, use `replay --submission <full-submission-ticket>`.

**Look up by original only:** if you do not know the task ID or submission ticket, use
`oh --ledger <independent-local-material-volume-you-can-read-in-full> --material replay --original <original-file>`.
Do not combine this with other options. Match the original UTF-8 bytes actually stored when the task was opened (up to 2 MiB; empty input is not allowed).
Whitespace, line endings, or JSON field ordering may prevent a match. Matching response bodies, supporting evidence, or returned drafts do not count.
Results list matches and historical tickets in task-open and submission order. `matches: []` means the checked volume had no match; `submissions: []` means a match was found but no submission was actually made.
`reviewed: false` means the ticket was not reviewed. In a reviewed record, `approved: false` means rejected; `approved: true` with `failed` means approved but the check did not pass; only `approved: true` with `passed` means it was approved and passed at that time.
Task-level `status` is the current status found by this check. Ticket-level `sameSubmission` says whether the ticket is still the same submission.
The lookup does not transfer a new verdict to an old ticket, reveal material contents, or grant permission to adopt or review. To inspect a specific ticket, separately use `replay --submission <full-submission-ticket>`.

If you remember only a few words or a function name, and are authorized to search every currently passing response in an independent local ordinary material volume, search response bodies verbatim with
`oh --ledger <volume> --material resident handoff --find-passed=<literal-text>`. It does not search menus, originals, or supporting evidence.
For each hit, `usedByPassed` lists submissions that directly bound this ticket when submitted and still pass now. Bindings are registered automatically at submission time by the task setup. A binding does not prove that anyone opened or read it, agreed with it, or changed a decision because of it; no binding does not prove it was not consulted.
When `state` (responses) or `adoptionEdgesState` (direct bindings) is `partial`, an empty result in that category cannot be treated as none.

**Check the adoption history of an exact passed ticket:** If you are authorized to read the entire independent local ordinary material volume, use
`oh --ledger <original-volume> --material resident handoff --id <task-id> --basis-history=<full-64-hex-submission>` with no other handoff options.
You do not need to claim or submit downstream work. The lookup follows verified formal adoptions from the original ticket in that volume, lists each prior and successor with its approval, separates a byte-for-byte `keep` from a `change`, and shows competing verified branch ends without choosing one.
This read-only query refers only to the checked snapshot. If it cannot verify material needed to check possible adoptions, it returns no history rather than guessing. The result contains no original, response, or verdict text.
Its `replay --submission` arguments are only for separate, authorized use in the same volume. Replay still checks the entire volume and may fail because unrelated material is missing.
This lookup does not apply to a child volume, a parent-volume mount, or a work scope.

**Attach supporting evidence to a ticket:** for an ordinary manual material task without a fixed verification contract, repeat `--evidence` on the existing `resident submit --body <UTF-8-response-path>` command. For example, in PowerShell first set `$evidencePath = Read-Host 'Local absolute path to an authorized-to-share file'`, then pass `--evidence "stdout=$evidencePath"` (short ASCII labels must be unique; at most 16 items, 256 KiB total in original bytes; the response and attachments together must not exceed 2 MiB).
Attach only material whose full-ledger audience you know and are authorized to share. Do not attach credentials, private material, local addresses, or machine names. Paths are not written to the manifest; original file bytes are visible with this submission's body to anyone who can read the full ledger. Without this flag, the existing response is unchanged.
If a response filename happens to be an option name (for example, `--evidence`), use equals syntax to pass the literal filename: `--body=--evidence`.

When you explicitly need to extract attachments, use `--material replay --submission <full-ticket> --export-dir <new-absolute-directory> --include-evidence`.
For an already reviewed ticket, the original, complete response, and review receipt are checked first. A currently pending ticket has no review receipt to export; an expired, unreviewed ticket cannot be extracted.
The output also contains the original response as `answer.bin`, flat numbered files `evidence-XX.bin`, and `evidence.json` bound to this ticket and the full response fingerprint.
Without `--include-evidence`, attachments are not read. Extracted bytes are only bytes from that ticket's body; they do not prove provenance, execute anything, or grant permission.

**Export a ticket with its direct upstream ticket:** use
`oh --ledger <local-absolute-primary-material-ledger> --material replay --submission <this-ticket> --export-dir <new-local-absolute-directory> --with-upstream <upstream-ticket>`.
Only two ordinary manual tickets that were independently reviewed and passed are accepted. The upstream ticket must be the one directly bound at the time this ticket was submitted; a different ticket with the same body or an indirect ancestor is not accepted. Do not combine this with `--include-evidence`, `--log`, `--parent-volume`, or any other option.
Under the output's `filesDir` are `selected/` and `upstream/`. Both contain original-byte copies of `original.bin`, `body.bin`, and `receipt.bin`; each `receipt.bin` includes the verdict recorded at the time.
`ticket-pair.json` lists the shared ledger header, original records for both tickets, all six file fingerprints, and the direct binding recorded at the time. The person presenting the bundle must verify it with replay in the original ledger; offline files do not authenticate the original ledger or grant permission.

**Extract one original from a portable bundle:** For a task you are authorized to read, run this without opening a summary or menu first. Supply the task ID, the original's expected 64-digit SHA-256, and its positive UTF-8 byte count from a source independent of the bundle; do not treat metadata inside the bundle as proof of those expected values.

```powershell
$ohExe = Read-Host 'Absolute local path to the trusted oh.exe'
$bundle = Read-Host 'Absolute local path to the portable bundle root'
$taskId = Read-Host 'Selected task id'
$expectedSha256 = Read-Host 'Expected SHA-256 of the original (64 hex digits)'
$expectedBytes = Read-Host 'Expected positive UTF-8 byte count of the original'
$originalOut = Read-Host 'Absolute path to a new file outside the bundle'
if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" read-bundle "$bundle" extract --id="$taskId" --sha256="$expectedSha256" --bytes="$expectedBytes" --out="$originalOut"
```

The command writes the exact original bytes only when the supplied task ID, digest, and byte count uniquely match one original. The destination must be a new absolute path outside the bundle; an existing file is not overwritten. It does not print the content or export a submission or supporting evidence. Task IDs are unchanged and may identify the work. This is not sender authentication or additional access permission.

**Check the link between a ticket pair:** use `oh read-bundle <local-absolute-pair-bundle-root> link` to inspect the step number for the selected ticket, which upstream ticket the bundle declares as its direct binding, and the fingerprints for both tickets' three files.
Add `--upstream-bundle <second-local-absolute-pair-bundle-root>` to check the complete anchor and three original-byte files for the same middle ticket. Put the bundle for the later ticket → its upstream first, and the bundle for the middle ticket → its earlier upstream second. The pair bundle root contains `ticket-pair.json`, `selected/`, and `upstream/`; it is not a ledger, so do not pass `--ledger`.
This checks only that the supplied bytes and declarations within the bundles are self-consistent. Verify ledger bindings, original verdicts, external-validator output, and current eligibility in the original ledger. A recorded binding does not prove anyone actually opened or consulted the upstream ticket. Omitting a second bundle does not mean no earlier or other binding exists. This command does not output task IDs, paths, response bodies, or verdicts.

**Read-only handoff across volumes:** use `oh --work-scope resident handoff --by=SEAT [--family FAMILY]`. Do not combine this with other global options.
The deployer puts UTF-8 `work-scope.txt` next to the installed program, not in a ZIP, source tree, or web page.
Each line has a `sha256:…` prefix, an absolute material-volume path, and, when needed for a continuation, an absolute parent-volume path, separated by single TAB characters.
Get the first field from `digest` in a single-volume command such as `oh --ledger <volume> --material [--parent-volume <parent-volume>] resident`. After deployment, more entries can be appended using that prefix.
On Windows, only read-only local drive-letter paths are allowed; directory junctions are not followed. Ambiguous copies, mismatched headers, damaged volumes, and sealed primary ledgers are rejected.
If there is not exactly one current piece of work, the command returns no original or write command. A seat name locates work; it does not verify identity or grant permission.

Within the same configured scope, use
`oh --work-scope resident next --by=SEAT --family=FAMILY [--model=ACTUAL_VERSION]`.
After checking that the entire scope and all volume headers are unchanged, it first returns one read-only locator command for the seat's unique claimed, pending-review, or rejected task. If the seat name is ambiguous or there is more than one unfinished item, it returns no task payload. When the seat has no unfinished task, it lists `availableClaims` and `independentReviews` in configured volume order. Each volume includes its registration prefix `pin` and current header `digest`.
Without a version, it returns only a claim item's task-specific inspection command. With an actual version, it returns a `claim --pick` command pinned to the original ticket in one ledger; the person must still run it explicitly. For independent reviews it returns only read-only pending-review and extraction commands for the current ticket; it does not review or reserve an item.
Continuation commands include the configured `--parent-volume`. The command does not expand anyone else's original, verdict, or returned content.

Material-volume pending-review instructions include `resident pending-review --id <task-id> --submission <full-submission-ticket>`. After another submission is made for the task, the old instruction does not open the new ticket. If the task is still awaiting that same ticket, work on another task does not prevent opening it. The manual form with only `--id` still displays the task's current pending submission.
Open a listed pending-review ticket from `next` to see the full review guidance. These instructions do not grant review permission.

**Claim only a particular original:** with `--work-scope`, or with an explicit single-volume command that limits the original, `originalSha256` on each claim candidate is the full SHA-256 of the original bytes and distinguishes tasks with the same name.
An explicit single-volume command that does not limit the original still uses the short candidate without a fingerprint. `--model` controls only the claim command.
Add `--original-sha256=<full-64-digit-hex-fingerprint>` to the `resident next` command above (also allowed with an explicit single-volume command) to list only claimable tasks that match. If there is already an active claim or pending review, it still returns the read-only handoff first. Choose any matching item; you do not have to choose the first.
After supplying the actual version, run the selected item's `command` (for ordinary material, `shortCommand` is also available).
Keep both `--pick` and the same `--original-sha256` in the returned command. If either is omitted or changed, or the original changes, the claim is refused rather than switching to another task.
Without this filter, the existing selection tickets and claim flow are unchanged. A fingerprint is not an identity credential and does not expand the work scope.

**Short receipts for ordinary material:** use `shortCommand` on an ordinary-material candidate from `next`, or add `--view short` to an existing `claim` command. Without it, the full claim packet is returned. The short receipt retains the issued claim ticket, a task-statement excerpt, original fingerprint, reviewed prerequisites, and submission instructions, without expanding the original. Save the original bytes with `takeOriginal`, or use `fullHandoff` to see the original words and full claim packet. A short view does not skip material checks. The volume header is rechecked before publishing the receipt, but the receipt does not lock later writes or change submission eligibility.
After a disconnect following a claim, first use `oh --work-scope resident handoff --by=ORIGINAL_SEAT --family=ORIGINAL_FAMILY --view short`, or use the equivalent explicit single-volume handoff by seat name. If it has already been submitted, check only the current submission ticket and whether it is awaiting an independent review; do not claim again or resubmit.
If a claim must be returned, the current holder can use `returnCommand` from the full claim receipt, or `work.returnCommand` from a short receipt and seat-name handoff. It includes the current claim ticket so you do not have to copy it by hand. Fill in the actual reason before running the ordinary return command.
Do not use `--handoff` and do not promise that someone else will take over.

**Explicitly inspect a shared full ledger:** only after the deployer has confirmed that everyone able to call this installed program is authorized to read all material in the target ledger, including future additions, may they set `work-scope.txt` at the trusted deployment location next to the program to one line:
`shared:sha256:…<TAB>absolute-path-to-material-volume`.
Use a literal TAB between the two fields. Parent volumes, other lines, and blank lines are rejected. A bare `sha256:…` prefix does not enable full-ledger inspection.
Run `oh --work-scope resident` with no other options to display the single-volume task menu, even when the current seat has no assigned work and wants to inspect it.
The menu lists the volume path, task statement, status, recorded claim ticket, and existing extraction and write commands. It does not expand submission bodies or run those commands.
The scope menu does not inspect independent keeps. If you see “single-volume entry,” first obtain permission to read every independent keep in that volume.
A dedicated volume with only keeps and no tasks cannot use this scope entry point; use the “Voluntarily co-keep new material” flow above to enter it directly.
Configuration is the deployer's declaration of shared access, not access control. It does not verify seat names or grant read/write permission.
To see verifiable correction notices in `amendmentNotices`, use the menu to run the explicit single-volume `resident next` command with `--ledger`. Scope-mode `next` and `handoff` do not add notices; output stays the same before and after a notice is marked. Before downgrading to an older version such as B9, remove the `shared:` prefix and retain the bare prefix.

In a material volume, `resident handoff --id <task-id>` shows `segmentFacts` only for a segment that has passed native replay and has been approved.
`state.steps` is the cumulative number of actual primitive steps as a decimal string; `state.cost` is cumulative static cost; `dynamicWork` is cumulative dynamic work; `actions` is the number of top-level actions in this segment.
`directPriorCalls` lists only direct positive-round calls to a prior proof in this segment (action indices start at 1, slot indices at 0, and `rounds` is the decimal string for the first argument). It does not count indirect calls or calls from earlier segments; use `state.used_prior` to see whether any prior proof was used cumulatively. A passing prefix is not a whole-machine conclusion.

To ask about a previous verdict, create an ordinary material task in the same volume (do not specify `--native` or `--contract`):
`resident question --id <clarification-task-id> --words <follow-up-question> --original <JSON-file> --needs <original-task-id>`.
Specify only this one `--needs`. The original must be a UTF-8 JSON object without a BOM and have exactly these six fields:

```json
{"kind":"oh-review-question/v1","task":"<original-task-id>","reviewRef":"<ref-from-review-record>","submissionRef":"<original-submission-ticket>","bodySha256":"<SHA-256-of-original-submission-body>","quote":"<verbatim-span-occurring-once-in-original-verdict-reason>"}
```

Use `--material replay --log` in the same volume to find the actual review-record `ref` (not the external receipt SHA). Get the ticket and body SHA from the original task's handoff packet. Then inspect `reviewFollowups` with `resident handoff --id <original-task-id>`; the reference applies only to the current submission.
The response follows the ordinary claim/submit/review process. A pending review is not a pass. The follow-up task's state does not change the original ticket's verdict, and the recorded name does not verify a natural person's identity.

For a pure counter-checking task, explicitly set `--native counter-resident/v1/rule` on `--material resident question`. For a follow-up task that depends on a native rule already accepted in the same volume, use `--native counter-resident/v1/relay --needs <rule-task-id>`.
For both kinds, submit a body whose bytes are identical to the original for that task. A reviewer from a different person and model family must still explicitly choose `--approve` or `--reject`, but must not pass `--exit`, `--stdout`, or an external-validator `--contract`. Same-volume native review reruns against bound material; it does not turn an old external review into native proof.

To have a resident find a certificate independently, use `--native counter-problem/v1/rule` or `--native counter-problem/v1/relay`. Both tasks use the same problem JSON containing only `contract` (with value `counter.check/v1`) and `machine`; the original contains no rule, follow-up, or ready-made answer.
A follow-up task uses `--needs <rule-task-in-the-same-volume>` and relies only on the required prerequisite that passed native checking. Once the question is claimed, submit the newly found certificate with `resident submit --body`. The older `counter-resident/v1` mode still requires the original and response body to have identical bytes.

**Independent short-prefix halting proof:** register this only in a new, isolated test volume; it does not automatically add a task to a live volume:
`oh --ledger <test-volume> --material resident question --id <task-id> --words <original-words> --original <problem.json> --native counter-prefix/v1/halts`.
The original uses the same problem JSON containing only `contract: "counter.check/v1"` and `machine`; do not use `--needs`.
Use `resident preflight --id <task-id> --body <certificate.json>` to check a complete certificate from the all-zero starting state that proves the same machine halts. Passing preflight is not a submission or review: still claim the task and submit with `resident submit --body`, then have a reviewer from a different person and model family run native review.
Limits: original problem at most 1 KiB; machine at most 12 instructions and 8 registers; certificate at most 16 KiB and 8 branch-free macros; each macro at most 64 primitive actions, with at most 256 across all macros; each macro at most 8 parameters; nonnegative coefficients at most 65535.
Entry arguments must be concrete constants of at most 64 bits. An entry may have at most 2048 actions; the expanded count may be at most 5,000,000 primitive steps. An over-limit proof is incomplete, not a disproof.
B6 `67c7388` and earlier versions do not include this checker. Do not share a material volume with an older version: replaying the full volume containing this task under an older version yields `unavailable`, not a machine-checking failure.

1. Write `question.json`, preserve the original words in `words`, define the check, and run `oh question --file question.json`.
   For example, this fix must make startup work and depends on the upstream `setup` task:

   ```json
   {
     "task": "startup",
     "question": {
       "words": "Startup must create a ready file.",
       "kind": "fix",
       "check": ["sh", "-c", "./start || exit 2; test -f ready || { echo 'ready missing'; exit 1; }"],
       "base": "main",
       "redContains": "ready missing",
       "scope": ["inputs/startup"],
       "needs": ["setup"]
     }
   }
   ```

   `base` is converted to a commit ID when the task is registered. `fix` and `feature` require a baseline and the exact failure output (exit code 1 by default; use `redExit` for 1–125; startup failure or interruption does not count as red).
   `refactor` and `research` can omit the baseline; they do not claim there was a prior red run.
   The check must run in two clean checkouts. It should print the asserted failure itself, rather than wrapping an environment error as the expected failure.
   `scope` is a literal list of repository files or directories; `.` means the entire tree. A listed path may not exist yet.
   Omit `needs` when there is no dependency.
   If you have several tasks ready, put them in a JSON array and run `oh question --batch --file questions.json` once, opening only one write session.
2. Commit the finished work to Git. Run `oh submit --id startup --by Alice --family Sol`.
   By default it submits HEAD. To submit another commit, use `--at <rev> submit --rev <rev> …`.
   If you cannot proceed, use `submit --id startup --by Alice --family Sol --blocked "missing input"`.
3. A reviewer from another model family reads the task and actual result, then issues a verdict for this submission. A normal Git pending-review item's `reviewTarget` contains exactly the four values needed for the verdict. For example, in Windows PowerShell, use `oh.exe` to avoid a default `oh` alias, then select the task:

   ```powershell
   $taskId = 'startup'
   $view = oh.exe inspect
   if ($LASTEXITCODE -ne 0) { throw 'oh.exe inspect failed; the pending ticket was not read.' }
   $task = ($view | ConvertFrom-Json -ErrorAction Stop).tasks | Where-Object { $_.task -ceq $taskId }
   if ($null -eq $task -or $null -eq $task.PSObject.Properties['reviewTarget']) {
       throw 'This item has no current ordinary Git pending-review ticket.'
   }
   $task.reviewTarget | ConvertTo-Json
   ```

   The four values bind the original submission; they are not `comparedTo` or the current worktree, and they do not mean approval. If `reviewTarget` is absent, do not fill the fields from another ticket. Copy the four values exactly into `review.json`. The independent reviewer fills in `by`, `decidedBy`, `approved`, and `reason`:

   ```json
   {
     "task": "startup",
     "submission": "<reviewTarget.submission>",
     "commit": "<commit>",
     "tree": "<tree>",
     "by": {"name": "Bob", "family": "Opus"},
     "decidedBy": "Bob",
     "approved": true,
     "reason": "Compared with the original task, this version is acceptable."
   }
   ```

   `oh review --review review.json` runs the check itself and records the receipt; it does not accept an externally supplied exit code. The baseline is the old commit rerun after submission, so it does not prove the developer ran it before writing code.
   No submitter of this task on this same commit and tree, or member of that submitter's family, may review it; the submitter cannot decide the verdict either.
   If the temporary checkout's HEAD, index, or tracked files change while the baseline or submission check is running, no receipt is recorded. Untracked test output alone does not affect this check.
   This command does not start another agent. When `approved: false`, a rejection reason is required.
   Keep these input JSON files outside the repository or inside the Git directory but outside tracked product content.
4. `oh inspect` shows the commit checked, each task's status, expiration reason, and approver.
   `oh inspect --log` also shows events, tool versions, and rejected records.
   `beforeRed: false` means this check has never failed. An online command records a scope change as soon as it detects one; later submission or check failures do not erase that change.
5. Copy the entire ledger directory to another machine and run `oh --ledger <path> replay --log`.
   The copy does not need the original repository or services unavailable while offline. Replay shows only the last state observed in the ledger; it does not claim to have checked the current Git scope.
   If an old volume accepted same-version self-review or a released task that could not be claimed, the original ledger can still be viewed offline. `historicalRefusal` marks the first such event; that ledger cannot be used for online approval or continued writing.

## Claim, release, and opening another volume

An independent ledger without a `release` can still accept submissions directly. To submit by claim ticket, first record who authorized assignment, how many households, which model families may be assigned, and the maximum amount in cents with `oh release --file release.json`:
`{"release":{"households":1,"families":["Sol"],"maxUsdCents":0,"decidedBy":"Owner"}}`.
This records a decision only; it does not start a model or make a payment.
Use `oh claim --file claim.json`, for example:
`{"task":"startup","claim":{"by":{"name":"Alice","family":"Sol"},"model":"sol-6.2","packet":"<SHA-256-of-wake-packet>"}}`.
Get the current `claimRef` from `inspect`. Include `--claim <claimRef>` when submitting, including when reporting that work is blocked.
An old claim ticket cannot be used to submit. Claiming and releasing do not review work. In an independent volume, the original submitter cannot use `submit --blocked` to change an already-passing task into a blocked one.

A volume accepts at most 40 tasks; task 41 is refused, while already registered tasks can still be claimed, submitted, and reviewed.
Stop issuing new claims at record 280 or when only finalization room remains. Existing claims and pending reviews can still be completed; a volume can hold at most 300 records. Unfinished tasks do not cause an open claim volume to seal early.
After `inspect` shows `sealed: true`, register new tasks in an empty new volume using `oh question --next <new-directory> --file question.json`, then use `--ledger <new-directory>`. Before switching volumes, record the scope change in the original volume and then decide whether switching is allowed. The old volume can still be replayed; online operations still compare against the saved scope.
A volume hosted by the resident house does not use this command's direct write entry point. The resident house provides its own manual review entry point; an independent command does not bypass a host-owned volume or a missing entry point. Before creating a new hosted volume, the target directory must be absent or empty. Keep the question, TSV, and permit input files outside that directory. An existing matching English volume or a recoverable scaffold may be reopened only as its own rules allow.

## Completion gate

Any tool can run `oh inspect --require startup`. It returns 0 only when the current clean HEAD itself has a bound passing record. A pass on another commit in the past does not open the gate.
