# Resume prescribed transport cases together

Use `dyn.ResumeTransportBatch` when several cases need to rebuild their
live sessions from retained inputs. Each case's `TransportRequest` contains
its original opening and exactly the steps confirmed by **that case's**
durable cursor. Exclude pending steps. A case at cursor zero has no steps.

```go
// opening is your original dyn.TransportRequest, without Steps.
// saved is the exact ordered []dyn.TransportStep for the two cases so far.
// aCursor and bCursor are independently confirmed counts into saved.
a, b := opening, opening
a.Steps = saved[:aCursor]
b.Steps = saved[:bCursor]

batch := dyn.ResumeTransportBatch([]dyn.TransportRequest{a, b})
for i, resumed := range batch.Cases {
    if resumed.Err != nil {
        fmt.Printf("case %d: %v\n", i, resumed.Err)
        continue
    }
    // Keep resumed.Session for case i. Call its Step with that case's next
    // complete input, and Inventory for the resulting whole kg and display carry.
}
```

When openings or retained histories differ, pass each case's own request
and step slice. The result order always matches the input order.

Reuse requires an identical opening (dimensions, geometry, pressure, and
initial vapor, including whether vapor is enabled) and exact ordered steps
(durations and all face values). Float inputs are compared by bit pattern.
Equal displayed inventories or identical suffixes after different histories
do not identify the same state. A longer committed prefix does not advance a
shorter case. The batch settles a shared prefix once and gives each successful
case its own live session, including its exact vapor carry. Use
`batch.ReplayAttempts` to count actual replay calls to `Step`, including
refusals. Replay does not return earlier rounding evidence.

Use the same transport implementation that produced the committed steps.
Keep the original inputs or a pinned source that reproduces them exactly;
the batch API does not store them, write a cursor, or import an inventory
as a checkpoint. If a saved step fails to replay, the affected case has an
error instead of a session. Correct the source or the implementation before
resuming it rather than skipping the failed step.

After resume, persist the next input before calling `Step`, and advance that
case's durable cursor only after success. A refused step leaves that session
at its prior position. If a successful step's cursor write has an uncertain
outcome, stop using that live session, reconcile the durable record, and
resume from its confirmed prefix. Do not submit the same step again to the
live session. Other returned sessions are independent.

See [Transport sessions](TRANSPORT-SESSION.md) for complete-step inputs,
inventory limitations, and the exact carry budget.
