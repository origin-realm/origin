# Learn from witnessed outcomes

Project your own boolean encounters into evidence and advice, and decide separately whether and how to let a policy make an offered choice.

## Bring an ordered encounter history

Use [your own Go module](use-go.md) and import `github.com/origin-realm/origin/nous/memory`. You need neither network access nor a model. An encounter consists of a fixed-width window of boolean channels, oldest frame first, and an outcome if one was observed. For a maintenance decision a channel might encode a sensor condition or recent change. Choose those definitions and the harm label before building the history; the library receives only the bits and outcomes. Do not encode an unknown sensor reading as false without a domain convention that says those are equivalent. A nil `Harmful` encodes an **unwitnessed outcome**, not a harmless one.

Given your own history and current window, the following helper emits a view for comparison or inspection. Save the input independently of the view.

```go
import (
    "encoding/json"
    "io"

    "github.com/origin-realm/origin/nous/memory"
)

func inspectEncounters(out io.Writer, history []memory.Experience, current [][]bool) error {
    view, err := memory.Recall(history, current)
    if err != nil {
        return err
    }
    return json.NewEncoder(out).Encode(view)
}
```

For example, in your input, `{"window":[[false,true],[true,true]],"harmful":false}` is a two-frame, two-channel witnessed harmless encounter. If a later encounter repeats exactly that window with `harmful:true`, asking about that window exposes opposing firsthand outcomes in `conflict` in chronological order. That does not imply it will predict one particular next result. To check if something similar occurred under other conditions, compare `other_conflict`: it can show a distinct window with the same ordered pattern of opposing outcomes. `recent` presents recent witnessed examples, including ones that do not match the query. An empty list or null in your reader is not positive evidence for either answer.

Read `adaptive` and `legacy` separately. For the adaptive advice, `harmful` is the initial prediction at risk above one half; `decisive` marks support at odds of at least 3:1. `probe` means that a harmless observation **of these cues** would change a harmful prediction, not that trying it is safe or allowed. Record a witnessed outcome only after it actually happens. The predictor is a bounded model of cues and observed outcomes, not a safety classifier, an authority to act, or a proof of causation. Known opposite outcomes are a reason to recheck context or collect independently authorized evidence rather than assume the last outcome always wins.

For repeated comparisons, use `memory.NewTimeline()`, append `Experience` values in chronological order, and call `View(window)` without appending the question. Use one in-memory timeline per subject and serialize calls that modify it. The history limit is 256 encounters; the rectangular window allows up to 16 frames, 32 channels and 45 total cells. The first encounter fixes its shape; do not mix histories that changed channel definitions without re-encoding the input coherently. Persist the underlying experiences with definitions, not the implementation's current weights or a Go pointer.

If you already encode cues as a stable `[]bool`, `Adaptive.Predict` reads and `Adaptive.Witness` updates on an actual labeled observation. The first witness fixes the width; a mismatched prediction is neutral and a mismatched witness is ignored. Prefer `Recall` or validate widths yourself to catch input errors rather than reading a neutral answer as real evidence. `Interaction` and the older `Predicate` and `Consistency` structures in `nous/memory` are distinct learners or hypothesis checks, not persistent memory formats.

## Revisit a temporary refusal with a bounded gate

If your source copy includes `nous/memory/revisit`, use it to meter extra attempts at an action that the normal policy **still** suppresses because of an earlier temporary refusal. A memory prediction or `probe` is not eligibility. Mark the same action `revisit.Retryable` only when the caller knows it is safe, reversible, and repeatable. A permanent refusal, unknown eligibility, and an action already back on the normal path do not qualify.

For example, a local importer can recheck a CSV only while a known missing-file error still suppresses the same read. Use the following Go helper only for trusted paths intended for ordinary files, never for a pipe, device, or read with non-repeatable effects. Pass the original cached error, not a new existence check. Supply your existing durable checkpoint writer.

```go
import (
    "errors"
    "io/fs"
    "os"

    "github.com/origin-realm/origin/nous/memory/revisit"
)

func readDeferredCSV(gate *revisit.Gate, position uint64, path string,
    cachedErr error, save func(revisit.Gate) error) ([]byte, bool, error) {
    var eligibility revisit.Eligibility
    miss, ok := cachedErr.(*fs.PathError)
    if ok && miss != nil && miss.Op == "open" && miss.Path == path &&
        errors.Is(miss.Err, fs.ErrNotExist) && !errors.Is(miss.Err, fs.ErrPermission) {
        eligibility = revisit.Retryable
    }

    granted := gate.Consider(position, eligibility)
    if err := save(*gate); err != nil {
        return nil, false, err
    }
    if !granted {
        return nil, false, nil
    }

    data, err := os.ReadFile(path)
    return data, true, err
}
```

