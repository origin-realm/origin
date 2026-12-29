# Resident composition and source handoff

Run two separately supplied resident offers in one local operator, or deliver only the Go libraries another project needs.

## Compose separate authors locally

Use Go 1.23 or newer. Start in the trusted source root with `installation/` and `tools/resident-composition/`. For these Bash examples, set `workspace` to a new absolute path outside the source tree; its parent must already exist. The settings prevent module downloads and use the local toolchain. Workspace generation and plan explanation do not open native journals. Use Windows or non-Android Linux with a filesystem that supports native journal ownership for the operator's `verify`, `run`, `inspect`, and `guard` examples.

```bash
export GOENV=off GOTOOLCHAIN=local GOWORK=off GOPROXY=off
export GONOPROXY=none GOSUMDB=off GOVCS='*:off' GOFLAGS=-p=1 CGO_ENABLED=0
source_root="$(pwd)"
: "${workspace:?Set workspace to an absolute path that does not exist}"
go run ./tools/resident-composition -source "$source_root" -destination "$workspace"
```

To try the optional guard below, add `-guarded` when generating a **new** workspace. The source selected with `-source` must contain `installation/callbudget` with the position API. If you received only the library ZIP, obtain a trusted composer separately and pass the extracted `host/source` directory to its `-source` argument.

The generator writes `author-a/`, `author-b/`, `operator/`, and an empty `cache/`. It prints `Workspace:`, `Operator module:` and `Empty module cache:` with their actual paths. Each author has a separate module; the operator's imports and explicit Go replacements decide what it can run. For paths on one volume, replacements are relative to each module. Keep that layout if moving the workspace and source together; across volumes the ORIGIN replacement is absolute and must be adjusted if its source moves.

From the operator directory, run the supplied check:

```bash
export GOMODCACHE="$workspace/cache"
cd "$workspace/operator"
go run . verify -source "$source_root" -directory "$workspace/verification"
```

This verifies where Go resolves the original source and the two author imports. It runs each author alone and then both together, verifying cold continuation across processes and that repeating the same cut does not advance. Expect separate reports for `author-a`, `author-b`, and `combined` at phases 1 and 2, and `Uncompiled late offer refused; no installation was created.` Field Notebook observes; Intervention Lab prepares an unused sample and then measures `X=0`. The check verifies observed lab state and granted verbs, not just the authors' own report text. These are supplied offline examples; they do not exercise the final research-report phase or establish third-party authorship.

## Operate, or replace an offer

Run these Bash commands from the generated operator with fresh paths. In this example `$workspace` remains the absolute path from above; the cut files are siblings of the dedicated installation directory, not inside it. For rollback checks across machines, keep independent copies of those cuts as well.

```bash
go run . explain -plan plans/combined.json &&
go run . run -plan plans/combined.json -directory "$workspace/installation" \
  -cut 1 -save "$workspace/cut-one.json" &&
go run . run -plan plans/combined.json -directory "$workspace/installation" \
  -cut 2 -expect "$workspace/cut-one.json" -save "$workspace/cut-two.json" &&
go run . inspect -plan plans/combined.json -directory "$workspace/installation"
```

Confirm the same `manifest_digest` in run and inspection and `completed_phases: 2` on both domains after the second run. If a run or save fails, don't proceed to the next command; inspect the existing store first. Ordinary runs do not count provider entries.

To accept another author, obtain a trusted module that exports `Offer() installation.InstallationOffer`. In the **operator's** `go.mod`, replace the old author's requirement and replacement with the new module path and local root; in `main.go` change the corresponding author import and registration. The author's Go replacement alone does not affect the operator's build. Write a new plan using the offer's exact supported tuple and phase limit. Start with `explain` and use a fresh installation directory. `verify` is for the supplied two authors, not proof that your replacement's policy works.

## Exercise a guarded handoff

Use an operator generated with `-guarded`. Set `positions` to an existing writable directory independent of both stores and not subject to the same rollback. Run the following from `operator/`, stopping at any failed command. Keep any existing P0/P1/P2 files; use new paths for a separate experiment.

```bash
store="$workspace/guarded-assay"
: "${positions:?Set positions to the independently retained directory}"
go run . guard init -offer assay -directory "$store" -save "$positions/P0.json" &&
go run . guard advance -offer assay -directory "$store" \
  -expect "$positions/P0.json" -save "$positions/P1.json" &&
go run . guard advance -offer assay -directory "$store" \
  -expect "$positions/P1.json" -save "$positions/P2.json" &&
go run . guard check -offer assay -directory "$store" -expect "$positions/P2.json" -lab
```

