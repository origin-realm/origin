# Installation and call budgeting

Choose how to run compiled resident offers before the first provider call, then preserve the right evidence for continuing on another machine.

## Decide before initializing a provider

| If you need | Choose | Keep independently |
| --- | --- | --- |
| A plan selecting one or more compiled offers and verified progress through each world | `installation.InstallationCatalog.RunPlanned` | Every instance's `OperatorCut`, plus the same plan and compatible compiled offers |
| To check world progress **and** a provider-entry ledger when a supported fresh world is restored | Separate `installation/callbudget` enrollment | The initial `Position` (P0), each confirmed successor, and any separately observed `WorkReceipt` values |

`RunPlanned` and direct supervision do not automatically count provider calls. `ExpectedCuts` checks local world progress; it cannot prove whether a provider was contacted. A budget counts synchronous provider **entries** at this boundary, not tokens, money, or upstream requests. It cannot see calls made in device setup or internal retries, cannot reconstruct earlier calls, and is not an exactly-once guarantee. If guard evidence matters, choose it before any setup that might contact the provider.

The guard is for a fresh, static supervised world: a fixed roster, synchronous providers, no operating services, and no work grants. It is not a converter for an ordinary installed plan or an add-on for plans with unsupported features. For working offline examples of both paths, use [the resident composer](composition-and-handoff.md#compose-separate-authors-locally); the example guard handles one new static METRON installation, not a multi-domain plan.

## Check the host platform

Run, inspect, and resume an installation on Windows or non-Android Linux, on a local filesystem that supports native journal ownership. This applies to `RunPlanned` and `InspectPlanned` and to the guarded `CapturePosition`, `VerifyHandoff`, and `AdvanceFrom` paths. Even a read-only supervised inspection recovers the world journal on a staging copy to verify its contents.

The Chronos backend reports `ErrJournalOwnershipUnsupported` where native ownership is unavailable; installation and inspection errors can wrap or report that failure. Do not infer corruption from this platform failure or bypass custody. Use a supported host and the retained evidence. `ExplainPlanned` does not open a store, and [verifying a source ZIP](composition-and-handoff.md#verify-and-use-the-received-module) does not verify an installation.

## Plan and reopen ordinary installations

In the Go module, import `github.com/origin-realm/origin/installation`. An `InstallationOffer` has a world, resident profile, device profile, version, allowed phase range, `Assemble` function, and `Provider` factory. `Assemble` returns a fresh hosted realm and static supervision configuration without opening stores or contacting a provider. The `Provider` factory returns a fresh inert device for a configured `SelfID` and does not activate it. Change the offer version when behavior changes; a structural seal does not identify Go closures or external services.

1. Use `installation.NewInstallationCatalog(offers...)` to register the compatible compiled offers. Pass an `origin-resident-installation/1` JSON document to `catalog.ExplainPlanned(document)` before using storage. Its `domains` array contains `instance`, `run_id`, `world`, `resident_profile`, `device_profile`, and `phase_limit` for each domain. A changed device name in the plan cannot register or execute a new implementation.
2. Start with a dedicated absent or empty local directory and call `catalog.RunPlanned(ctx, directory, document, installation.PlannedOptions{CompletedCut: 1})`. The target counts **completed phases per domain**, not additional work. Go's zero value means the domain's plan limit, not a dry run. Retain every result `Cut` keyed by `Instance` outside the installation. An ordinary output has `manifest_digest` and `domains`, whose entries include `completed_phases`, `new_phases`, and `cut`.
3. Use the same catalog, document and installation to continue. Supply the retained map as `ExpectedCuts` and the next absolute `CompletedCut`. The entire set must match before any domain advances. Without it an older self-consistent installation can look valid. Device factories may run even if no world advances; they are not read-only inspection.
4. To inspect without creating devices or advancing, call `catalog.InspectPlanned(ctx, directory, document, supervision.OperatorAccess{})`. It checks the manifest and takes temporary local custody; ordinary inspection excludes private material. Do not treat `OperatorAccess` as user authentication.

The domains advance in order, not in a transaction. A failed run or a failed save of the cut file can leave a verified earlier advance or an unauditable boundary. Inspect deliberately before retrying, and keep the previous independent cuts. If the installed manifest disagrees, match the original offer versions, plan and configuration or start a separate new installation; the library will not rewrite the old manifest. Do not remove a retained owner's sentinel or work around an unauditable cut.

## Enroll the guarded world and save P0

For an existing caller-owned Go operator, import `github.com/origin-realm/origin/installation/callbudget` and use the following sequence. Use ordinary local directories and one active writer; keep the independent records out of both stores and out of any restore operation that can roll both stores back together.

1. Construct the same typed configuration and authorized `supervision.OperatorBinding` with `supervision.BindOperator`. Create the fresh world with `binding.Create(ctx, worldDir)`. Read `status, err := session.Status()`, check the error, retain `status.Cut`, and close the enrollment session.
2. Call `callbudget.Create(budgetDir, binding, config, limit)` with a new, absent budget directory outside the world and a limit in provider entries. Use that returned handle with `ledger.CapturePosition(ctx, binding, worldDir, initialCut)`.
3. Store the returned position as P0 outside both directories before preparing providers. The position contains `pin`, `ledger_digest`, `world_cut` and `resident_roster`; the pin alone does not identify progress. Do not use `CapturePosition` to manufacture a replacement for handoff evidence that was not retained.

## Move and resume with a retained position

Stop the writer. Copy the world and ledger together at a clean phase boundary; give the receiver the latest position from the independent record, any independent receipts, and the compatible compiled configuration and offer. The receiving machine must not regenerate the expected position from the copy.

1. With the rebuilt binding, call `callbudget.Open(budgetDir, retained.Pin)` and `ledger.VerifyHandoff(ctx, binding, worldDir, retained, receipts...)` before setting up any provider. A successful verification reads evidence; it does not invoke providers or reserve the next phase.
2. Supply ready synchronous providers keyed by `spec.SelfID` as `map[spec.SelfID]oracle.Oracle`. Pass them to `ledger.AdvanceFrom(ctx, binding, worldDir, retained, providers, receipts...)`. It repeats the checks and advances at most one phase. A missing or nil roster device is refused before phase preparation and does not charge a call; correct the placement, not the retained position. A completed configuration needs no providers.
3. After successful advancement, retain the returned next position as a new record. A verified completed phase has `progress.Completed == 1` and `progress.Replayed == true`; success at an already complete configuration can return the existing position without running a new phase.

A matched old pair and old position may still verify if nothing newer survives. An independently retained newer position rejects the older pair; a newer receipt may contradict an old copy, but cannot prove a missing result. If the records conflict, the next phase would exhaust the limit, or a charged call has no verified local result, stop advancing and keep all stores and observations. Do not re-enroll the same world, select an older P0, resend a charge, or interpret an empty next-position file as success. `AdvanceNext` and bare-ticket `Reconcile` are not the position-checked handoff procedure.
