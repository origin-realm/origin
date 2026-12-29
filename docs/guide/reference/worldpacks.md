# Use native Go world packs

Choose the Go package that supplies the rule, check, or history operation you need without installing the world executable.

## Choose a layer before importing

A compiled catalogue entry, a Go world implementation, and a sealed Realm declaration are different things:

- The [installed catalogue](worlds.md) routes an executable's CLI and loopback requests to trusted Go adapters in `cmd/origin-world/packs/`. A directory or exported function under `worldpack/` does not create a catalogue entry.
- A Go pack is source you may use in your own program. Start from [Use ORIGIN from Go](../libraries/use-go.md) with a complete, matching source copy and the dependencies your imports need. The module path `github.com/origin-realm/origin` is an import identifier. Neither the binary nor a catalogue entry is a standalone SDK or a downloadable dependency promise. The keeper-file helper under `worldpack/bellquay/internal/` is internal to Bellquay; use the exported pack operations instead.
- A `world.json` declaration adds display and control metadata to a trusted Go adapter; it does not implement its law. An `aion.json` is a sealed Realm declaration for a host with matching contracts. [Check an Aion declaration](../rules/prepare-a-worldpack.md) before selecting a host; adding a JSON file beside the binary does not install a world.

## Describe and test a deterministic world

The packages below use the import prefix `github.com/origin-realm/origin/`.

- **`worldpack/pack`** defines `World`, `Control` and `Metric`. Supply `Initial`, `Advance(step, previous, input)`, `Change(at, previous, change)` and `View`. State is UTF-8 JSON; the last two byte slices passed to a rule are the previous state and its input or change object. `LoadDeclaration(dir, base)` or `LoadInlineDeclaration(raw, base)` validates and overlays metadata onto the Go implementation. A control with `AtStart` can change only on a step-zero fork; use `AllowsFork` and `AllowsInput` at your request boundary. Validate in the rule too: a replay uses the deterministic callbacks, not that request boundary. Do not ask a live provider or read changing files from a replay callback. For the smallest end-to-end author loop, use [Build a local Go world](../rules/build-a-go-world.md).
- **`worldpack/timeline`** writes and re-executes native whole-step journals. For an ordinary adapter, pass `w.Rule()` to `timeline.Run(dir, rule, until)` to create or advance and to `timeline.Verify(dir, rule)` to read; `until` is an absolute step. `timeline.Branch(src, dst, rule, at, change)` takes a fresh child path and an explicit cut. A returned `History` has `States` indexed from genesis at zero, `Events`, and a verified prefix `Digest`. Use the adapter's `View` for public values rather than publishing internal state buffers. Keep the matching rule source and any fixed inputs with the history. This API does not reconstruct provider replies or automatically choose a legacy reader. See [Journal formats and migration](../histories/migrate-and-replay.md) if the format or rule is unknown.
- **`worldpack/exam`** supplies a bounded authoring check, not a deployment gate. Call `exam.World(dir, w, exam.Walk)` with an empty scratch directory and a trusted `pack.World` with at least two steps. It writes separate trial journals, compares uninterrupted and resumed runs, checks declared observables and conservation, and tries admitted edits without changing the original trial. `Walk` is 20 and `Short` is 4; the walk stops at the world's limit if sooner. In a separate source check, `exam.Swallowed(ctx, packageDir, env, skip...)` uses `go list` and type-checks to flag certain discarded errors. Retain the diagnostic and fix the rule; neither check proves later steps, every failure path, or scientific validity.

## Run a sensory trial without the CLI

The installed `sensory` world fixes the habitat and exposes two policies. The Go pack lets you choose a scenario, receptor condition, motor and adaptation settings, and seed. In the module you set up in [Use ORIGIN from Go](../libraries/use-go.md), put this in `main.go` and run `go run -mod=readonly .` with the same dependency settings. It requires no provider account or input data pack.

```go
package main

import (
    "context"
    "fmt"
    "log"

    "github.com/origin-realm/origin/worldpack/sensory"
)

func main() {
    config, err := sensory.NewConfig(
        sensory.ScenarioShifting, sensory.PolicyAdaptive,
        sensory.SensorIntact, true, true, sensory.DefaultEntropySeed,
    )
    if err != nil {
        log.Fatal(err)
    }
    execution, err := sensory.PlanFor(config)
    if err != nil {
        log.Fatal(err)
    }
    trial, err := sensory.SimulatePrefix(context.Background(), execution, 3)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Printf("receipts=%d actions=%v\n", len(trial.Receipts), trial.Actions)
}
```

