# Bridge and ABI boundaries

Encode a RunAuthority request, embed the native Go authority, and hold outbound work until the original receiver provides evidence.

## Connect an adapter to an authority you already have

Import `github.com/origin-realm/origin/bridge/v1`. The package name is `bridge`. It defines Go's `RunAuthority` interface and a versioned JSON codec. The adapter needs an authority implementation, credentials, and a transport; the native Go implementation below is one option. There is no Bridge endpoint under [loopback HTTP](loopback-http.md), no automatic authority in this library, and no native or C ABI implied by the Go package.

Start with a read. Given the real world and run IDs already bound to the authenticated adapter context, use the following Go helpers. They do not contact any service.

```go
import (
    "fmt"

    bridge "github.com/origin-realm/origin/bridge/v1"
)

func stateRequest(run bridge.RunRef) ([]byte, error) {
    return bridge.MarshalRequest(bridge.StateRequest{Run: run})
}

func checkedState(raw []byte, expected bridge.RunRef) (bridge.RunState, error) {
    value, err := bridge.UnmarshalResponse(raw)
    if err != nil {
        return bridge.RunState{}, err
    }
    state, ok := value.(bridge.RunState)
    if !ok || state.Run != expected {
        return bridge.RunState{}, fmt.Errorf("state response does not match the requested run")
    }
    return state, nil
}
```

The wire request uses `v: "origin.run.state/1"` and top-level `world_id` and `run_id`. The receiving adapter decodes with `UnmarshalRequest`, checks for `StateRequest`, and calls `authority.State(ctx, auth, request.Run)`. Use `MarshalResponse` on the returned typed result if the call succeeds. A state report has `v: "origin.run.state-report/1"`; inspect `status`, `writer_epoch`, and the nullable `head`, `next_unfrozen` and `latest_sealed`. The epoch in state is the stored epoch to supply to a separately authorized acquisition; the initial one is `"0"`.

| Authority operation | Request `v` | Result `v` |
| --- | --- | --- |
| `OpenRun` | `origin.run.create/1` | `origin.run.state-report/1` |
| `State` | `origin.run.state/1` | `origin.run.state-report/1` |
| `AcquireWriter` | `origin.run.acquire-writer/1` | `origin.run.writer/1` |
| `Admit` | `origin.run.admit/1` | `origin.run.admission-receipt/1` |
| `Freeze` | `origin.run.freeze/1` | `origin.run.frozen/1` |
| `Drive` | `origin.run.drive/1` | `origin.run.drive-report/1` |
| `Settle` | `origin.run.settle/1` | `origin.run.cut/1` |
| `Recover` | `origin.run.recover/1` | `origin.run.recovery-report/1` |

Create has a `world_id` but no `run_id` yet. A top-level run reference in the wire format is flattened; nested recovery children carry their own `run` objects. Auth and writer capabilities are opaque authority values, not extra request properties; carry them in the adapter's authenticated context. Writer and cut handles should not be printed. The HTTP token is unrelated.

## Match both the format and the operation

Implement other-language adapters against `bridge/v1/wire.schema.json`. Before schema validation, check original UTF-8 JSON bytes without rounding numbers or collapsing duplicate names. Reject duplicate names, lone surrogates, nonfinite numbers, more than 256 nested containers, and trailing data. Required nullable fields must be present; lists are arrays rather than `null`. Wire counters are normalized unsigned 64-bit decimal **strings**; an anchor's `position` and a frozen writer epoch must be positive. The generic number profile uses binary64 and rejects unsafe integral results. Admission arguments instead use exact mathematical integers from -9007199254740991 through 9007199254740991: `1.0` normalizes to `1`, but `1.0000000000000001` is refused even if a floating-point parser would round it to 1. Direct Go admissions can call `NormalizeAdmission` before passing the request along. Use the bridge codec or match its canonical byte format, not a default serializer, for wire commitments.

After decoding, correlate the response with the authenticated call. Match both IDs for each run reference, the intended target in an admission, and the bound frozen request's ID in a drive report. In recovery compare each present child, not just whether the children agree with each other. Shape checks do not verify a journal: validate `prefix_root`, `position`, and `payload_digest` against the native record and independently bound run. Only a verified, final, complete cut is publishable. A tool that cannot bind a result to the call should hold it rather than restart the operation.

## Treat partial evidence as evidence

Use `bridge.CodeOf(err)`. A stale expected root or writer epoch means read the current authorized state before trying a new operation. An `idempotency-key-conflict` means the key was reused for different admission content; do not generate another key to bypass it. For `stale-writer` or `forbidden-seat-scope`, stop that mutation. For `held-unknown` or `authority-failure`, preserve the bound partial result and failure together and inspect `State` or `Recover` on the same authority. Neither error says an effect did not happen. The bridge does not standardize an HTTP error envelope or status mapping; do not serialize a local `Refusal.Cause` to a client.

