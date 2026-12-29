# Move a call-budgeted resident installation

Choose the guarded path **before the first provider call**, including any
call made during device setup. An existing `RunPlanned` or direct
supervision installation has no implicit budget. You cannot enroll it
after the fact to reconstruct earlier calls or their outcomes.
The budget counts synchronous provider entries, not money or tokens.

For the supplied static METRON world, the [guarded composer](../../tools/resident-composition/README.md#move-or-resume-a-budgeted-metron-installation)
provides `guard init`, `guard check`, and `guard advance` without writing
an adapter. If you receive just the libraries, use a [current resident
source handoff](../../cmd/origin-handoff/README.md#move-a-budgeted-resident)
and obtain the composer separately; the source archive does not include it.
The rest of this page is for Go operators using the package directly.

## Enroll a new world

1. Bind a new world with `supervision.BindOperator` and its compiled
   configuration. Use a fixed roster with synchronous providers and no
   operating services or work grants. Create the world through supervision,
   record its initial cut, and close the initial session.
2. Create the budget in a **new, absent** local directory outside the world:
   `callbudget.Create(budgetPath, binding, config, limit)`.
3. On that enrollment handle, call
   `ledger.CapturePosition(ctx, binding, world, initialCut)` and save the
   resulting **P0** independently of both stores before starting work.
   If you reopen the handle before saving P0, you can supply the same
   compiled configuration as the last argument, but only if you still have
   the writer's known initial cut. This does not recreate missing handoff
   evidence.

## On the receiving machine

1. Copy the world and budget directories without an active writer. Get the
   latest `Position` from the independent record, not from those copies.
   Open the copied budget with `callbudget.Open(budgetPath, retainedPosition.Pin)`
   and rebuild the same compiled operator binding. A `Pin` identifies a
   ledger, not its progress.
2. Before setting up anything that could contact a provider, call
   `ledger.VerifyHandoff(ctx, binding, world, retainedPosition, receipts...)`.
   Include any independent `WorkReceipt` values you have, especially
   observations newer than the retained position.
3. Supply a ready synchronous provider for each configured resident, keyed
   by its `SelfID`. Call
   `ledger.AdvanceFrom(ctx, binding, world, retainedPosition, providers, receipts...)`.
   It checks the roster before preparing a phase. If provider preflight
   reports a missing or nil device, fix its placement and keep the same
   position; no phase was prepared and no call was charged. An installation
   that has completed its configured phases needs no providers.
4. After a successful phase, retain the returned next position separately.
   If a charged call has no verified local result, stop. Keep the charge
   and any provider observations; neither a missing receipt nor a provider
   return authorizes sending it again.

For example, retain **P1** after the first successful phase. The old world and
budget with P1 refuse; the new pair with old P0 also refuses. An old pair
with its matching P0 may still pass if nothing newer survives. A newer work
receipt can contradict that old pair but cannot produce P1. If a successor
position was not retained, do not create it from restored stores or from a
receipt to get past a refusal. See [handoff evidence](HANDOFF.md) for what
to carry and how to read a receipt. The guard is not an exactly-once delivery
guarantee and does not control provider-internal retries.

## Earlier interfaces

`AdvanceNext` and bare-ticket `Reconcile` are kept for existing consumers of
the original same-ledger guard. They do not check an independently retained
position or match work across divergent histories and are **not** the handoff
procedure. This package does not convert historical `calls.jsonl`, capture
bundles, work-grant receipts, or native service installations.