`init` creates `world/` and `budget/`, records zero `charged_calls` and saves P0 before invoking any provider. The example limit is six entries for two phases. At P2, the `assay` example has a measurement in `verified_lab.measurements`. `check` never advances; `-lab` is an explicit trusted local read of the laboratory state. `notebook` is the other compiled offer, not an interchangeable provider for an existing `assay` store.

To test a handoff, stop after P1 and copy both directories to the receiving store with no active writer. Run `guard check` there with the independent P1, then `guard advance` there with P1 to a **new** P2 output. Supply `-receipts` on both commands if you have a separately retained JSON array of `WorkReceipt` values. Transfer the compatible operator separately from both stores. An empty output file or a refused check is not permission to send again; see [the guarded recovery boundary](installation-and-callbudget.md#move-and-resume-with-a-retained-position).

## Send source with the right profile

Use `origin-handoff` to select a set of packages for an offline Go dependency. If an authorized source tree is already local, a `replace` pointing to it is enough; do not make an archive just to satisfy the example.

| Profile | Use it for | Inventory |
| --- | --- | --- |
| `host` | Core root, `kernel`, `genesis`, `chronos` and `proto/spec` for a compiled Go host | `origin-source-handoff/1` |
| `resident` | The host libraries plus `installation`, METRON and the call-budget packages | New captures use `origin-source-handoff/2`. Earlier `/1` resident archives can be unpacked with their original pins for ordinary installation, not guarded continuation. |
| `research` | The host libraries plus `worldpack/pack`, `worldpack/timeline`, `world/earth/grid` and `world/earth/model` | `origin-source-handoff/1` |

The selected graph is for the recorded toolchain, OS and architecture without custom build tags or CGO. The archive does not carry the toolchain, the world CLI, the composer, executables, a native history or a dataset. None of the three profiles aims to export the full Bridge/authority/effect stack. For a guarded move, the `resident` source alone does not carry the world, budget, retained position, provider or operator.

From the trusted module root, with the offline settings above, set `archive` to a new absolute ZIP path and `receiver` to a new absolute binary path in existing directories. This Bash example packs the resident profile and builds a separate receiver. On Windows use the corresponding executable filename ending in `.exe`.

```bash
go run ./cmd/origin-handoff pack -profile resident -out "$archive"
go build -mod=readonly -trimpath -buildvcs=false -o "$receiver" ./cmd/origin-handoff
```

Record both stdout pins, labeled `archive SHA-256` and `inventory SHA-256`. Give the receiver the two pins from a trusted record independent of the ZIP, and a trusted copy of the receiver tool compatible with that inventory. An older receiver that understands only `/1` cannot unpack `/2`. Retain notices and provenance; if the revision matters, record it separately. Byte pins identify the delivered files, not their author, execution safety, or redistribution rights.

## Verify and use the received module

Use the matching Go/toolchain target. In Bash set `receiver` and `archive` to the local executable and ZIP, `received` to a new absolute directory whose parent exists, and `archive_sha` and `inventory_sha` to the expected 64-digit hex pins from the independent record.

```bash
"$receiver" unpack -archive "$archive" -out "$received" \
  -archive-sha256 "$archive_sha" -inventory-sha256 "$inventory_sha"
```

On success, inspect `host/inventory.json` and the `host/source/go.mod` in the output. A pin mismatch or unsupported inventory exits nonzero; get the correct ZIP, pins or compatible receiver rather than calculating new expected pins from the received archive. Unpack verifies structure and file content without taking native world journal ownership; it does not run or build the incoming source. The output `go.mod` is a projection for this dependency graph, not a copy of the full checkout's file. It keeps the original Go module identifier.

In the consumer's separate module, add these directives to its own `go.mod`. The sample path assumes the consumer is a sibling of `origin-dependency`, the name chosen here for the extracted output directory. Adjust it to point exactly at `host/source`.

```go
require github.com/origin-realm/origin v0.0.0

replace github.com/origin-realm/origin => ../origin-dependency/host/source
```

`v0.0.0` is a local placeholder, not a released version or a URL to fetch. Build your existing consumer with `go build -mod=readonly .` under offline settings and keep the received tree unchanged. Select libraries that are present in your profile. For instance, research consumers can implement a deterministic `pack.World`, use `timeline` for their own history, and call `grid.NewIndexedBands` with their own inputs. A calculation using `grid.NewIndexedBands` does not need native journal ownership; writing or verifying a persistent `timeline` does. Unpacking the source and building a consumer do not establish that its journal operations work on the target. A profile is not a runnable world package or a permission to load arbitrary authored code.
