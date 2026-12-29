# Handoff evidence and refusals

Start with the [receiving procedure](README.md). These are three distinct
pieces of evidence:

| Evidence | What it identifies |
| --- | --- |
| `Pin` | One installed budget and its limit. It is not a progress marker. |
| `Position` | The exact budget prefix and audited world cut, with the fixed resident roster captured at enrollment or checked against completed phases. Keep it independently of the two stores. |
| `WorkReceipt` | A trusted provider's terminal observation of one work ticket. It can contradict a restored pair but cannot authorize work. |

A position can be saved as JSON in an existing independent handoff record.
There is no new storage service, and no automatic way to tell which of two
consistent copies is newer without outside evidence. An earlier world, budget
and matching earlier position can all pass if no newer position or receipt
survives. Do not choose by file timestamp, regenerate a position to clear a
refusal, or treat a position as a lease over both copies. The guard does not
authenticate provider receipts, promise exactly-once delivery, or control
provider-internal retries.

## Work-bound readback

A provider called through `AdvanceFrom` can obtain its `WorkTicket` from
`callbudget.WorkTicketFrom(ctx)` for its own independent receipt. The ticket
contains a charge slot and a commitment derived from the supervisor's sealed
input, not request or response text, credentials, or raw provider errors.
The ledger stores only slots and local result states. A bare slot may recur
with different work after a rollback and is not enough to match a receipt.

`ledger.ReadWorkReceipt(ctx, binding, world, receipt)` reports local and provider
observations separately, and matches them only when supervision can audit the
attempt. A provider return does not mean the world accepted the result. A
provider refusal or an unknown local outcome remains charged. If a result was
lost and the attempt cannot be audited, a provider's report does not fill in
the local result or allow another call. There is no automatic provider lookup.

## What to do on refusal

- For a missing, wrongly keyed, or nil device reported by `AdvanceFrom`
  provider preflight, correct the provider map and keep the same position.
  No reservation or preparation has taken place. This is not a general retry
  instruction for errors during or after an external call.
- For a position, world, ledger, or receipt mismatch, retain the conflicting
  evidence and locate the matching current pair. Do not reset the budget,
  remove custody, or use the earlier pin-only interface to bypass the check.
- For a held, unattended, or otherwise unverifiable call, retain the charge
  and the observations separately. It cannot be replayed through this
  procedure. The supervisor retains its existing custody and recording rules
  for the world, including what it records about proposals and outcomes.

The guarded handoff is for clean phase boundaries. An earlier position that
does not name residents can use a completed phase's audited roster, but an
initial position without roster evidence cannot advance cold. Newly captured
initial positions carry the exact configured IDs without changing the
existing ledger format or reading private inspection attachments.