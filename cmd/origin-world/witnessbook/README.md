# Keep witness books from Go

Use `witnessbook` when your application knows what was visible before deciding
whether to act, and may receive the outcome later or in another process.
For example, a field service can log an operator's sensor window, record
whether to request an inspection, then reconcile the inspector's later report
against the exact request. Use one caller-chosen history for each independent
station, operator, or other stream you want to preserve. Keep your own job IDs,
authorization, and dispatch state.

This package opens the native `witness` world only. It does not drive a station,
infer an outcome from readings, simulate alternatives, or wrap other worlds.
It writes no secondary ledger: the local Origin engine applies the witness
rule, records the choice through its native local decision seat, and verifies
the result by replaying the same history you can inspect with `origin-world`.

## Record before acting

Import `github.com/origin-realm/origin/cmd/origin-world/witnessbook`.
Use a library directory you control and an explicit history name (one to 63
lowercase ASCII letters, digits, underscores, or hyphens, starting with a
letter or digit). Use the same absolute library path on reopen.
If first-time initialization reports an unconfirmed write, the empty step-zero
ledger may already exist (for example, if the context expired during read-back).
With a fresh context, reopen and verify that same location before taking any
further action.

```go
func recordDecision(ctx context.Context, root, owner string, frames [][]bool, decide func([][]bool) bool) (witnessbook.Snapshot, error) {
    book, err := witnessbook.Open(ctx, root, owner)
    if err != nil {
        return witnessbook.Snapshot{}, err
    }
    observed, err := book.Observe(ctx, frames)
    if err != nil {
        return witnessbook.Snapshot{}, err
    }
    choice := "skip"
    if decide(observed.Observation.Frames) {
        choice = "act"
    }
    return book.Choose(ctx, observed.Cursor, choice)
}
```

Your policy receives the verified window only after `Observe` returns. The
policy selects; it does not dispatch the external job. Use the
returned `Cursor`, not the numeric step or a cursor from another history.
The matrix contains 1–16 frames in oldest-first order, 1–32 channels
per frame and at most 45 Boolean points. Shape must stay fixed within a history.
Assign your own meaning to the channels before writing. This workflow uses no
recall reading and only accepts a new observation when the previous one is
closed (or the book is empty).

A successful `Choose` with `"act"` returns a pending `Ticket`, not an
outcome. Store it alongside your external job ID before dispatching. Handle
external execution and deduplication in your application, not as a side effect
of calling this package. A successful `"skip"` closes without a ticket and
must not dispatch a job.

## Return the observed outcome

When the job produces an outcome, reopen the original root and history with
`Open` and call `book.Settle(ctx, storedTicket, result)`. The witness rule
accepts `"success"`, `"failure"`, or `"unseen"` (you could not observe how
the action ended). A successful call returns the verified closed `Snapshot`
with a `Receipt`. A storage or read-back failure is not an `"unseen"` result.

`Read` obtains the current verified snapshot and can recover its pending ticket
after restart. Match that snapshot to your own dispatch record before using a
recovered ticket: it does not tell you whether anything was sent or completed
outside the book. If a different native workflow advances the head beyond the
pending choice, `Read` shows the state but does not issue a new ticket to bind
old work to the advanced head. Avoid editing or replacing an active book
directory out of band.

To check isolation with your own temporary books, use the same measured window
and choose `"act"` once in each of two new histories. Use the first ticket
with `Settle` on the second: it must return an error even though their
numeric request IDs match. Both books must still read as pending. Reopen the
first history and settle its ticket with the outcome you observed for that
request. Reuse the same ticket on the first history: it must now be rejected.
A skipped observation never has a settlement ticket.

## Handle uncertainty without repeating work

A cursor or ticket is an opaque consistency binding to the selected library
path, history name, step, and verified native digest. A ticket is not a secret,
a signature, an authorization token, or proof that an external report is true.
It does not transfer to another root, history, or fork. Use filesystem controls
and your application's own authority checks. The package does not distinguish
a byte-for-byte replacement at the same path from the original ledger.

If a mutating call returns an error matching
`errors.Is(err, witnessbook.ErrCommitUnconfirmed)`, the write may already have
landed or another writer may have advanced the history before confirmation.
Do not repeat the external action or blindly resubmit the write. With a fresh
context, read the same book; if it has moved on, use `ReadAt` for the step named
in the error. Inspect that observation, choice, or receipt and compare it
with your own dispatch record before deciding what remains to be done.
`ReadAt` also verifies the full ledger and does not issue live bindings at
historical steps. If verification fails, preserve the ledger and resolve the
native storage problem before doing anything further.
