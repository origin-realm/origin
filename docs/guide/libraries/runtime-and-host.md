# Drive a trusted Go host

Run a finite admitted world in process, then read what actually happened without asking a model or relying on a background scheduler.

## Start with a known Go fixture

The [Go module setup](use-go.md) is enough to arrange imports. This example uses `kosmos/aions/ring-dial` as a small known world, not a general loader for arbitrary Go callbacks. The fixture has a bounded clock and a driver that turns a ring. To use your own world, you need the admitted declaration plus the matching trusted law, materializer, projection and observation bindings. A declaration does not supply executable callbacks. Match those to the world before driving it; inspect an error from `NewHost` or `Summon` instead of forcing a loose match.

This whole Go program runs one moment at most. Put it in a separate consumer directory, rather than replacing a program that archives your own records.

```go
package main

import (
    "context"
    "fmt"
    "log"

    "github.com/origin-realm/origin/kernel"
    ringdial "github.com/origin-realm/origin/kosmos/aions/ring-dial"
)

func main() {
    if err := drive(); err != nil {
        log.Fatal(err)
    }
}

func drive() error {
    registry, err := ringdial.HostRegistry()
    if err != nil {
        return err
    }
    host, err := kernel.NewHost(registry, ringdial.RuntimeBindings())
    if err != nil {
        return err
    }
    scripture, err := ringdial.Scripture()
    if err != nil {
        return err
    }
    world, err := host.Summon(scripture)
    if err != nil {
        return err
    }
    runtime, err := world.NewRuntime("run-ring-dial", ringdial.WatcherSelf)
    if err != nil {
        return err
    }
    if _, err := runtime.Begin(); err != nil {
        return err
    }

    progress, err := runtime.Advance(context.Background(), 1)
    if err != nil {
        return err
    }
    fact, err := runtime.Behold("ring.hour")
    if err != nil {
        return err
    }
    fmt.Printf("reason=%s completed=%d moment=%d hour=%v\n",
        progress.Reason, progress.Completed, progress.LastMoment, fact.Value)
    return nil
}
```

On this fresh fixture, one successful moment uses the call's budget rather than reaching the end of the world. The driver advances the cyclic hour by one, from the declared zero. There is no world journal in this example: `HostedRealm.NewRuntime` makes an in-memory run. A successful advance is not a durable receipt. Keep the run ID and relevant identities when comparing with another read.

Ring Dial's `HostRegistry`, `RuntimeBindings` and `Scripture` live under `kosmos/aions/ring-dial`. `kosmos/aions/metron.Host` supplies a different finite laboratory; use its own scripture and case rather than substituting Ring Dial bindings. `kosmos/aions/basalt-cove` is a source fixture for admission and artifact checks: `ProbeRows` labels its intended cases; `ArtifactAdmittingRealm` and `AdmissionPrayer` build evidence for that specific boundary, not a general-purpose admission policy. These worlds provide real finite examples to integrate against, not broad compatibility promises.

## Choose a driver and know what stops it

Use `Runtime.Advance(ctx, positiveBudget)` only on a begun or resumed runtime you exclusively drive. It calls the ordered phase synchronously without a submitted resident proposal. `AdvanceResult.Reason` distinguishes `budget`, `clock-end`, `terminal`, `canceled` and `failed`. `Completed` counts successful moments in this call and `LastMoment` is meaningful only if that count is positive. Cancellation is checked between moments, not during a synchronous law. This is not a timeout on trusted callbacks, a background scheduler or an inference loop.

Use `NextMoment()` and `ProcessMoment(moment, submitted)` directly when the host has explicit `spec.Prayer` inputs for that moment. The ordered phase resolves the admitted drivers and submitted prayers using `kernel.OrderPrayers`: fixed origin rank, descending declared priority, and ascending intent identity with moment-based rotation within equal origin and priority. Unlawful or repeated prayer identities are refused. Do not reorder by provider arrival or inject policy priority for a resident's choice. A failure partway through a moment can retain earlier deeds. Keep the journal and establish what survives; do not blindly retry a failed moment.

For a native persistent run, `HostedRealm.NewRuntimeOnStone` accepts a `chronos.Ledger`. Prefer the matching `HostedRealm.ResumeRuntime` for an existing journal; mounting the same bytes is not the same as replaying and rebuilding the in-memory state. [Archive and inspect records](archive-records.md) explains the storage boundary. If your question is why an event or fact exists, use `Runtime.WhyEvent(eventID)` or `AskWhy(path, ledgerPosition)` on the corresponding history. If your integration needs a resident-visible view, prefer `Runtime.Project(capability)` or the applicable percept interface to exposing raw history; operator methods such as `Behold` are not a resident view.

## Keep a durable moment boundary when you need one

A host requiring durable native input settlement can use `kernel.CreateManagedRun` or `OpenManagedRun` with `ManagedRunConfig` containing the matching realm, run, resident, bindings and two distinct paths: `JournalPath` for world history, `MomentPath` for private moment control. Keep both with the run; this is not the same as adding a timer around `Runtime.Advance`.

Use the managed run's `NextMoment` and `Freeze(moment, submitted)` to retain the planned native inputs at the prior anchored cut. Keep the returned `FrozenMoment.ID` and review `Refused` before proceeding. Pass that same ID to `Drive(id)`, then `Settle(id)` to acknowledge a verified complete cut. A complete observed attempt without an acknowledgment is not yet final; `ReadAcknowledgedHistoryPage` serves the acknowledged view. If re-opening finds a started but incomplete or uncertain attempt, do not treat it as new work or use the raw runtime to fill in missing deeds. Inspect or settle only as supported by the retained records. This journal governs native transitions with replayable laws, not external provider dispatch or side effects; those have [different records](inspect-managed-work.md).

## Present an envelope without moving a whole world

With current types, `Runtime.ExportEnvelope()` is the source export seam and `aether.NewTransit().Carry(destination, ark)` presents a sealed `spec.Ark` to a matching destination runtime. `aether.SubmitAdmission(destination, requestID, ark)` also takes an explicit request ID and returns both a decision and deeds from the driven moment. Coordinate it with your moment driver: this call invokes the destination's next moment. The destination's policy can refuse the request; it does not receive the source body or raw source ledger. Reusing the correct recorded request identity does not add another adjudication, but invoking the path still asks the destination to process a moment, with its own drivers. Read the previously recorded decision with `Runtime.RecordedAdmission` when you are only looking up a result.

If presentation requires a narrative, `mythos.NewStoryteller(oracle).RecountScroll(ctx,scroll)` reads a valid `spec.Scroll` and labels the result interpretation, not decree. Give it an already authorized view, not the raw ledger by default. A nonempty scroll is sent to the supplied Oracle; an empty grant is not grounds to ask a model to invent a world. This is a commentary layer, never a law executor or evidence verifier.

## Recognize the legacy Go types

The root module package `origin` defines legacy types including `Will`, `Decree`, `Sigil` and `Moment`. Use `origin.DeterministicOrder(wills,moment)` only with retained original will identities when matching old history; identical content ties are resolved using the recorded sigil, so minting a fresh one can change ordering. `logos/canons.Motion` implements the legacy `move` canon against the old `genesis.Firmament`; it is not a `kernel.RuntimeBindings` law. `aether.NewPassage` likewise moves legacy wills and decrees through bounded in-process channels, not a durable queue: a full downstream buffer can drop a notification. `mythos.Storyteller.Recount` reads legacy decrees, while `RecountScroll` takes the current capability-mediated format. Use [native or legacy record inspection](archive-records.md) matching the format rather than casting between the two systems.
