# Hand off a saved decision or a work item

[Documentation](../README.md) · [Resume a Cistern decision](#cistern-resume-a-saved-decision) · [Send a file](#oh) · [Read a page note](#read-a-note-on-the-received-page) · [Transfer a kept text](#hand-over-one-kept-text)

Use the Cistern runner to finish a saved choice and replay its outcome. To hand off a file you already have, [pack just that file](#oh). A note on a task page and a text already kept in a ledger need different commands.

## Cistern: resume a saved decision

Finish the keeper's last saved choice without a fresh provider call, then verify that the water level actually reaches 6.

Use the standalone [Cistern runner](../../hosts/cistern/cmd/cistern/main.go) from `hosts/cistern`. This is not the rain-and-water experiment in [Catchment](../../worldpack/catchment/execution.go). In the [Catchment handoff check](../../scripts/check-backend.py), a rule-based policy uses evidence from a verified donor history; the script transfers a learner branch and its required parent prefix. Here you're moving a Cistern world journal **and** the host's saved decision attempts. A handoff prepared for one runner is not an input to the other.

### Sender: leave the final choice unsubmitted

From the root of the full checkout, use Go 1.23+ and PowerShell 7 on Windows or Linux. Cistern is part of the root Go module. The `-C hosts/cistern` option runs Go from the Cistern host directory. The commands build the runner and write a fresh trial outside the checkout. They need no model, endpoint, or key. The checkout contains the Go rules used to author the world; `author` generates `aion.json` (the realm definition used below) and `host-roster.json` (the host bindings for reference).

~~~powershell
$work = Join-Path ([IO.Path]::GetTempPath()) ('origin-cistern-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $work
$name = if ($IsWindows) { 'cistern.exe' } else { 'cistern' }
$cistern = Join-Path $work $name
go -C hosts/cistern build -mod=readonly -p=1 -o "$cistern" ./cmd/cistern
if ($LASTEXITCODE -ne 0) { throw 'cistern build failed' }

function Invoke-Cistern {
    & $cistern @args
    if ($LASTEXITCODE -ne 0) { throw "cistern exited $LASTEXITCODE" }
}

$send = Join-Path $work 'send'
Invoke-Cistern author -out "$send"
$sendArgs = @('-aion', "$send/aion.json", '-journal', "$send/world.jsonl", '-attempts', "$send/attempts")
Invoke-Cistern prepare @sendArgs -provider scripted
Invoke-Cistern continue @sendArgs -provider scripted -pause-at 5
$receipt = Invoke-Cistern observe @sendArgs -handoff -trusted-operator
$handoff = $receipt | ConvertFrom-Json
if ($handoff.status -cne 'ready_cached_proposal' -or $handoff.next_moment -ne 5 -or
    $handoff.request_id -cne 'cistern-005') { throw 'The last proposal is not ready for handoff' }
$receipt
~~~

`prepare` saves moment 0 without submitting. `continue -pause-at 5` commits moments 0–4, then prints a `proposal_saved` for `cistern-005`, choice `drain`, with `world_outcome=absent`. The level is 8, not 6 yet. The read-only [handoff report](../../hosts/cistern/cmd/cistern/handoff.go) should say `ready_cached_proposal`, `next_moment: 5` and `request_id: "cistern-005"`. It binds a run and scripture to the journal prefix and the saved attempt digest. It doesn't reserve the next turn. `-trusted-operator` attests access to the files; it does not authenticate the caller or grant a resident permission.

### Receiver: verify a copy before advancing it

To play both roles in one shell, keep the variables above and run this block. For a real handoff, the sender stops writing and gives the authorized receiver the whole closed `send` directory (including `aion.json`, `world.jsonl` and `attempts/`), the report and the source revision. Use the same version of the tool. In a separate shell, build the same revision and define `Invoke-Cistern` as above, set `$receive` to the copied directory, load the sender's one-line report into `$receipt`, then start at `$receiveArgs` below. If the report is missing, different, or not ready, do not advance the copy. Confirm the revision and ask for a new copy of the closed run and its matching report. Before sharing a different trial, review the actual bytes and the recipient's access: an attempt file can contain the full authorized Percept, host request, answer and proposed action. The report is not a redacted export of those files.

~~~powershell
$receive = Join-Path $work 'receive'
if (Test-Path -LiteralPath $receive) { throw 'The receiving copy requires a fresh directory' }
Copy-Item -LiteralPath $send -Destination $receive -Recurse -ErrorAction Stop
$receiveArgs = @('-aion', "$receive/aion.json", '-journal', "$receive/world.jsonl", '-attempts', "$receive/attempts")
$copied = Invoke-Cistern observe @receiveArgs -handoff -trusted-operator
if ($copied -isnot [string] -or $receipt -isnot [string] -or $copied -cne $receipt) {
    throw 'The copied handoff does not match the sender report'
}
$handoff = $copied | ConvertFrom-Json
if ($handoff.status -cne 'ready_cached_proposal' -or $handoff.next_moment -ne 5 -or
    $handoff.request_id -cne 'cistern-005') { throw 'The last proposal is not ready for handoff' }

Invoke-Cistern continue @receiveArgs -provider scripted
Invoke-Cistern verify -aion "$receive/aion.json" -journal "$receive/world.jsonl"
Invoke-Cistern why -aion "$receive/aion.json" -journal "$receive/world.jsonl" -event prayer-cistern-004
~~~

- The receiver first sees `queue_ack ... state=pending ... outcome=absent`. That is not a world result. The runner then drains the queue, advances the world, and reads the exact linked result from history: `world_outcome moment=5 choice=drain type=granted`, `Level:6`, then `provider_calls=0`.
- A fresh `verify` prints `verified deeds=13`, `Level:6` and `provider_route=disabled`. The six actions account for six cause/outcome pairs plus the initial checkpoint. `verify` checks for a complete, valid authored run; for the target, check the reported level itself.
- `why` answers a different question: at moment 4 the kernel denied the proposed `overfill`. Expect `reason_class: "invariant-violation"`, `law_id: "law.cistern.overfill"` and `state_unchanged: true`. This is what the journal records, not an explanation from the keeper.

Give an absent teammate the **question, source revision, sender report, verified result, and next action**. For this trial: “Moments 0–4 committed; the handoff copy contained 5's unsubmitted `drain`. I advanced only the copy. It verified complete at level 6, with no fresh provider call. Keep the original prefix if someone else wants to try the handoff.”

### What gets sent to a model?

People author the [experiment rules and scripted order](../../worldpack/cistern/world.go), the [instruction and action menu](../../hosts/cistern/resident.go), and when to continue. In this run the [scripted oracle](../../hosts/cistern/provider.go) ignores its input and returns the next fixed label. For a real provider, the adapter sends a system instruction to return one offered ID and one JSON message: the host instruction, one [authorized Percept](../../proto/spec/view.go) (including its observation and delivery, identity, time, capability and source metadata), and four IDs with descriptions. It does not send the full journal, the raw action envelopes, or the host's authority to submit. The host maps the returned label to an action and the kernel decides whether to grant it. The [petition renderer](../../nous/resident/validation.go) and [`Attempt.PreparedPetition`](../../nous/resident/prepared_petition.go) show the exact input boundary; the latter reads frozen input only while prepared, without a provider call. It is a Go method, not a Cistern command.

The standalone Cistern runner can connect to a caller-managed **OpenAI-compatible Chat Completions** service for fresh choices in `prepare`, `continue` or `control`. It does not start a service, supply a model or pick a default endpoint. This is not [`origin-world connect`](../../cmd/origin-world/entry/commands.go), which does not connect to a model.

| Cistern flag | Supply |
| --- | --- |
| `-provider openai` | Opt into the real-provider adapter instead of `scripted`. |
| `-endpoint` | The full Chat Completions URL of the service you choose. |
| `-model` | A model ID supported by that endpoint. |
| `-key-env` | The **name** of an environment variable with a nonempty key. Don't put the key in the command, journal, or handoff note. |

The [transport](../../nous/oracle/openai-protocol.go) sends the two messages, model ID and token limit to that endpoint and uses the key in the HTTP authorization header. The service can see or retain the messages and charge for use; the runner sets no spending cap. The offline steps above make no such request. Replaying a journal proves recorded history, not that a provider received or used an observation, learned from it, or originated the experiment. Even a valid real-model label would not prove autonomous task selection, scheduling or collaboration.

#### Optional: let your own non-model tool make the choice

Use Python 3 to try the real compatibility transport without a model or an external service. The program below listens only on `127.0.0.1` on a free port, reads the cistern observation and replies with a label using a rule you can change. It builds from the source root, uses two fresh synthetic trials, and supplies a made-up key only to the Cistern child processes. No existing credentials or trial files are read. If your Python command is `python3`, substitute it on the last line of the pipeline.

<details>
<summary>Run the two loopback requests</summary>

~~~powershell
$probeWork = Join-Path ([IO.Path]::GetTempPath()) ('origin-cistern-loopback-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $probeWork
$probeName = if ($IsWindows) { 'cistern.exe' } else { 'cistern' }
$probeBin = Join-Path $probeWork $probeName
go -C hosts/cistern build -mod=readonly -p=1 -o "$probeBin" ./cmd/cistern
if ($LASTEXITCODE -ne 0) { throw 'cistern build failed' }

@'
import json
import os
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread

class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        case = self.path.split("/")[1]
        if case not in {"valid", "invalid"} or self.path != f"/{case}/v1/chat/completions":
            self.send_error(404)
            return
        size = int(self.headers.get("Content-Length", "0"))
        if not 0 < size <= 65536 or self.headers.get("Authorization") != "Bearer fixture-only":
            self.send_error(400)
            return
        request = json.loads(self.rfile.read(size))
        roles = [message["role"] for message in request["messages"]]
        if request["model"] != "fixture" or roles != ["system", "user"]:
            self.send_error(400)
            return
        prompt = json.loads(request["messages"][1]["content"])
        state = prompt["percept"]["observation"]
        offered = [choice["id"] for choice in prompt["choices"]]
        label = "fill" if state["level"] < state["target"] else "wait"
        if label not in offered:
            self.send_error(400)
            return
        if case == "invalid":
            label = "not-offered"
        print(f"{case}: roles={roles} level={state['level']} target={state['target']} "
              f"offered={offered} reply={label}", flush=True)
        message = {"role": "assistant", "content": label}
        data = json.dumps({"choices": [{"index": 0, "message": message, "finish_reason": "stop"}]}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_):
        pass

binary, work = sys.argv[1], Path(sys.argv[2])
env = {"CISTERN_FIXTURE_KEY": "fixture-only"}
if os.name == "nt":
    env["SystemRoot"] = os.environ["SystemRoot"]

with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server:
    Thread(target=server.serve_forever, daemon=True).start()
    try:
        for case, code, phase in [("valid", 0, "proposed"), ("invalid", 1, "stopped")]:
            trial = work / case
            journal = trial / "world.jsonl"
            attempts = trial / "attempts"
            subprocess.run([binary, "author", "-out", trial], env=env, timeout=15,
                           capture_output=True, check=True)
            endpoint = f"http://127.0.0.1:{server.server_port}/{case}/v1/chat/completions"
            result = subprocess.run(
                [binary, "prepare", "-aion", trial / "aion.json", "-journal", journal,
                 "-attempts", attempts, "-provider", "openai", "-endpoint", endpoint,
                 "-model", "fixture", "-key-env", "CISTERN_FIXTURE_KEY", "-timeout", "5s"],
                env=env, timeout=15, capture_output=True, text=True,
            )
            if (result.returncode != code
                    or ("proposal_saved" in result.stdout) != (case == "valid")
                    or (case == "invalid" and "not an offered choice" not in result.stderr)):
                raise RuntimeError(f"{case}: exit={result.returncode}\n{result.stdout}{result.stderr}")
            latest = json.loads((attempts / "cistern-000.jsonl").read_bytes().splitlines()[-1])
            records = len(journal.read_bytes().splitlines())
            if latest["phase"] != phase or records != 1:
                raise RuntimeError(f"{case}: phase={latest['phase']} world_records={records}")
            print(f"{case}: exit={code} phase={phase} world_records={records}")
    finally:
        server.shutdown()
'@ | python -I -B - "$probeBin" "$probeWork"
if ($LASTEXITCODE -ne 0) { throw 'loopback fixture failed' }
~~~

</details>

Both requests show `roles=['system', 'user']`, `level=4`, `target=6` and the same offered IDs: `fill`, `drain`, `wait`, `overfill`. Both replies are HTTP 200, but the adapter handles them differently:

| Program replies | Cistern records |
| --- | --- |
| `fill`, chosen because level is below target | `exit=0 phase=proposed world_records=1` |
| `not-offered`, injected in the second trial | `exit=1 phase=stopped world_records=1` |

The only world record is the initial checkpoint in both trials. You're testing whether a tool can read the real request, return an offered choice, and be stopped if it steps outside the menu. No choice is submitted or executed, and the endpoint never runs a model.

### Replace, stop, or investigate

- **Replace the decision source:** choose `-provider scripted` or a different caller-configured OpenAI-compatible endpoint and model on the next command that needs a new decision. It cannot replace a saved proposal; in the receiver's final `continue`, there is nothing left to ask. To compare decision sources from the start, repeat `author` and `prepare` in a new trial, not on the old files. For a different problem, start from [Cistern's `RequestFor`](../../hosts/cistern/resident.go) and the [public Go adapter](../../nous/resident/attempt.go): the host calls `resident.New` with a durable `Checkpoint`, then `Propose`; it decides whether to call `Submit` and owns world advancement. Use `Restore` only with the latest acknowledged record, not a hand-edited or rolled-back copy. See [Extend ORIGIN](../extend/README.md).
- **Withdraw before submission:** leave a saved proposal unsubmitted and don't run `continue` on it. In your own Go host, stop admitting new work, cancel outstanding contexts, and withhold `Submit` or further advancement as applicable. Cistern has no command to rewrite a cached proposal or retract a queued or committed action. Cancellation can't recall data already sent to a service or reverse a recorded deed. Tell the recipient if a previously shared copy should no longer be advanced; the report is not remote revocation.
- **Wrong label, timeout, crash or mismatch:** check the nonzero exit, then keep the stopped files and inspect them with `observe -handoff` once no writers are active. The provider deadline `-timeout` defaults to `60s` for the invocation. An invalid answer can stop without submission; a timeout or checkpoint failure need not tell you whether a request already crossed a boundary. A restored `provider-started`, `submission-started`, or `submitted` record is unknown to the adapter. Neither `no_cached_proposal` nor missing files prove nothing happened. Don't retry such an attempt, mint a new ID to bypass the refusal, or repair a torn journal by editing it. If history is available, the Go check is [`resident.OutcomeFor`](../../nous/resident/outcome.go) against verified history and the exact saved Prayer. If there is no conclusive match, record the uncertainty. The Cistern runner does not reconcile an unknown outcome automatically. See [Replay and evidence](../replay/README.md).

Use a native runner that matches the ledger version. This distribution does not replay legacy Ignite v1 ledgers. See the [ledger compatibility notes](../../cmd/origin-replay/COMPATIBILITY.md).

## Oh

**Have a file, not a ledger?** [Send one text file](../../cmd/oh/README.md#send-one-text-file) with a trusted Oh executable and Python 3.8 or later. Choose an authorized, nonblank UTF-8 file up to 2 MiB. After a successful exit, send only the directory named by `bundle`. Pass `taskId`, `bytes` and `sha256` separately through a trusted channel. The recipient can [verify and extract it](#receive-and-verify-in-one-command) without Python. Packing does not send anything or authenticate the sender.

**Already working with a ledger?** [Find a note attached to a received page](#read-a-note-on-the-received-page) or [transfer one text kept in that ledger](#hand-over-one-kept-text). A one-file package does not carry page notes.

In these command patterns, `oh` means the executable, not PowerShell's default Windows `oh` alias for `Out-Host`, which takes precedence over executables on `PATH`; set `$oh` to the trusted full path to `oh.exe` and invoke it with `& $oh`, or use `.\oh.exe` from its trusted directory.

### Read a note on the received page

A bundle preview and the page in the copied ledger are two views of the same task. Check their correspondence before looking for a note next to the original text.

Use trusted **Oh English edition 1** from the same version as the sender; see the [Oh guide](../../cmd/oh/README.md) for materials ledgers. Keep older localized ledgers and bundles in their original environment and read them with the matching tool. Renaming an old ledger member does not make it an English-edition ledger or transfer its authorization. This example is for a bundle of a **standalone ordinary materials ledger**. Identify the trusted bundle directory that **directly contains `this-ledger`** and the intended task ID. Use that directory, not its parent, the source ledger, or a directory found by searching. The same ID or fingerprint in another ledger does not make it the same ledger. If you may read the whole bundle summary but do not know the task ID, `oh read-bundle <absolute-bundle-root> summary` lists candidates in `tasks`; identify the intended task rather than taking the first result.

In PowerShell 7, paste this block if you're authorized to inspect the received bundle. Use explicit local paths without links. Supply the original SHA-256 if it came with the handoff; otherwise leave that prompt blank. In either case, the task and original fingerprint from the explicitly chosen bundle must match the page read from its `this-ledger`. That check establishes correspondence between the two views, not the sender's identity or the author of a note. **If your authorization does not cover the entire task page in this copy, stop at the bundle view.** The page-note read names `this-ledger` explicitly and does not fall back to a default ledger.

~~~powershell
& {
    $ErrorActionPreference = 'Stop'
    $ohExe = Read-Host 'Trusted same-version Oh executable (absolute path)'
    $bundle = Read-Host 'Trusted bundle root containing this-ledger (absolute path)'
    $taskId = Read-Host 'Task ID from the handoff'
    $handedSha = (Read-Host 'Original SHA-256 from the handoff (optional)').Trim().ToLowerInvariant()
    if (![IO.Path]::IsPathFullyQualified($ohExe) -or !(Test-Path -LiteralPath $ohExe -PathType Leaf) -or
        ![IO.Path]::IsPathFullyQualified($bundle) -or [string]::IsNullOrWhiteSpace($taskId) -or
        ($handedSha -and $handedSha -cnotmatch '^[0-9a-f]{64}$')) { throw 'Choose explicit paths and a task ID. If supplied, SHA-256 must have 64 hex digits.' }
    $ledger = Join-Path $bundle 'this-ledger'
    if (!(Test-Path -LiteralPath $ledger -PathType Container)) { throw 'Select the bundle root directly containing this-ledger.' }

    function Read-OhJson {
        $json = & $ohExe @args
        if ($LASTEXITCODE -ne 0) { throw "Oh exited $LASTEXITCODE" }
        $json | ConvertFrom-Json -ErrorAction Stop
    }

    $preview = Read-OhJson read-bundle $bundle handoff "--id=$taskId"
    $originalSha = $preview.task.question.material
    if (@($preview).Count -ne 1 -or $preview.task.task -cne $taskId -or !$preview.questionRef -or
        $originalSha -isnot [string] -or $originalSha -cnotmatch '^[0-9a-f]{64}$') {
        throw 'Cannot identify one packaged task and original.'
    }
    if ($handedSha -and $handedSha -cne $originalSha) {
        throw 'The bundled original does not match the supplied SHA-256.'
    }
    $preview | ConvertTo-Json -Depth 12
    if ((Read-Host 'Already authorized to read the entire page in this copy? Type yes to continue') -cne 'yes') { return }

    $notesRaw = & $ohExe --ledger $ledger --material resident handoff "--id=$taskId" --page-notes
    if ($LASTEXITCODE -ne 0) { throw "Oh exited $LASTEXITCODE" }
    $notes = $notesRaw | ConvertFrom-Json -ErrorAction Stop
    if (@($notes).Count -ne 1 -or $notes.id -cne $taskId -or $notes.originalSha256 -cne $originalSha -or
        $notes.questionRef -cne $preview.questionRef -or !$notes.pageAnchor) {
        throw 'The page does not match the task in this copy.'
    }
    $notesRaw # Show the verified JSON as returned, without converting date-shaped text.
}
~~~

- [`read-bundle … handoff`](../../cmd/oh/resident_read_bundle.go) is the packaged handoff view. It can show the task, original and other handoff details, but not `pageNotes`; it does not accept `--page-notes`. No note in this view does **not** mean no note traveled.
- [`resident handoff --page-notes`](../../cmd/oh/resident_page_note.go) reads the authorized original page's exact quoted text and notes, without submissions, verifier output, attachments or locally kept material. Without the flag, a normal `resident handoff --id` opens the full handoff and can include `pageNotes`. To pin a subsequent notes query, use `--page-notes=<pageAnchor>` from the **same copied ledger and page**; an anchor from the sender's original ledger is not valid in the copy. If the view warns that some notes could not be verified, an empty result is not proof of absence.

For a known carried note, expect it only in the direct page read. Locally kept text isn't part of this bundle handoff. In a copied ledger, a lookup using the source ledger's kept-text `ref` can be refused even though the source still returns it. This is not evidence about any other attachments. A page note is not a submission, a verdict, or a receipt proving someone read it. If the page check fails or reports incomplete verification, keep the copy unchanged and ask the sender for the intended task, same-version bundle, or missing context rather than trying other ledgers.

#### If you may read the whole materials ledger

If separately authorized to read the **entire standalone ordinary materials ledger** in this copy, and you don't know which page to read, this optional index shows task IDs, questions, original quotes and reading commands, not note bodies. You don't need this index to read a known, authorized page.

~~~powershell
& {
    $ErrorActionPreference = 'Stop'
    $ohExe = Read-Host 'Trusted same-version Oh executable (absolute path)'
    $bundle = Read-Host 'Trusted bundle root containing this-ledger (absolute path)'
    if (![IO.Path]::IsPathFullyQualified($ohExe) -or !(Test-Path -LiteralPath $ohExe -PathType Leaf) -or
        ![IO.Path]::IsPathFullyQualified($bundle)) { throw 'Choose explicit absolute paths.' }
    $ledger = Join-Path $bundle 'this-ledger'
    if (!(Test-Path -LiteralPath $ledger -PathType Container)) { throw 'Select the bundle root directly containing this-ledger.' }
    & $ohExe --ledger $ledger --material resident notes
    if ($LASTEXITCODE -ne 0) { throw "Oh exited $LASTEXITCODE" }
}
~~~

Choose the intended task yourself rather than taking the first result. Use `pageNotesCommand` as a hint for that ledger and page anchor, not as a script to evaluate or reuse against another ledger.

### Hand over one kept text

The sender recipe below packages one authorized kept text as the original of a new task. It does not copy the source ledger, its other kept texts, or its page notes.

#### Receive and verify in one command

Use a trusted Oh executable that matches the sender's version and supports `read-bundle extract`. Use a standalone ordinary materials bundle whose root directly contains `this-ledger`. The verified bundle must have exactly one task, with the original you expect. Get the expected new task ID, positive byte count, and 64-digit hexadecimal SHA-256 separately from the sender through a trusted channel. Don't use the bundle being checked as the source of your expected values.

Replace the placeholders with your paths and the sender's metadata. Quote paths with spaces. Use absolute local paths without links. The output must be a new file outside the bundle, in an existing parent directory on a local filesystem that supports hard links.

~~~text
oh read-bundle <absolute-bundle> extract --id <task-id> --sha256 <expected-sha256> --bytes <count> --out <new-absolute-file>
~~~

Use the file only after exit **0**. Oh writes nothing to stdout; exit 0 means it verified the original against all three expected values and wrote it to the new file.

A wrong ID, byte count, or digest, an extra task, or a corrupt bundle is refused without creating the output. An existing output path is refused without changing the file. On refusal or interruption, do not use the file even if it is present: an interruption can happen after Oh writes the complete file but before it exits successfully. After correcting the input or resolving the interruption, retry with a new output path.

Older Oh executables do not support this command. If it's unrecognized, use a matching build that supports it; don't rename old bundle files. Extraction does not require PowerShell 7.5.

The command exports only the original. It does not establish that the bundle has no other artifacts. Matching bytes do not authenticate the sender, prove the old record's history, or grant permission to read other records.

#### Prepare the one-text bundle

Use the exact source task ID and the kept item's `ref`. Do not search or copy the source ledger. The `ref` identifies the source record, not a hash of the text. Verify the returned `bytes` and `bodySha256` before using those bytes as the original of the only task in a fresh standalone ordinary materials ledger.

The sender script needs PowerShell **7.5 or later** and a trusted same-version Oh executable. `ConvertFrom-Json -DateKind String` keeps a date-shaped body as text; the script encodes that text as UTF-8 without adding a BOM or newline. These ordinary materials commands do not need a Git repository or Git on `PATH` when using a prebuilt executable. That does not apply to building Oh or to Git workflows.

<details>
<summary>Sender: verify the text, make a one-task package</summary>

~~~powershell
& {
    $ErrorActionPreference = 'Stop'
    $ohExe = Read-Host 'Trusted same-version Oh executable (absolute path)'
    $source = Read-Host 'Authorized source materials ledger (absolute path)'
    $oldId = Read-Host 'Exact source task ID'
    $keepRef = Read-Host 'Exact authorized kept-text ref'
    $work = Read-Host 'New preparation directory (absolute path; parent exists)'
    $taskId = Read-Host 'Task ID in the new ledger'
    $question = Read-Host 'Shareable question for the new task (not the text)'
    if (@($ohExe, $source, $work).Where({ ![IO.Path]::IsPathFullyQualified($_) }).Count -or
        $keepRef -cnotmatch '^[0-9a-f]{64}$' -or
        @($oldId, $taskId, $question).Where({ [string]::IsNullOrWhiteSpace($_) }).Count) {
        throw 'Use absolute paths, exact task IDs, a full ref, and a shareable question.'
    }
    $source = [IO.Path]::TrimEndingDirectorySeparator([IO.Path]::GetFullPath($source))
    $work = [IO.Path]::GetFullPath($work)
    if (!(Test-Path -LiteralPath $ohExe -PathType Leaf) -or !(Test-Path -LiteralPath $source -PathType Container) -or
        (Test-Path -LiteralPath $work) -or !(Test-Path -LiteralPath (Split-Path -LiteralPath $work) -PathType Container) -or
        $work.StartsWith(($source.TrimEnd([IO.Path]::DirectorySeparatorChar) + [IO.Path]::DirectorySeparatorChar), [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Choose an existing program and source, and a new directory outside the source ledger.'
    }

    function Invoke-OhJson {
        $json = & $ohExe @args
        if ($LASTEXITCODE -ne 0) { throw "Oh exited $LASTEXITCODE" }
        $json | ConvertFrom-Json -DateKind String -ErrorAction Stop
    }

    $receipt = Invoke-OhJson --ledger $source --material resident original --ref $keepRef "--id=$oldId"
    if ($receipt.ref -cne $keepRef -or $receipt.body -isnot [string]) { throw 'Kept text did not match the request.' }
    $bytes = [Text.UTF8Encoding]::new($false, $true).GetBytes($receipt.body)
    $sha = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($bytes)).ToLowerInvariant()
    if ($bytes.Length -ne $receipt.bytes -or $sha -cne $receipt.bodySha256) {
        throw 'Text bytes do not match the source receipt.'
    }

    $null = New-Item -ItemType Directory -Path $work
    $material = Join-Path $work 'original.bin'
    [IO.File]::WriteAllBytes($material, $bytes)
    $ledger = Join-Path $work 'materials'
    $task = Invoke-OhJson --ledger $ledger --material resident question "--id=$taskId" "--words=$question" --original $material
    if ($task.task.task -cne $taskId -or $task.task.question.material -cne $sha) {
        throw 'The new task did not bind the same bytes.'
    }

    $out = Join-Path $work 'export'
    $receipt = Invoke-OhJson --ledger $ledger --material replay --carry $out
    if (!$receipt.readCommand) { throw 'No export receipt.' }
    $roots = @(Get-ChildItem -LiteralPath $out -Directory | Where-Object {
        !($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -and
        (Test-Path -LiteralPath (Join-Path $_.FullName 'this-ledger') -PathType Container)
    })
    if ($roots.Count -ne 1) { throw 'Expected one bundle root containing this-ledger.' }
    $bundle = $roots[0].FullName
    $tasks = (Invoke-OhJson read-bundle $bundle summary).tasks
    if ($tasks.Count -ne 1 -or $tasks[0].id -cne $taskId -or
        $tasks[0].originalRef -cne $sha -or $tasks[0].originalBytes -ne $bytes.Length) {
        throw 'The bundle does not contain exactly the expected original.'
    }
    [pscustomobject]@{ bundle=$bundle; taskId=$taskId; bytes=$bytes.Length; sha256=$sha } | ConvertTo-Json
}
~~~

</details>

Share only the bundle directory that **directly contains `this-ledger`**. Send the reported task ID, byte count, and SHA-256 separately via a trusted channel. Do not share the source ledger, preparation directory, temporary file, or printed body. If preparation fails, keep the source unchanged, confirm the exact task and `ref`, and use a fresh preparation directory to retry.

<details>
<summary>How the separate summary and extraction checks differ</summary>

With the separate materials commands, the receiver first compared the task ID, `originalBytes`, and `originalRef` in a task-filtered bundle summary with the values from the sender. The receiver then used `resident extract --kind=original` on the bundle's explicitly named `this-ledger`, to a fresh file outside the bundle on a local filesystem supporting hard links. The final check was the actual file's byte count and SHA-256; an extracted file that failed that comparison was not usable.

That sequence checked the selected item, not whether the bundle contained other tasks. It is not the same check as `read-bundle extract`, and a matching summary alone does not verify a written file. Use the single command above for a one-text handoff.

</details>