Create `gate := revisit.New(2, 1)` for a new stream and pass `&gate`. With a cached missing-file error at position 10, there is no read and the first eligible position is saved. A permission error at position 11 does not count as eligible. At position 12, if the original miss still suppresses the ordinary read, the second eligible position grants one recheck. If the exporter has placed the CSV, the returned bytes are its contents. The boolean reports that a read was attempted, not that it succeeded. `gate.Spent()` is now 1 even if the file was still absent. Reusing position 12 does not spend or advance anything.

Keep one serialized live gate for the whole ordered stream, not one per action key. Positions are positive and increasing; gaps do not count as opportunities. A zero interval or limit disables grants. Encode and restore `revisit.Gate` with `encoding/json` and persist progress even when no read is granted. If saving fails, do not act; reconcile which snapshot was committed before continuing. On restart, resume from the latest trusted snapshot rather than starting a new budget. The gate cannot detect a stale valid snapshot or guarantee exactly-once effects: a crash after saving can leave a grant spent without a read. It does not inspect current conditions, update ordinary policy from fresh outcomes, or guarantee a periodic recheck will catch a brief opening.

## Keep choice, proposal and effect separate

For a resident selection your integration already prepared, `nous/resident` owns a validated request, percept and offer catalogue. `resident.ParsePolicyDocument(petition)` reads a sealed selection with `Instruction`, `Percept` and `Choices`; each choice has an exact `ID` and a description. A Go callback of type `localoracle.SelectPolicy` receives that document and should return exactly one offered ID or an error. Never turn an arbitrary generated string into a new action, verb or target. The host supplies those meanings.

Use `localoracle.NewSelectionOracle(choose)` for a trusted in-process callback. The adapter does not isolate code, roll back effects, forcibly stop arbitrary Go, or accept content-writing requests. A separate guest built on the same policy can use `localoracle.ServeSelectionOnce(ctx, input, output, choose)` with the framed guest protocol, but that helper by itself is not confinement. The local process provider described in `nous/resident/localoracle/README.md` requires a matching provisioned Windows confinement profile and executable identity; don't assume the in-process adapter provides it, or silently substitute one route for the other.

For a prepared `*resident.Attempt`, use `attempt.Propose(ctx, provider)`. Only submit via `attempt.Submit(ctx, channel)` on that runtime's submission channel if proposal status is `resident.StatusProposed` and no error occurred. A pending receipt says the submitted prayer was queued. It is not an event showing the choice was enacted. Check later world evidence for the result. An unoffered reply may give a stopped attempt; a callback error can leave it unknown. Preserve the original attempt and evidence rather than automatically invoking the provider again.

## Tell a provider answer from provider evidence

`nous/oracle` defines the `Oracle` interface and `Petition` / `Revelation` types. Its remote adapters need separate provider configuration and a compatible endpoint; importing one does not grant connectivity or credentials. When a configured adapter supplies an `ExchangeReceipt`, `oracle.AcceptAnswer(receipt, content, offeredIDs)` checks completion evidence and exact presence in the offered set. It does not make the answer correct, safe, or authorized in the world. `nous/seatbudget/meter.OpenMeter(dir,limitUSD)` configures a meter for an explicit account directory and decimal USD limit. Use `Totals` to distinguish settled from held nano-USD, and `Lookup(id)` to read an existing result without dispatching. `ErrUncertain` on a recorded reservation is not permission to call again. This store does not automatically cover every Oracle call and is not a provider invoice.

For recovery and inspection of resident work, keep `nous/resident/attemptstore` and `nous/resident/supervision` records distinct from witnessed system outcomes; see [managed work](inspect-managed-work.md). `nous/resident/execution` is a host integration layer, not a generic policy entry point. In the source, `nous/resident/execution/cmd/execution-linux-launcher/main_linux_amd64.go` is a Linux amd64 helper for `execution.RunLinuxRestricted`, not a CLI for choosing a resident action or a recommended standalone command. Use the appropriate host integration and its prerequisites; a helper binary alone does not establish a supported or confined launch.