Expect three receipts and three action IDs, not a directory you can reopen as an installed history. `Trial.State` and `Trial.Summary` keep displacement, substrate uptake, energy and survival separate. For a controlled variant, change one config input for a fresh run, or supply a deliberate `Field` to `PlanWithField` and retain that field with the comparison. Treat `NewConfig` or planning errors as invalid setup, not a performance result. The habitats are authored scenarios, not measured biology. Use the [standalone Cell host](../tools/hosts.md) when you need its persistent run and verify commands.

## Reuse an authored rule or a review operation

| Job | Go entry point and boundary |
| --- | --- |
| Drive the Catchment comparison from Go | In `worldpack/catchment`, call `NewExperimentConfig(profile, policy)`, then `StartExperiment(config)`; `Advance(ctx, step, nil)` returns a receipt for the resident's ordinary decision. A non-nil `*Intervention` is an external choice and can produce a separate intervention witness. This is not the standalone host's configurable rain schedule or a CLI history store. |
| Read Bellquay's public duty result | In `worldpack/bellquay`, call `Preview(choices)` with ordered choice IDs (such as `ren-claim-low`). It returns a public `Notice`; it does not open a keeper's saved seat. For private turns and exact head matching, use the [private-shift workflow](../tools/private-shift.md). |
| Use Cistern or Tidewatch rules in another program | `worldpack/cistern` supplies `ChoiceOrder`, `PrayerFor` and `Adjust`; a real host still enforces admission and state bounds. `worldpack/tidewatch.Tide(previous)` and `Stage(previous, next)` are the small authored tide calculation, not the `tidewatch-operator` admission or phase workflow. |
| Exercise a supervised admission and corrected memory | `worldpack/reservoir.Hosted()` supplies the authored hosted Realm and `Config()` supplies an offline admission fixture. Use those with `supervision.Open(directory, hosted, config)`, in `nous/resident/supervision`, and the deterministic `reservoir.Provider` through the supervisor. `CorrectAfterFirstPhase(host)` records the evidence-backed correction without rewriting the original episode. The sealed guest claim is admitted under the destination policy, not independent verification of a source history. This is not interchangeable with the installed Cistern or tide calculation. See [World operators](../tools/world-operators.md) for the supervised command. |
| Cite exact lines from an existing unified patch | `worldpack/patchreview.Parse(text)` reads declared old/new coordinates. For evidence, use `Verify(text, originals)` with a `map[Labels]Sources`: the exact old and new labels map to the independently acquired `Before` and `After` texts. Pass the full expected changed-file set; constructing it from the patch defeats omission checking. On success, inspect `Patch.Files`, `Hunks`, and `Lines` (`OldLine` or `NewLine` 0 means absent). Verification refuses a bad coordinate or a changed unshown gap; it never follows a patch path, applies a change or verifies authorship. Displayed edit rows are not a byte check of LF versus CRLF. |
| Read a work ledger | `worldpack/oh.NewLedger(dir, checks...)` and `Ledger.Replay()` read the matching Oh record; `worldpack/oh/rules` defines its deterministic bookkeeping. `worldpack/oh/resident` adds stores such as `FileKeptMaterial` and `ReadKeptMaterial`; `worldpack/oh/resident/countercheck` checks named bounded reports, not general-purpose submissions. Keep the correct volume and check registry. Use [Oh](../tools/oh.md) instead when you need the operator's seat, claim, review or portable-bundle workflow. |

## Prepare exact Realm additions for a fresh run

Use `worldpack/realm` if you already have a base Realm, a complete package closure, and the expected identities obtained separately. It does not resolve a package name over the network.

1. Call `realm.Capture` with a `CaptureInput` containing the base `PinnedBytes{Bytes, SHA256}` and each `PackageInput{Statement, ExpectedID}`. Preserve the original bytes and acquire the pins independently rather than reading them from the statement you are checking.
2. Call `realm.Resolve(captured, want, host)` with `Expectations{RootPackage, Realm}` and your `*kernel.Host`, whose bindings must admit the base and the result. The `origin-realm-additions/1` format permits new components, archetypes and initial entities. It does not replace laws, drivers or existing declarations. Save `CanonicalReceipt()` and its seal alongside the admitted `Scripture()`; the receipt is provenance, not runtime authority.
3. To launch, call `resolved.BeginFresh` with a `FreshRequest` naming an absent `Directory`, exact `Run` and declared `Resident`, and the independently pinned `ExpectedExecutable` digest. Close the returned `FreshRun` when done; it owns a live journal. Preserve the carrier and the launch receipt. `ValidateCarrier` takes a separately supplied `CarrierExpectation`; it is a validation check, not an in-place update to a running history.

An identity mismatch calls for finding the matching package or host, not editing a receipt or redirecting the request to an existing save. This path neither changes the compiled catalogue nor installs a plug-in.
