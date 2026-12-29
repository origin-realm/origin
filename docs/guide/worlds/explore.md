# Explore Earth and solar models

Choose a source tool or a Go library for comparing measured fields, settling a water ledger, or running a bounded physical model.

| I want to… | Start here | What I need |
| --- | --- | --- |
| Compare my temperature fields, or replay a saved decision | [Temperature comparisons](temperature-history.md) | Aligned CSVs for new measurements; no CSVs for the saved comparison |
| Open an Earth archive from climate inputs | [Climate input packs](earth-data.md) | A compatible base pack, or the source generator for a synthetic check; later archive families need additional matching packs |
| Feed prescribed flows in batches without losing vapour carry | [Prescribed transport](transport.md) | A finite grid, opening pressure and stocks, and complete ordered steps |
| Settle liquid and heat on my own wet graph | [Wet-graph transfers](climate-and-water.md) | Wet topology, liquid and floating loads, and sensible heat |
| Evolve the Sun, inspect model data, or use orbital light in my model | [Solar and orbital tools](solar.md) | Source and local Go; particular comparison workflows also require external materials |
| Decide what a replay or reference check establishes | [Calculation boundaries](model-boundaries.md) or [compare HS94 traces](model-boundaries.md#compare-two-short-hs94-runs) | The specific fixture, recipe, quantities, and reference being compared |

These tools do not need the resident CLI, a provider, or a running ORIGIN service. For story and rules worlds, start with [First run](../start/first-run.md) instead. A climate or stellar model is a research calculation on specified inputs, not a weather, climate, or eclipse forecast service.

## Use the local Go source

The minimum declared Go version is 1.23. The source root is the directory containing the `github.com/origin-realm/origin` module's `go.mod`. The examples here run from that root, with scratch code and outputs outside it. A command that imports a package compiles its dependency graph, not every world or tool. An offline build needs the Go toolchain and any necessary dependencies already available locally.

To use a package in your own module instead, place a new consumer folder next to your local ORIGIN source folder and use a local replacement. For example, if the source folder is named `origin`, the consumer's `go.mod` can be:

```go
module example.invalid/world-consumer

go 1.23

require github.com/origin-realm/origin v0.0.0

replace github.com/origin-realm/origin => ../origin
```

Save a standalone example as `main.go` in that consumer and run `go run -mod=readonly .` from there. The replacement is a filesystem path, not a version or service to fetch. For an offline run, set `GOWORK=off`, `GOTOOLCHAIN=local`, `GOPROXY=off`, and `GOSUMDB=off` in the chosen shell. If Go reports a missing dependency or a module graph that needs updating, resolve it in the consumer with the intended local inputs; do not switch source copies midway and treat the result as the same computation. Keep the applicable notices and data credits with any source or data you redistribute.
