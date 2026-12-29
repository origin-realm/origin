# Prescribed transport across batches

Use `SettleTransport` for a single bounded, all-or-nothing request. Use
`NewTransportSession` when one run is fed in batches. The session retains
one ledger, including its exact donor-cell vapor carry. It advances only
the new steps and does not replay the prefix when another batch arrives.

## Run and resume

1. Pass the original grid, pressure geometry and optional vapor stocks to
   `NewTransportSession`, with no steps in the opening request.
2. From each batch, call `session.Step(step)` in chronological order, or
   `session.StepWithPaymentSubdivisions(step, subdivisions)` when using a
   finer payment schedule. A successful 450- or 900-second segment commits
   all of its payments and returns that segment's rounding evidence. A
   refusal commits none of that segment; earlier successful segments in the
   batch remain committed.
3. Call `session.Inventory()` to read independent copies of the latest whole
   kilograms, totals, display carry, and successful step count. The session
   does not keep old reports, save the program's step inputs, or write files.

A batch boundary is only a delivery boundary for the same complete steps.
Combining segments, changing their durations, reordering them, or recreating
pressure geometry from reported kilograms is not the same transport.

Keep the session alive across ordinary batches. For a restart without a
[portable checkpoint](#portable-checkpoints), retain the original opening,
the exact ordered source of the steps and their payment subdivisions, and a
durable count of committed steps. If the source is deterministic and still
available, keep its identity instead of storing the inputs again. Use the
same implementation and exact inputs: open a fresh session, replay the
committed prefix, then feed the new steps. Keep the source before advancing
the durable cursor, and advance the cursor only after a successful step.
Do not retry an already successful step just because saving its cursor
failed. The session does not certify or repair that record.

Do not use an inventory as a restart record. Whole kilograms are not
enough, and `VaporRemainder` is a rounded display approximation, not
additional vapor or an exact carry. Even matching whole inventories,
totals, and displayed carry can produce different later per-cell results.
For example, the regression with 24 kg of vapor in two 32 kg dry cells
conserves both totals; retaining carry gives `[13, 11]` kg after 32
segments, whereas restarting from the whole kg at every segment gives
`[24, 0]`. This is a transport-rule test, not weather data or a universal
bound on that error. An inventory cannot supply exact carry to a new session.

## Portable checkpoints

1. At a committed boundary, call `session.Checkpoint(trackID)`. Save its
   returned bytes in your own trusted storage with the corresponding position
   in your external step stream. The bytes contain the effective grid, exact
   stocks and vapor carry, and committed step count. They are transport state,
   not a full weather-model checkpoint or a record of past inputs or reports.
2. In another process, pass those bytes and the same ID to
   `ResumeTransportCheckpoint(trackID, data)`. It opens an independent
   session without the original opening or replaying past steps. From the
   saved external position, supply the next complete segments and their
   fluxes. Use `Step` or `StepWithPaymentSubdivisions` with the intended
   subdivision for each new segment; the checkpoint chooses neither.

Use a fixed `trackID` of 1 to 1024 bytes and distinct IDs for separate
trajectories or configurations. The ID checks for a wrong-track load. It
does not authenticate identity or history; older checkpoints with the same
ID can still be valid. The format is versioned, and its checksum detects
accidental damage, not tampering. Load only your own trusted bytes. The
caller decides which committed boundary to use and keeps it in sync with
external progress; the loader does not find the latest one. Do not call
`Checkpoint` concurrently with other methods on the same session.

## Reuse replay across runs

Store immutable openings and step inputs once where they match. Under the
same transport implementation, replay a committed prefix once for multiple
cases only when their original opening inputs are equal and every step
through the committed boundary matches in order and exact values. Keep a
separate durable cursor for each case. Keep that group together only while
its next steps also match. At a fork, one branch can keep the live session;
each other branch can open a fresh session and replay to that point, or
resume from a trusted checkpoint saved there. For the ordinary `Step`
schedule, `ResumeTransportBatch` can share matching replay prefixes and
return independent sessions. For subdivided schedules, replay each segment
with its original subdivision.

Sharing step data does not merge step occurrences. Use the case ID and step
number to identify each occurrence, and retain the exact input for that
position. Suppose steps 17 and 18 have byte-identical inputs, step 18
succeeds, and its cursor write has an unknown outcome. Stop advancing the
case and check the durable cursor and the input recorded at position 18, not
just whether those bytes already appear at position 17. If the record
confirms step 18, resume after it (replay through 18 if reopening). If it
confirms only step 17 and the live session is known to have applied step 18,
retry the cursor write, not the step. Otherwise, reopen, replay through 17,
and apply step 18 once. If you cannot verify the durable position or the
input at step 18, resolve that before continuing.

## Exact arithmetic budget

The one-shot request's 64-step limit is not a session lifetime limit.
A live session bounds its exact vapor carry to the denominator bit budget
implied by a maximum one-shot request: 64 steps, at most six payments per
step, and one positive, at most 63-bit, dry-stock denominator per donor per
payment. This gives 24,192 bits per donor. If a staged denominator exceeds
the budget, the session first reduces the fraction exactly. If it still
does not fit, the step fails before committing any dry stock, vapor, carry,
or step count. The session never clamps or rounds carry to keep a run
going. Long histories that fit are not rejected merely for their length.
