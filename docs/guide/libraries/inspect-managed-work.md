# Inspect and continue managed work

Read a quiescent resident run, distinguish its verified prefix from completed work, and see how a bounded Go profile advances only against a retained cut.

## Open the evidence that matches your installation

This is a host integration guide. It needs an absolute run directory and the matching `*kernel.HostedRealm` and `supervision.Config` that produced it. A directory of files alone is not a binding. Use Windows or Linux outside Android for this workflow: even read-only managed inspection opens a staged copy of the world journal through the native ownership backend. An unavailable backend is not evidence of journal corruption. Ordinary gzip readback has no such requirement; see [record recovery](archive-records.md). Start with a [Go module using the source](use-go.md) and import these packages:

```go
import (
    "context"

    "github.com/origin-realm/origin/nous/resident/supervision"
    residentview "github.com/origin-realm/origin/tekton/resident"
)
```

Use the following function in that host program. It requests the public operational view, not private attachments or raw records. The returned view can carry diagnostics alongside an error; check both.

```go
func inspectRun(ctx context.Context, directory string, binding supervision.InspectionBinding) (supervision.Inspection, error) {
    inspector, err := residentview.Open(ctx, directory, binding, supervision.OperatorAccess{})
    if inspector == nil {
        return supervision.Inspection{}, err
    }
    return inspector.Snapshot(), err
}
```

Construct the binding with `InspectionBinding{Hosted: hosted, Config: config}` from this installation. With a quiescent existing directory the inspection takes custody, works on bounded captures, and releases custody without opening original journals for append or entering a provider. If the owner is live or unreconciled, it can report `custody-refused`. Do not remove an owner record or treat its age as release. Arrange a clean close through the actual operator or follow the matching recovery procedure before rereading. Keep the original files intact when binding or integrity is uncertain.

Read the following fields separately; `residentview.Format(writer,view)` is also available for a human-readable report.

| Evidence | Question it can answer |
| --- | --- |
| `Files`, `Unknowns`, `Issues` | What was captured, and what was absent, refused or undetermined? An unknown prefix is not a verified empty history. |
| `StoredWorldPrefix`, `WorldPrefixVerified` | Which stored world prefix was identified, and did it replay against the matched binding? |
| `OperationsConsistent`, `Phases` | Do the operational records agree with that evidence, and what acknowledgments or holds are recorded? |
| `RecordedPhasesDone`, `ConfiguredLimitDone` | Have recorded phases completed, and has the configured limit separately been reached? |
| `ProviderEvidence`, `Services`, `Work` | What provider evidence or persisted service/work status is available, if any? A world prefix is not an invoice or proof of a fresh provider entry. |

When already authorized for local private operator data, explicitly request both `TrustedOperator:true` and `IncludePrivate:true`. These are caller attestations, not authentication or a resident privilege. Only a verified private view permits `inspector.Event(index)` to retrieve a copied historical event by zero-based index. Do not present the private view as a provider's percept or a general shareable artifact. If you only need attempt records from a compatible store, `nous/resident/attemptstore.InspectAttemptHistory(directory, requests)` selects histories using the original structured requests. Neither inspection path grants new work.

## Follow a complete profile, not just an API name

`github.com/origin-realm/origin/reservoirwork` binds a fixed two-resident reservoir objective to saved notes and explicit one-phase work grants. Use it as a finite reference when writing a separate profile; it does not grant work for an arbitrary directory, realm, task or catalogue. The inherited starting Ark and providers are offline fixtures, not a live export or a model-service benchmark.

For a source-level exercise, use a **new absolute directory path** under a scratch directory you control. In an existing Go program with a non-nil context, run:

```go
binding, err := reservoirwork.NewBinding()
if err != nil {
    return err
}
access := supervision.OperatorAccess{TrustedOperator: true}
report, err := binding.Run(ctx, reservoirwork.Operation{
    Mode: "create", Directory: newAbsoluteDirectory, Access: access,
    FixturePlan: "fill-first",
})
if err != nil {
    return err
}
if report.Operator.Cut == nil {
    return fmt.Errorf("no verified current cut: %s", report.Goal.Reason)
}
```

This fragment uses `fmt`, `github.com/origin-realm/origin/reservoirwork` and `supervision`. A successful creation starts the fixed profile and makes initial content work, not a decision that both reservoirs have reached their target. Check `report.Operator.Progress` for a completed, replayed phase at a changed cut, and `report.Goal` for the goal evidence independently. In particular, `Goal.Members` carries per-body evidence and `RemainingPairedPhases` is not the same as `RemainingWorldSlots`. The counters in `reservoirwork.ServiceEnvelope` are bounded provider entries and pending liability slots, not tokens, money or wall time.

Read a fresh report using `binding.Run(ctx, reservoirwork.Operation{Mode:"inspect", Directory: dir, Access: access})`. When the goal allows fresh work and there is no pending correction or current grant, retain `*report.Operator.Cut`. Call `binding.Prepare(ctx,dir,cut,requestID,access)` with a fresh nonblank request ID to author a request. This step compares the retained cut with a fresh inspection but does not grant work.

Submit the authored request using `reservoirwork.Operation{Mode:"submit", Directory:dir, Cut:&cut, Request:&request, Access:access}`. Save the submitted request as authored and inspect the returned receipt and current cut. An authorized grant is not the work it allows. To act under that grant, pass the current cut and recorded grant ID to `Mode:"continue"`; `continue` takes no new request. An omitted grant ID serves the separate path for initial pending work, not permission to extend an existing grant. Inspect the progress and goal after each operation.

A stale cut, changed request meaning, exhausted bounds, missing witness or unreconciled state is a reason to inspect again, not to mint another grant as a workaround. If an exact retry is required, retain the original request identity and content; don't rebuild it at a later cut to force acceptance. A recovery can change the cut without advancing a phase; `Report.Recovery` distinguishes that case. `Report.Error` and the returned error still matter even if a partial report exists. Resume only under the current verified cut and the profile's actual feasibility conditions.

To understand where a provider's output turns into a world proposal, read [recall and policy](recall-and-policy.md). To interpret the world-only history under a host without supervision, see [driving a Go host](runtime-and-host.md).
