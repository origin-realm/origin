# Compiled resident installations

This package runs a JSON plan against resident offers compiled into a trusted
Go program. Each offer provides a hosted realm, a static supervision
configuration, and a provider factory. JSON selects a registered tuple; it
cannot load Go, install callbacks or law, or supply provider credentials.

The installation manifest binds the ordered plan, offer versions, worlds,
configuration, and host binding contracts. The same manifest is required on
reopen. This is not a converter for an existing installation or a way to
change an installed plan.

## Before the first provider call

`RunPlanned` and direct supervision calls do not automatically keep a call
ledger. `ExpectedCuts` checks the world you are reopening; it cannot tell you
whether a provider was contacted.

To check a restored world and call ledger against a position you saved
independently, [enroll a new supervised world](callbudget/README.md#enroll-a-new-world)
**before advancing it**. This separate path requires a fixed roster,
synchronous providers, and no operating services or work grants. Save the
initial position (P0) outside both the world and the budget directories. Use
[`AdvanceFrom`](callbudget/README.md#on-the-receiving-machine) and retain each
new position there as well.

The ledger counts provider entries, not tokens or money. It cannot reconstruct
old calls, guarantee exactly-once delivery, or control internal retries.
[Check a received copy](callbudget/HANDOFF.md) against independent evidence;
do not regenerate a missing position from the copy.

For a selection-only resident, [use your own Go policy](../nous/resident/localoracle/README.md)
in the host process or behind the existing confined guest protocol. Choosing
that provider does not enroll the installation in call budgeting.

## Run the supplied offers

[Create a workspace](../tools/resident-composition/README.md#create-a-workspace)
with the shipped composer. From the generated `operator/` module, follow
[Operate an installed plan](../tools/resident-composition/README.md#operate-an-installed-plan).
The generated `plans/combined.json` selects the two offers already compiled
into that operator. Use fresh names for the installation directory and cut
files:

```sh
go run . explain -plan plans/combined.json
go run . run -plan plans/combined.json -directory local-installation -cut 1 -save cut-one.json
go run . run -plan plans/combined.json -directory local-installation -cut 2 -expect cut-one.json -save cut-two.json
go run . inspect -plan plans/combined.json -directory local-installation
```

The composer does not discover or attach your Go policy automatically. To
change what the operator accepts, [replace an author](../tools/resident-composition/README.md#replace-either-author)
with your own compiled offer and create a plan for that offer.

## Register and operate your own offers

1. Construct an `installation.InstallationOffer`. In `Assemble`, provide a
   fresh hosted realm and its static supervision configuration. In
   `Provider`, return a fresh device for each accepted resident placement,
   without activating it. A selection-only placement can return
   `localoracle.NewSelectionOracle(choose)` for your typed Go callback.
   Return no provider for unknown placements rather than silently selecting
   another provider. Use a new offer version when behavior materially changes.
2. Register your offers with `installation.NewInstallationCatalog`. Use
   `catalog.Offers()` to list the exact world, resident profile, and device
   profile tuples, versions, and phase ranges without calling any factories.
   The descriptions are sorted by tuple and contain no executable callbacks.
   Call `catalog.ExplainPlanned(document)` on your JSON plan before running it.
   Each domain's world, resident profile, device profile, and supported phase
   limit must match a registered offer. Preflight binds all domains before
   constructing providers or taking filesystem custody.
3. With a dedicated absent or empty directory, call
   `catalog.RunPlanned(ctx, directory, document, installation.PlannedOptions{CompletedCut: 1})`.
   Save the returned cuts outside the installation, keyed by instance.
   `CompletedCut` is an absolute target of completed phases per domain, not
   an increment and not a change to the plan's lifetime capacity.
4. Recreate the same catalog and document when reopening. Supply the saved
   cuts as `ExpectedCuts` and the next target as `CompletedCut`. Without
   independent cuts, a self-consistent older copy may pass. A run at an
   already completed cut may still construct devices without calling them.
5. Call `catalog.InspectPlanned(ctx, directory, document, supervision.OperatorAccess{})`
   to check bound evidence and audited cuts without constructing providers or
   advancing. Inspection takes temporary custody and excludes private evidence
   by default; a local access attestation is not authentication.

### Retain cuts after an interrupted continuation

When continuing with cuts you already saved independently, a Go caller can
use `catalog.RunPlannedWithRetainedCuts(ctx, directory, document, options)`
in place of `RunPlanned`. It requires non-nil `options.ExpectedCuts`; use
`RunPlanned` for initial creation. On success, save cuts from the ordinary
result as before. The second return value is always nil on success.

On failure the original run result and error still apply. If the second
return value is non-nil, it is a complete cut map built only from the
independent input and changes reported by that invocation. Read-only
inspection must corroborate every cut against the same manifest. If there
is no corroborated change, including when inspection cannot run or finds a
mismatch or held state, no map is returned. Do not substitute cuts from
inspection when independent evidence is missing.

Save a returned map outside the installation for use solely as `ExpectedCuts`
in a later, separately authorized run. It does not repair the installation,
retry the operation, authorize further work, or act as a provider call ledger.

Operations are synchronous and use exclusive local sentinels. Cuts are
checked before advancement, but domains advance in order, not in one
transaction. An error can leave earlier changes committed; inspect before
retrying. The library does not take over a retained owner or automatically
repair interrupted or unauditable state. Use a trusted local filesystem
without concurrent out-of-band edits. A seal does not authenticate a Go
closure, provider model, or external service.
