# Hand off ORIGIN Go source offline

Use `origin-handoff` to hand someone the ORIGIN Go libraries they need without
sending the full source tree. If you are receiving a ZIP, start with [unpacking
and using the local source](#unpack-then-use-the-local-source). Authors who
already have an authorized ORIGIN source tree can point `replace` directly at
it; no ZIP or handoff tool is required.

| Profile | What the recipient can build |
| --- | --- |
| `host` | The root, `kernel`, `genesis`, `chronos`, and `proto/spec` libraries, including `kernel.NewHost` and `kernel.NewHostWithRealmBindings`. |
| `resident` | Everything in `host`, plus `installation`, the METRON world, and `installation/callbudget` for guarded handoff. The source root must already contain those libraries. |
| `research` | Everything in `host`, plus `worldpack/pack`, `worldpack/timeline`, `world/earth/grid`, and the `world/earth/model` types used by the grid library. |

## Pack from trusted source

Run these commands in the root of a clean, trusted `github.com/origin-realm/origin`
source tree. Use the release Go toolchain you intend the recipient to use (Go
1.23 or newer). Choose new output paths in existing ordinary local directories.
In PowerShell:

```powershell
$env:GOENV = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOWORK = 'off'
$env:GOPROXY = 'off'
$env:GONOPROXY = 'none'
$env:GOSUMDB = 'off'
$env:GOVCS = '*:off'
$env:GOFLAGS = '-p=1'
$env:CGO_ENABLED = '0'

go run ./cmd/origin-handoff pack -profile host -out D:/handoff/origin-host.zip
go run ./cmd/origin-handoff pack -profile resident -out D:/handoff/origin-resident.zip
go run ./cmd/origin-handoff pack -profile research -out D:/handoff/origin-research.zip

# Build the receiver tool separately, from trusted source.
go build -mod=readonly -trimpath -buildvcs=false -o D:/handoff/origin-handoff.exe ./cmd/origin-handoff
```

On Unix-like systems, export the same settings and use an output path without
`.exe` for the receiver tool. Use the platform's normal local path syntax.

The packer checks the selected production packages with the local `go list`
without module downloads, workspace, custom build tags, or CGO. A root `go.mod`
may list requirements for unrelated packages, but the selected graph must use
only the standard library and libraries in the original module. The packer
refuses module replacements and exclusions.

New `resident` packs use inventory format `origin-source-handoff/2`. The
producer and receiver enforce the same reviewed set of 15 production package
directories, including `installation/callbudget`, and the full call-budget
source set: `advance.go`, `handoff.go`, and `ledger.go`. Packing from a
source tree without that closure does not fall back to an earlier resident
bundle. The `host` and `research` profiles still produce
`origin-source-handoff/1` inventories.

The copy at `host/source/go.mod` is a new dependency-only module file, not a
byte-for-byte copy of the source root. It preserves the original `module` and
`go` directives and omits other directives, including requirements for CLI
packages outside the selected profile. It does not copy `go.sum` or change the
source root. The inventory records the original `go.mod` SHA-256, the reason
for the projection, and a separate file checksum for the generated `go.mod`.

The packer copies the selected Go files, the reviewed METRON embed when needed,
and the license and applicable notices. It does not carry tests, unrelated
projects, executables, or the handoff tool. The top-level `NOTICE.md` also
describes material from the full checkout that is not in these profiles.
This is not a complete ORIGIN source distribution. Captures are for the
recorded Go release, OS and architecture with default toolchain settings;
the ZIP does not carry the Go toolchain or verify a downstream build.

Give the recipient the ZIP for their target and access to a matching trusted
receiver, built or obtained separately. Keep **both** hashes printed by `pack`,
labeled `archive SHA-256` and `inventory SHA-256`, and give them to the recipient
through a trusted record separate from the ZIP. Record the clean source revision
separately if it is needed. Neither the tool nor those expected hashes should
be taken from the delivered ZIP. A pin matches bytes; it does not identify an
author, grant redistribution rights, or prove that the source is safe. Keep the
license and applicable notices with the source you use or redistribute.

## Unpack, then use the local source

Obtain the ZIP for your target, the matching trusted receiver, and both
expected hashes from a record independent of that ZIP. Do not calculate your
expected values from the received files. Use the Go release, OS and architecture
for which the archive was captured. The output directory must not exist yet;
its parent must already exist. Choose a destination other processes will not
change.

The current receiver accepts both inventory formats listed above. A `/1`
resident archive still works with its original pins for ordinary installation
use. A receiver that only supports `/1` cannot unpack a `/2` resident archive.

```powershell
D:/trusted/origin-handoff.exe unpack -archive D:/incoming/origin-resident.zip `
  -out D:/received/origin-dependency `
  -archive-sha256 '<archive hash from your trusted record>' `
  -inventory-sha256 '<inventory hash from your trusted record>'
if ($LASTEXITCODE -ne 0) { throw 'ORIGIN source handoff refused' }
```

The unpacker verifies both pins and every inventory path, size, mode and
checksum before publishing `host/source/go.mod`. The `/1` checks apply to
the listed files and required roots; they do not rederive the production
dependency graph. The `/2` resident format also checks its explicit package
and call-budget file requirements. These are structural checks, not a Go
build. The receiver does not run Go or code from the ZIP. Inspect the source
and rely on your normal source trust decision before invoking Go; keep the
received tree unchanged while using it.

With the same offline Go settings, you can build each profile directly from
`D:/received/origin-dependency/host/source`:

```powershell
go build -mod=readonly . ./kernel ./genesis ./chronos ./proto/spec
# For the resident profile only:
go build -mod=readonly ./installation ./kosmos/aions/metron
# For a resident inventory with format origin-source-handoff/2:
go build -mod=readonly ./installation/callbudget
# For the research profile only:
go build -mod=readonly ./worldpack/pack ./worldpack/timeline ./world/earth/grid ./world/earth/model
```

For an application in a separate module at `D:/received/consumer`, add these
directives to the application's own `go.mod`:

```go
require github.com/origin-realm/origin v0.0.0

replace github.com/origin-realm/origin => ../origin-dependency/host/source
```

`v0.0.0` is a local placeholder; the retained inventory hash identifies the
received bytes. Run `go build -mod=readonly .` from the consumer directory
with the same offline settings, leaving the received tree unchanged. Each independent main module
declares its own replacement; no `go.work` file is needed.

## Move a budgeted resident

Use a verified `resident` archive whose inventory says
`origin-source-handoff/2`, with the same `host/source` replacement in the
guarded consumer's own module. A `/1` resident archive is for ordinary
installation, not a guarded handoff. An ordinary install or `RunPlanned`
does not implicitly use this guard.

1. At a clean phase boundary, stop the original writer. Transfer the world and
   call-budget directories together. Give the recipient the latest
   `callbudget.Position` separately from both stores, together with any
   independently retained `WorkReceipt` values. Supply the same compatible
   compiled offer and the operator source or trusted executable separately.
   The ZIP supplies libraries, not the operator, installation state, or progress evidence.
2. At the receiving location, rebuild the same compiled binding and open the
   copied budget with `callbudget.Open(budgetPath, retainedPosition.Pin)`.
   Call `ledger.VerifyHandoff(ctx, binding, world, retainedPosition, receipts...)`
   before preparing any provider. The budget pin identifies the ledger;
   the retained position identifies the progress of both stores. Neither
   archive pin identifies a world or budget position.
3. With the matching position and ready synchronous providers keyed by resident
   `SelfID`, call
   `ledger.AdvanceFrom(ctx, binding, world, retainedPosition, providers, receipts...)`.
   After success, save the returned position to a new independent record. Keep
   only one active writer.

For a separately supplied operator generated with `resident-composition -guarded`,
set `$operator` to the trusted executable, `$offer` to its matching compiled
offer, `$restored` to the directory holding the copied `world/` and `budget/`,
and `$position` and `$nextPosition` to position paths outside both stores.
`$nextPosition` must not exist yet. Run:

```powershell
& $operator guard check -offer $offer -directory $restored -expect $position
if ($LASTEXITCODE -ne 0) { throw 'The restored position did not verify' }
& $operator guard advance -offer $offer -directory $restored -expect $position -save $nextPosition
if ($LASTEXITCODE -ne 0) { throw 'No confirmed successor position' }
```

When available, pass `-receipts` with the path to an independent JSON array of
`WorkReceipt` values on both commands. A newer trusted receipt can contradict
a restored pair, but cannot fill in a lost result or authorize another call.
If the evidence conflicts or a charged call has no verified local outcome,
retain both stores and the independent evidence. Do not reconstruct a position
from the restored pair or retry unresolved work. An earlier coherent pair and
its matching earlier position can still verify without newer evidence.

## Author and replay a research world

For a research handoff, unpack `origin-research.zip` with its own two pins.
Use the same `host/source` replacement path in your own module. Import
`github.com/origin-realm/origin/worldpack/pack` to define a `pack.World`,
`github.com/origin-realm/origin/worldpack/timeline` to commit and verify its
history, and `github.com/origin-realm/origin/world/earth/grid` to compare
temperatures with `grid.NewIndexedBands`. The report uses `model.Band` values
from `github.com/origin-realm/origin/world/earth/model`. Run your own program
from your module with `go run -mod=readonly .` under the offline settings
above. Keep your observations, program and timeline directories outside the
received source directory.

To run an existing comparison without the full ORIGIN tree, see
[Build an independent consumer offline](../temperature-history/README.md#build-an-independent-consumer-offline).
Get that command's three Go files separately from the library ZIP. Then build
the command in its own module against the extracted source and use your own
authorized temperature exports.

The research profile is source for these libraries, not an installation,
an executable world runner, or a data distribution. It contains no sample
worlds, METRON files, observations, or native histories. Supply your own
authorized inputs and implement deterministic world rules before asking the
timeline to replay them. The profile does not give any CLI authority to
execute arbitrary world packages as trusted authors.
