# Settle liquid on a wet graph

Compute requested pressure flow, paid liquid and carried sensible heat on a supplied wet graph without running a globe.

## Bring a graph, not just a land mask

Use `github.com/origin-realm/origin/world/earth/ocean/free_surface`. A `Node` represents a wet component with area in m², a reference load in kg, a basin, and an open-ocean flag. A `Face` identifies two open nodes in the same basin, shared wet length and centre separation in metres. Positive flow follows `From` to `To`. A documented subgrid channel also requires a channel evidence ID, sill wet depth and a bound topology digest. The solver rejects invalid graph structure; it does not prove a real strait exists.

Supply `NodeState` values in graph order: liquid and actual floating load in whole kg and sensible heat relative to 273.15 K. `SensibleAtTemperature` converts liquid kg and absolute mK to the signed wide-joule representation. Fixed ice or snow is not floating load. The opening head relative to the caller's reference is `(LiquidKg + FloatingKg - ReferenceLoadKg) / (1000 * AreaM2)` metres. Choosing a reference does not create water.

## Check a transfer

This two-box experiment adds floating load on one box. It binds a synthetic, ordinary edge, so the topology digest is empty; for a real verified graph use the independently retained manifest SHA-256. Save as `wet-pressure.go` in a scratch directory and set `work` to its absolute path.

```go
package main

import (
    "fmt"
    "log"

    surface "github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

func main() {
    const a, b = 100_000_000, 200_000_000
    const stockA, stockB = 50_000 * a, 50_000 * b
    nodes := []surface.Node{
        {AreaM2: a, ReferenceLoadKg: stockA, OpenOcean: true},
        {AreaM2: b, ReferenceLoadKg: stockB, OpenOcean: true},
    }
    faces := []surface.Face{{From: 0, To: 1, WetLengthM: 10_000, DistanceM: 20_000}}
    solve, err := surface.NewBoundWithTightPressure(nodes, faces, "")
    if err != nil {
        log.Fatal(err)
    }
    heat, err := surface.SensibleAtTemperature(stockA, 274_150)
    if err != nil {
        log.Fatal(err)
    }
    opening, err := solve.InitialState([]surface.NodeState{
        {LiquidKg: stockA, FloatingKg: 2_000_000_000, LiquidSensibleJ: heat},
        {LiquidKg: stockB},
    })
    if err != nil {
        log.Fatal(err)
    }
    result, err := solve.Step(opening, 10_800)
    if err != nil {
        log.Fatal(err)
    }
    paid := result.Faces[0]
    fmt.Println(paid.RequestedVolumeM3PerS, paid.LiquidKg, paid.LiquidSensibleJ.BigInt())
    fmt.Println(result.State.Nodes[0].LiquidKg + result.State.Nodes[1].LiquidKg)
}
```

From the source root in Bash:

```bash
go run -mod=readonly "$work/wet-pressure.go"
```

Expect a positive requested m³/s, positive paid kg and positive carried J; the two liquid stocks sum to `15000000000000` kg after the step. Check donor and receiver deltas against the **paid** kg, not against the unrounded pressure request. Capacity-denied demand is not carried forward. When a pressure solve or settlement fails, keep the prior state and resolve the inputs rather than making a new opening from a partial reading.

## Keep the right state

Pass `Result.State` to the next `Step` with the same graph, face order, and recipe. Retain its `GraphSHA256`, node stocks, wide joules, and signed `FaceRemainderKg` at full precision. Do not rerun `InitialState` between segments or count the remainder as liquid. This returned state is usable for continuing its matching solver; the similarly named vapour diagnostic in [prescribed transport](transport.md) is not.

If you couple your own inflows or outflows to the graph, account for them separately from inter-node payments. Donors cannot fund outgoing liquid with liquid arriving in the same step. Inspect `DonorLimitedKg`, applied versus requested volume, and head residuals before using the result downstream. The fixed-layer, overdamped solve is not tide, circulation, a surveyed navigation graph, or observed sea level. A tight numerical solve does not remove discretization error or certify the coast.

## Compare freezing thresholds on the same column

To isolate a phase-change assumption, call `dynamicsea.Equilibrate` twice with the same opening and limits. Import `dynamicsea` from `github.com/origin-realm/origin/world/earth/heat/dynamicsea` and `wetstep` from `github.com/origin-realm/origin/world/earth/ocean/wetstep`. The fixed `wetstep.SalineFreezingMK` is 271,350 mK; for the alternate, supply an independently determined in-situ freezing point in integer mK. This call does not calculate that point from salinity or pressure.

For the reference case, open with 50,000 kg of liquid at 271,300 mK and no ice. Set `dynamicsea.Column.LiquidSensibleJ` with `surface.SensibleAtTemperature(50_000, 271_300)` after checking its error, using the free-surface package above. With `column` set to that opening, use this in a function returning `(int64, error)`:

```go
limits := dynamicsea.PhaseLimits{FreezeKg: 50_000}
fixed, err := dynamicsea.Equilibrate(column, wetstep.SalineFreezingMK, limits)
if err != nil {
    return 0, err
}
local, err := dynamicsea.Equilibrate(column, 271_231, limits)
if err != nil {
    return 0, err
}
return local.FrozenKg - fixed.FrozenKg, nil
```

The fixture's fixed threshold freezes 30 kg; the 271,231 mK alternative freezes none, so the difference is −30 kg. The alternate input is a TEOS-10 in-situ surface reference at 35.16504 g/kg Absolute Salinity, 0 dbar sea pressure, and zero dissolved air saturation; it is not a default for other sites. No melt is allowed in the fixture. Use the original opening both times, not the first run's result. Equal masses can simply reflect identical limits; these are modeled settlements, not observations, and neither call changes an archive's recipe.
