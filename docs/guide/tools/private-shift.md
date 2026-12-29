# Hand off a private Bellquay shift

Run two local decisions in order while giving each responder only their own question and receipt channel.

Use this for a fresh Bellquay shift with two designated responders. It does not reopen the public Bellquay preview, start a server, or distribute the host journal. A pass is a sealed decision even when it leaves the native world journal unchanged.

## Prepare access before the first question

Use matching trusted `origin-world` executables on Windows or Linux. Each participant should set their own `$bin` to the absolute path to their executable, as in [First run](../start/first-run.md). The examples below use PowerShell; no one needs a common `PATH`.

The operator prepares these existing, empty, private local directories:

- A new host root accessible to the operator only.
- Two disjoint drop directories, each with the final path component `public`. Each is accessible only to the operator and its designated responder. Here `public` means responder-facing, not published. Neither drop may be inside the other or inside the host root.

Each responder picks a nonexistent stub filename in an existing private directory outside the host root and both drops. Do not send the host root, a review report, another player's paths or a prior question to a responder. Verify that the existing file exchange works in both directions and enforces that isolation. These commands do not set access controls or isolate users sharing an account. On Linux the local publisher creates owner-only files; sharing a directory with another account does not by itself make the exchange work.

## Operator: issue exactly one opening

```powershell
$shiftRoot = Read-Host 'Absolute path to the empty private host root'
$firstDrop = Read-Host 'Absolute path to the first responder drop ending in public'
$secondDrop = Read-Host 'Absolute path to the second responder drop ending in public'
& $bin decide-seat --private-shift start --world bellquay --root $shiftRoot --first-drop $firstDrop --second-drop $secondDrop
```

Expect `waiting`. The first drop is Mira's invitation. Close the terminal if you need to: the next invocation loads the existing shift.

```powershell
& $bin decide-seat --private-shift step --root $shiftRoot
```

Run this after the first responder replies. `waiting` with `sealed: 1` means the first choice was a pass and Ren's question is now in the second drop. Run the same step after Ren replies. A fulfilment attempt, granted **or denied**, spends the deadline; if Mira attempted fulfilment, expect `complete` with one sealed decision and no second invitation. Two passes also complete the shift, with no native action. A later step can verify a completed chain without starting another turn.

## Responder: give one answer and check it with the same stub

Only when your own invitation is available, use your assigned drop and private stub:

```powershell
$myDrop = Read-Host 'Absolute path to your assigned drop ending in public'
$myStub = Read-Host 'Absolute path for your new private stub file'
& $bin decide --reply-to $myDrop --stub $myStub
```

Read the question, then enter one listed choice as one JSON line, for example `{"choice":"pass"}` or `{"choice":"fulfil"}`. A pass takes no world action. `awaiting_receipt` does not mean the answer was sealed. After the operator steps, run the exact same command with your original stub. It checks without asking again. `private_decision_sealed` confirms your decision was sealed, not that an action succeeded or that another person received a message.

## If a receipt is missing

| Result | What to do |
| --- | --- |
| `waiting` | Wait for the original reply. A host step without a reply does not send another invitation. |
| `reply_incomplete` | Let publication finish if it is in progress. If it stays incomplete, retain the original files; do not fabricate the verification request. |
| `held_no_reissue` or interruption | Keep the locations and files intact. A changed generation, stale pin or missing count does not authorize starting over. |
| `receipt_unconfirmed: true`, `unknown` or no stub result | Preserve the same stub and handoffs. None of these proves the answer failed; do not resubmit. |

The host needs the entire root, including `native` and neighboring control files, plus both original drops. This protects local handoffs under a trusted operator, not against malicious access to that storage or rollback of everything the operator retained. The arrival of the second invitation reveals that the first turn passed, but does not carry the first responder's answer record, report or private paths.

## Embed the decision without the file-drop CLI

In Go, `worldpack/bellquay` offers two distinct save APIs. `Prepare`, `Open` and `ActAndObserve` operate on a public journal; use `Open`'s `Head` with the observed offer. A stale head returns `ErrStaleHead` rather than silently resubmitting. This is not the private shift.

For two private local choices, `StartPair(ctx, dir, "mira", "ren")` opens the separate pair save. Retain its opening pin outside the save; pass that pin and `"mira"` to `ChoosePair`. The `KeeperDecider` receives only that keeper's `KeeperFrame`. On a pass, preserve the returned pin, use it with `"ren"` in the next `ChoosePair`, then check the final pin with `VerifyPair`. An operator, not the responder, owns those pins and handles custody. For one chooser there is a separate `StartKeeper`, `ChooseKeeper` and `VerifyKeeper` route. The Go APIs do not supply your access controls.