A typed admission with `refused-unrecorded` is different from a wire error; it names a closed target. Native `granted` and `denied` require matching evidence anchors. An unresolved outcome does not do so and is not a signal to resend.

## Host a native run authority

`github.com/origin-realm/origin/world/runauthority` implements `bridge.RunAuthority` as an in-process Go library. It owns native admission, writer epochs, and cut publication for installed worlds. It is not started by `origin-world serve`. Use an existing private local root on a platform with native journal ownership; the Chronos storage used here supports Windows and non-Android Linux. It is not distributed storage or a remote deployment. By contrast, `runauthority.InspectArchivedLinks` checks detached control, moment, and world links through readers and a detached `chronos.Ledger` without opening a live run. That check does not validate laws, installation pins, or credentials; the original host still has to replay the full run before resuming.

To construct an authority with `runauthority.New(config)`, supply these `runauthority.Config` fields:

| Field | Host responsibility |
| --- | --- |
| `Root` | An existing private directory for native run state. Opening the authority does not create a run or acquire a writer. |
| `Authorize` | Verify the opaque credential for the requested permission and run, and return a stable principal. For opening, the reference has the world ID only. |
| `Resolve` | Choose an already installed realm, resident, and `kernel.RuntimeBindings`, and check all five requested digests against that installation. Return independently established `NativeInstallation.Pins`; do not turn the request itself into an attestation. |
| `PlanPrayer` | Map a normalized, authorized `bridge.Admission` to the installed world's `NativeIntent`, including any explicit receiver requirements. Do not call outside tools or execute a law here. |
| `ObserveEffect` | Optional, read-only observer; supply it for intents whose outside results must be verified. Never dispatch or retry from this callback. |

These callbacks can run under custody of the selected run. Keep them bounded and do not re-enter the authority or attempt to acquire a lock held by the calling adapter. Optional `AdmissionBudget` limits canonical admission bytes for new births, not provider entries or money; it is not [call budgeting](installation-and-callbudget.md).

Call `OpenRun` with an authorized create request and retain the returned `RunRef`. For mutations that require a writer, acquire it with `AcquireWriter(ctx, auth, ref, state.WriterEpoch)` using the persisted epoch from `State` for that run. Retain the exact `FreezeExpect` and returned `Frozen.ID` when freezing a turn. A completed `Drive` report is not publication: check the outcome of `Settle` for `Final`, `Completeness`, `Anchor`, and `Handle`. Close the authority when done to release physical writers and revoke locally minted writer capabilities.

A host can read back a lost response without issuing the operation again:

- `InspectAdmission(ctx, auth, ref, key)` reads a previously retained receipt in the authenticated principal's own namespace. `InspectAdmissions` reads 1 to 64 of that principal's keys from one snapshot.
- `InspectTurn(ctx, auth, ref, originalExpect)` reads the turn by its original freeze expectation, not the current head. It can return `settled` with the exact issued cut, `incomplete`, or `unknown`. It does not acquire a writer or adopt work.
- `InspectIssuedCut(ctx, auth, ref, handle)` verifies a previously issued cut even after the head moves; the handle does not grant read access. `WithCurrentIssuedCutRead` is a different trusted local export boundary: it requires write permission, a closed native writer, and an effect-free current settled prefix. Use the supplied snapshot under the callback, not a stored path later as continuing authority.

If inspection cannot settle the question, preserve evidence. Bridge `Recover` uses a valid writer capability and an expected root. Select `RecoverInspect` to inspect; `RecoverAdoptVerified` is for an explicitly authorized recovery against the matching root, not for another attempt at an unresolved effect. The implementation rejects stale or unsupported cases rather than making them safe by retry.

## Bind outbound effects to their receiver

`github.com/origin-realm/origin/world/effect` can journal an original attempt and read back a receiver decision. It is a separate Go library, not an automatic effect dispatcher in the native authority. It supports local journal ownership on Linux and Windows. Give the sender and receiver different durable journal paths in trusted directories. Use `CreateSender` / `CreateReceiver` only for new paths, and `OpenSender` / `OpenReceiver` to continue. Retain both histories and call `Close` on each when done.

