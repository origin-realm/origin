# Use ORIGIN from Go

Build a program in your own Go module against a source copy, then choose an API that fits the job without installing the world command.

## Start from an ORIGIN source root

Use the directory containing `go.mod` in a complete source checkout or unpacked full source archive. Use that full tree for the `seshat/nearest` import check below.

If you already received and verified a [Host source handoff](../../../cmd/origin-handoff/README.md), use its `host/source` as a partial source root. It contains `chronos` for the [closed-log example](archive-records.md), not `seshat/nearest`. A Research handoff also contains the grid and its model types, but not `seshat/nearest`. The handoff is separate from the full source archive.

Both source forms declare the module `github.com/origin-realm/origin`. The path is an import identifier, not a promise that Go can download it. A binary-only installation is not a Go module.

Install a local Go toolchain before working offline. The source and the example below declare `go 1.23` as a minimum; for the release's reference toolchain see the [source setup](../../../README.md#first-five-minutes-make-a-history-and-check-it). Make a new directory for your project outside the source copy. In this example it is next to the full source directory named `origin`.

In your project create `go.mod`:

```go
module example.invalid/record-tools

go 1.23

require github.com/origin-realm/origin v0.0.0

replace github.com/origin-realm/origin => ../origin
```

The placeholder version `v0.0.0` is not downloaded with this replacement. Pin or retain the actual source revision or verified source artifact separately: the replacement itself does not identify its contents.

For a verified Host handoff, change the replacement to the path to its `host/source` directory, relative to your own `go.mod`. For example, if `received` is next to your project, use `replace github.com/origin-realm/origin => ../received/host/source`. Then go straight to the [closed-log example](archive-records.md) and skip the import check below.

With the full source tree you can use the [closed-log example](archive-records.md), or put this smaller import check in `main.go`:

```go
package main

import (
    "fmt"
    "math"

    "github.com/origin-realm/origin/seshat/nearest"
)

func main() {
    for _, x := range []float64{-0.125, 0.125, 0.5} {
        fmt.Printf("%016x %016x\n", math.Float64bits(x), math.Float64bits(nearest.Log1p(x)))
    }
}
```

Run from your project directory, choosing one shell.

PowerShell:

```powershell
$env:GOWORK = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
go run -mod=readonly .
if ($LASTEXITCODE -ne 0) { throw 'Go import check failed' }
```

Bash:

```bash
GOWORK=off GOTOOLCHAIN=local GOPROXY=off go run -mod=readonly .
```

Compare the words, not the rendering of a decimal. These are the three input/result pairs for this check:

```text
bfc0000000000000 bfc1178e8227e47c
3fc0000000000000 3fbe27076e2af2e6
3fe0000000000000 3fd9f323ecbf984c
```

## Check the offline boundary

- `GOWORK=off` avoids a surrounding workspace selecting different modules. `GOTOOLCHAIN=local` uses the installed Go toolchain. `GOPROXY=off` prevents resolving missing modules through a proxy, and `-mod=readonly` keeps this a check of the existing module configuration.
- With the full source tree, use the import check above or the closed-log program. With a verified Host handoff, use only the closed-log program here, under the same offline settings. For an isolated check, point `GOMODCACHE` at a new empty absolute directory before running each program. Compare the three binary64 word pairs if you ran the import check. If you archived a log, check that decompressing it reproduces the original log bytes. These examples need no model credentials, world data bundle, ORIGIN command, or scientific reference corpus. Go builds the imported graph, not every package in the source tree.
- The root module also declares `go.starlark.net` and `golang.org/x/sys`. Other packages and operations such as `go mod tidy` or testing the entire source tree can need additional files or modules. Before taking another import offline, prepare its actual build graph, toolchain, platform and any required embedded files; test it with the intended configuration. If a dependency is missing, use an already provisioned module cache or a supplied local Go module proxy with its supplied checksums. Do not expect a local ORIGIN replacement to supply unrelated modules.
- To use a supplied local module proxy *instead of* a source replacement, use its exact supplied module version and checksum information, omit the replacement, and point `GOPROXY` at that local file proxy with no network fallback. This is a different distribution method; without those supplied files, stick to the source-copy route above.

If Go says the replacement is missing, check the module file relative to your own `go.mod`, not the console's working directory before you entered the project. If it cannot find a package or dependency, check that your source contains it, that it is not under `internal`, and that the package's target-specific build requirements are met. Use `go list -mod=readonly -deps .` under the same environment to inspect the graph after you have selected an import.

## Choose the boundary you want to keep

- [Exact numbers](exact-numbers.md): import the numerical package, not a world, for sensitive binary64 operations or integer accounting with carry.
- [Archive records](archive-records.md): carry closed log bytes in gzip. Use native inspection only when the input really is a supported ORIGIN journal.
- [Check a bounded experiment](bounded-experiments.md): check a counter-machine certificate, examine exact discrete measurements, or analyze aligned traces. These are task-specific source tools, not interchangeable solvers.
- [Learn from witnessed outcomes](recall-and-policy.md): compare judgments over your own boolean encounter history without a model, or learn where model selection and world execution separate.
- [Drive a Go host](runtime-and-host.md) and [inspect managed work](inspect-managed-work.md): use these when you own the integration and can match its world rules, identities and recorded state.

An importable path is not a compatibility guarantee. Pin source and verify the API, format and behavior that your program depends on. When redistributing source, preserve `LICENSE` and `NOTICE.md`, including the applicable CORE-MATH license at `seshat/nearest/internal/crmath/LICENSE` if you redistribute that code.
