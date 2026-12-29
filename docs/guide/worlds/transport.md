# Settle prescribed atmospheric transport

Pay supplied dry-air and vapour fluxes across a grid, keeping fractional vapour carry when steps arrive in batches.

The package `github.com/origin-realm/origin/world/earth/weather/dyn` accounts for transport you specify. It is useful when your own flow generator or controller knows which faces should move mass, and you need a separately checkable inventory. It does not calculate the flows or run a weather model.

## Declare the opening and complete steps

Index cells longitude fastest, then south to north, then bottom to top. `NX`, `NY` and the length of `LayerPa` determine the cell count, up to 4,096. Give one `RowAreaM2` per latitude row, layer thicknesses in Pa, and optionally one `ActualLayerPa` per cell to override the layer thickness. The model initializes whole dry kg as area × pressure thickness ÷ 9.81 m/s², rounded to nearest with ties to even. Provide initial `VaporKG` in whole kg per cell, or leave it nil for dry-only settlement.

A `TransportStep` has 450 or 900 seconds and one entry per cell in each face array. `X` and `Y` in Pa·m²/s enter from west and south, and `W` in Pa/s points down. Longitude wraps; south-polar `Y` and surface `W` slots must be zero, and the north and top edges are closed. Incorrect dimensions, invalid faces, or a payment the donor cannot fund are errors. Do not interpret a refusal as zero flow.

## Check what survives a batch boundary

Save this as `transport.go` in an existing scratch directory and set `work` to that directory's absolute path. Both cells open at 32 dry kg and exchange 1 dry kg in each direction on every 450-second segment. One live session sees all 32 segments; the one-shot call pays the identical steps all at once.

```go
package main

import (
    "fmt"
    "log"

    "github.com/origin-realm/origin/world/earth/weather/dyn"
)

func main() {
    opening := dyn.TransportRequest{
        NX: 2, NY: 1, RowAreaM2: []float64{9.81}, LayerPa: []float64{32},
        VaporKG: []int64{24, 0},
    }
    step := dyn.TransportStep{
        Seconds: 450, X: []float64{9.81 / 450, 9.81 / 450},
        Y: []float64{0, 0}, W: []float64{0, 0},
    }
    session, err := dyn.NewTransportSession(opening)
    if err != nil {
        log.Fatal(err)
    }
    var steps []dyn.TransportStep
    for batch := 0; batch < 2; batch++ {
        for i := 0; i < 16; i++ {
            if _, err := session.Step(step); err != nil {
                log.Fatal(err)
            }
            steps = append(steps, step)
        }
    }
    live, err := session.Inventory()
    if err != nil {
        log.Fatal(err)
    }
    opening.Steps = steps
    oneShot, err := dyn.SettleTransport(opening)
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(live.Steps, live.DryKG, live.VaporKG, live.TotalVaporKG)
    fmt.Println(oneShot.Steps, oneShot.DryKG, oneShot.VaporKG, oneShot.TotalVaporKG)
}
```

From the source root in Bash:

```bash
go run -mod=readonly "$work/transport.go"
```

Expect identical lines: `32 [32 32] [13 11] 24`. Reopening from whole kilograms each step would leave `[24 0]` in this fixture: there is never a full kg of proportional vapour to pay without carry. Both totals are still 24 kg, so the total alone cannot detect the difference. `VaporRemainder` is a rounded display, not additional vapour or importable carry.

## Choose how to continue

- **One bounded request:** `SettleTransport` accepts at most 64 steps, returning a result only if the entire request succeeds. `RoundedToZero` gives face indices of nonzero inputs that paid zero kg.
- **A live stream:** `NewTransportSession` takes an opening with no steps. Call `Step` in order and `Inventory` for independent copies of the committed stocks. Do not copy the session or call it concurrently. A refused step leaves the session unchanged, but does not undo earlier successful steps. There is no 64-step session lifetime cap; a step fails before committing if exact carry cannot fit the arithmetic budget, even after exact reduction.
- **Restart from a trusted checkpoint:** use [a portable checkpoint](../../../world/earth/weather/dyn/TRANSPORT-SESSION.md#portable-checkpoints) to retain exact state across processes. Supply the same track ID. Keep your own input cursor: an older checkpoint may still be valid. The checkpoint is not a verified history or an inventory report.
- **Restart by replay:** retain the exact opening, ordered step source, implementation, and a durable committed step count. Reopen and replay only that committed prefix before applying anything new. Persist each next input before applying it; advance its durable cursor only on success. If a successful step's cursor write is uncertain, reconcile the recorded position and input before resuming. Do not submit that step again to the live session. Repeated identical inputs at different positions are different occurrences.
- **Restart several cases:** pass each original opening with only that case's confirmed prefix in `TransportRequest.Steps` to `ResumeTransportBatch`. Inspect `result.Cases[i].Err` before using its independent `Session`. Exact shared prefixes are settled once, and `ReplayAttempts` counts calls to `Step`, including refusals. A longer case never advances a shorter one. Equal whole inventories or matching suffixes are not sufficient to share replay.

For liquid pressure flow rather than supplied atmospheric faces, use [wet-graph transfers](climate-and-water.md). That package has a different state and carry contract.