1. Set the `effect.Binding` fields to the selected `Scope`, `Run`, original `Attempt`, stable `OperationKey`, original `RequestDigest`, and the authenticated receiver's retained `ReceiverID`. The local receiver exposes `receiver.Identity()`. Keep the entire binding, not just the effect ID; it cannot be reconstructed safely from a new attempt or receiver.
2. Call `sender.Prepare(ctx, binding)` and retain the returned `EffectID`. Dispatch only prepared work through `sender.Dispatch(ctx, id, send)`, where `send` is your configured `effect.Port` for that receiver. For the built-in local receiver, the port can call `receiver.Decide(ctx, binding, effect.Commit)` if the receiver journal record itself is the effect. Dispatch saves a start before entering the port and makes at most one local port call for that prepared work. A separate external side effect needs its own receiver transaction that joins the action and receipt. The library cannot provide that transaction or authenticate its network transport.
3. Check `Report.State` and `Decision`. An `observed` `commit` with a matching receipt supports the result; `observed` `void` does not mean it committed. Only a matching committed result is positive input for a native `ObserveEffect` callback: the `EffectEvidence` must identify the required effect and receiver, set `Committed`, and carry `bridge.EffectObserved` with a valid receipt digest. The authority holds a dependent drive otherwise.
4. If the outcome is `unknown`, read `sender.Status(ctx, id)` or use `sender.Recover(ctx, id, receiver.Lookup)` for the local receiver (or the equivalent configured read-only port). Recovery can remember a matching receipt; it never uses the mutating port. A transport error, lookup miss, void or conflicting receiver is not grounds to change keys, substitute a receiver, or resend the outbound action.

### Journal a local commit

Use this function in your existing Go host only when the built-in receiver's decision record is the whole effect. Pass the already opened sender and receiver and the host's authorized, pre-bound `effect.Binding` for a new attempt. The receiver comparison checks the retained identity; it does not authorize the operation or establish trust in an arbitrary receiver.

```go
import (
    "context"
    "fmt"

    "github.com/origin-realm/origin/world/effect"
)

func commitLocalRecord(ctx context.Context, sender *effect.Sender, receiver *effect.Receiver, binding effect.Binding) (effect.Report, error) {
    if binding.ReceiverID != receiver.Identity() {
        return effect.Report{}, effect.ErrBinding
    }
    report, err := sender.Prepare(ctx, binding)
    if err != nil {
        return report, err
    }
    id := report.EffectID
    if report.State == effect.Prepared {
        report, err = sender.Dispatch(ctx, id, func(ctx context.Context, pinned effect.Binding) (effect.Resolution, error) {
            return receiver.Decide(ctx, pinned, effect.Commit)
        })
        if err != nil {
            return report, err
        }
    }
    receipt := report.Receipt
    if report.State != effect.Observed || report.Decision != effect.Commit ||
        receipt == nil || receipt.EffectID != id || receipt.Binding != binding ||
        receipt.Decision != effect.Commit {
        return report, fmt.Errorf("no verified commit: state=%s decision=%s", report.State, report.Decision)
    }
    return report, nil
}
```

A nil error here means the matching committed receipt is in `report.Receipt`, not that an outside action happened. Preserve the report even on error. If dispatch was refused or its outcome is unclear, do not call `commitLocalRecord` again. With the original effect ID and receiver, `sender.Status(ctx, id)` reads the sender's record, and `sender.Recover(ctx, id, receiver.Lookup)` can record a receiver confirmation without dispatching. Apply the same receipt checks to that result. If the sender cannot read an ambiguous append, close and reopen the original journal before readback. A void, conflict, or missing receipt is not a verified commit or permission to resend.

## Use the right extension boundary

- **Host-owned value readers:** `proto/spec/values.go` defines `ValuesABIOwnedCanonicalJSON` (`owned-canonical-json/1`), the only accepted representation ABI. Match the book and its exact declared reader contracts on both the world and host; there is no negotiation. A `spec.ValueReader` receives a detached canonical JSON value and returns an error to reject it, not a replacement value. In `hosts/hosted-values`, `Descriptor()` and `Readers()` show the binding, and `Summon(Readers())` calls `genesis.SummonRealmWithValues` with those readers. The example `rgb8` reader accepts exactly three integral components from 0 to 255. A missing or mismatched reader is not repaired by converting the value in the bridge.
- **Trusted local rules:** A Starlark `task-v1` file is selected by the CLI with `--trusted-rule`, starts with `# origin-world: task-v1`, and implements `advance(frame)` for the interpreter in `cmd/origin-world/internal/engine`. It is a rule contract, not a message with RunAuthority verbs. Preserve the original file bytes with the history. An explicit successor rule changes a future branch, not its past; do not pass the ordinary `--seen-parent` gate for a law-switched task fork.
- **Resident decisions:** A compiled `pack.LocalDecisionSeat` offers choices at a verified cut; it is not a rule loader or a direct value writer. If you are wiring complete resident offers and providers in Go, use [Installation and call budgeting](installation-and-callbudget.md).
