# A private Bellquay shift with two local responders

Kai and Y can answer from their own approved locations, even if the host
exits between decisions. A pass may leave the world journal exactly as it
was. The next invitation follows the **sealed decision**, not the journal
head. The host retains the pins and routes the question. Neither responder
needs the host save, the other responder's files or a report.

This is a fresh native shift, not a continuation of a public Bellquay
preview. It does not start a server or add private data to a public history.

Each person needs a matching, trusted `origin-world` executable. Use
[the source build](../README.md#first-five-minutes-make-a-history-and-check-it)
or an existing copy. In each PowerShell session below, set `$bin` to
**your own** executable's absolute path. The commands do not need it
on `PATH`.

## Agree on the locations once

Use only existing, private, local paths on Windows or Linux. Provision and
check access **before** starting. The host needs a new empty private root
and two separate, empty, already authorized reply directories, each named
`public`. Here `public` means the responder-facing part of one local handoff,
not a web page or a folder shared by everyone. Each directory is for the
operator and just its designated responder. Keep all three locations
disjoint. Each responder also needs a private directory outside either
handoff and outside the host root, with a new, nonexistent stub filename.

Do not proceed if you cannot enforce this separation. A name, role, path or
receipt is not a credential. These commands neither change permissions nor
isolate users of the same account. The existing local publisher creates
owner-only files on Linux; separate Unix accounts cannot assume access
through a shared directory. Use only an environment where the original
handoff already works in both directions and is appropriately isolated.

### Operator

The paths below are examples in PowerShell. Substitute your agreed absolute
paths once. The first location receives Mira's question. The second receives
Ren's question only if the first decision is a sealed pass.

```powershell
& $bin decide-seat --private-shift start --world bellquay --root D:\ShiftHost\One --first-drop D:\KaiDrop\public --second-drop D:\YDrop\public
function Receive-ShiftReply {
    & $bin decide-seat --private-shift step --root D:\ShiftHost\One
}
```

Expect `waiting`. Do not repeat `start`. Keep the step command as a private
local shortcut. Each invocation is a new process; no server stays up.
Run `Receive-ShiftReply` after Kai answers. If it returns `waiting` with
`sealed: 1`, Y's own question is now available. Run it after Y answers too.
If the first decision spent the deadline, expect `complete` with one sealed
choice and **no** second invitation. A denial spends the deadline too.

### Kai and Y, separately

Each responder keeps only their own command in their own environment.
For example, Kai uses:

```powershell
function Invoke-MyShift {
    & $bin decide --reply-to D:\KaiDrop\public --stub D:\KaiChecks\one.json
}
Invoke-MyShift
```

Y's separate shortcut uses Y's own two locations instead:

```powershell
function Invoke-MyShift {
    & $bin decide --reply-to D:\YDrop\public --stub D:\YChecks\one.json
}
Invoke-MyShift
```

Use the shortcut when your own invitation is present. Read your question
and type **one** listed choice as a single line, e.g. `{"choice":"pass"}`
or `{"choice":"fulfil"}`. A pass takes no action. A fulfilment attempt
can be granted or denied. In this shift, if Kai passes, Y can try to fulfil
the obligation or can also pass. There is no need to report the choice to
anyone or to copy the invitation identifier.

`awaiting_receipt` is not confirmation. After the host has stepped, the
same shortcut with the **original** stub checks without asking again.
`private_decision_sealed` confirms only that private decision, not an
outcome or a public step. Do not submit a second time, use a replacement
stub, forward a prior question or manually copy a reply.

## Reading uncertain outcomes

- `waiting`: the original invitation is still outstanding; a host step
  without a reply does not issue another copy.
- `reply_incomplete`: a reply is visible but its original verification
  request is missing. Allow an in-progress publication to finish. If it
  stays incomplete, retain everything; never fabricate the request.
- `held_no_reissue` or an interrupted operation: preserve the original
  locations and files. A partial claim, changed generation or stale pin
  does not authorize another invitation. A missing count is not proof
  that no action occurred. Do not repair by deleting files or starting over.
- `complete`: the host verified the terminal native decision chain. A later
  host step verifies it again and does not open another turn.
- `receipt_unconfirmed: true`, a missing stub result or `unknown` is not
  evidence that the answer failed. Preserve the original evidence; do not
  resubmit. The flag describes this invocation, not delivery to a person.

The host root, including `native`, its sibling control files and the two
original handoffs, must stay in place. This protects against stale handoffs
under a trusted local operator, not malicious access to host storage or a
coordinated rollback of all retained state. The second invitation itself
implies that the first turn passed; the other responder's answer record,
report and private paths are never part of the question.
