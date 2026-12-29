# Compute pressure transfer on your own wet graph

Use the [free-surface library](surface.go) to compute the requested pressure
flux, the liquid each donor actually pays, and the sensible heat it carries.
It is a fixed-layer, overdamped approximation, not circulation, tides,
observed sea level, or a way to infer an ocean connection from a grid mask.
It works on an independently certified wet graph without a climate pack or
a running Earth archive.

## Bring a wet graph and an opening ledger

- Each `Node` is one wet component. Supply its `AreaM2`, reference total
  load `ReferenceLoadKg`, `Basin`, and `OpenOcean` flag. The reference is
  chosen by the caller: no stock is synthesized or recentered by the solver.
  At freshwater-equivalent density 1,000 kg/m^3, the opening head in m is
  `(LiquidKg + FloatingKg - ReferenceLoadKg) / (1000 * AreaM2)`.
  Fixed ice and snow do not count as the actual buoyant load.
- Each `Face` has zero-based `From` and `To` node indices, actual shared wet
  length `WetLengthM` and centre separation `DistanceM` in metres. Endpoints
  must be open and in the same basin. A documented subgrid channel needs
  `ChannelEvidenceID`, `SillWetDepthM` and a topology manifest SHA; its depth
  is capped at 50 m. Other edges use the 50 m effective depth. Order and
  orientation matter: a positive result flows from `From` to `To`.
  The constructor rejects duplicate faces, invalid dimensions or crossings
  to closed/different-basin nodes. It does not verify the survey behind a
  declared connection; the file host does not read the topology manifest. Check
  the graph against that independent manifest before passing its digest.
  Do not invent an edge. With wet length L, centre distance D, and effective
  depth H, the model uses G = (9.80665 * H^2 / 0.0003) * (L/D) in m^2/s.
  The drag coefficient is a fixed model assumption, not a local calibration.
- Supply each node's opening liquid and floating load in whole kg of
  freshwater equivalent, after any separately booked mass change,
  and sensible energy relative to liquid at 273.15 K. Use
  `SensibleAtTemperature` to calculate it from liquid kg and absolute
  temperature in mK (4089.75 J/(kg K), rounded toward zero in signed J).
  The reference is not total latent energy. A dry donor cannot pay liquid;
  incoming liquid during this same step cannot replenish its spending power.

### Run one step from a file

This small host reads your own inputs, calls the shipping API, and prints
a `Result` as JSON. Use a [local Go consumer module](../../../../docs/soliii-sdk.md#build-the-consumer-offline)
with the same ORIGIN source and save the program as `main.go`. Run
`go run . my-wet-graph.json > transfer.json`. The JSON must provide
`topology_sha256` (the exact wet-topology manifest SHA-256 in lowercase hex),
a positive integer `seconds`, `nodes` and `faces` arrays with the Go field
names above, and an `opening` array in node order. Each opening record
specifies `liquid_kg`, `floating_kg` (omit for zero), and `temperature_mk`
(required for positive liquid mass). This is a **new** step with zero carry
and explicit tight numerics, not an archive reader.

```go
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	surface "github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

func step(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	var job struct {
		TopologySHA256 string         `json:"topology_sha256"`
		Seconds        int64          `json:"seconds"`
		Nodes          []surface.Node `json:"nodes"`
		Faces          []surface.Face `json:"faces"`
		Opening        []struct {
			LiquidKg      *int64 `json:"liquid_kg"`
			FloatingKg    int64  `json:"floating_kg"`
			TemperatureMK *int64 `json:"temperature_mk"`
		} `json:"opening"`
	}
	input := json.NewDecoder(file)
	input.DisallowUnknownFields()
	if err := input.Decode(&job); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := input.Decode(&extra); err != io.EOF {
		return fmt.Errorf("provide exactly one wet-graph job")
	}
	if len(job.TopologySHA256) != 64 || job.TopologySHA256 != strings.ToLower(job.TopologySHA256) {
		return fmt.Errorf("supply the lowercase hexadecimal topology SHA-256")
	}
	if job.Seconds <= 0 || len(job.Opening) != len(job.Nodes) {
		return fmt.Errorf("need a positive step and one opening per node")
	}

	solver, err := surface.NewBoundWithTightPressure(job.Nodes, job.Faces, job.TopologySHA256)
	if err != nil {
		return err
	}
	stocks := make([]surface.NodeState, len(job.Opening))
	for i, source := range job.Opening {
		if source.LiquidKg == nil || (*source.LiquidKg > 0 && source.TemperatureMK == nil) {
			return fmt.Errorf("node %d: supply liquid_kg and temperature_mk if liquid is present", i)
		}
		temp := int64(surface.SensibleReferenceMK)
		if source.TemperatureMK != nil {
			temp = *source.TemperatureMK
		}
		energy, err := surface.SensibleAtTemperature(*source.LiquidKg, temp)
		if err != nil {
			return fmt.Errorf("node %d: %w", i, err)
		}
		stocks[i] = surface.NodeState{
			LiquidKg: *source.LiquidKg, FloatingKg: source.FloatingKg, LiquidSensibleJ: energy,
		}
	}
	opening, err := solver.InitialState(stocks)
	if err != nil {
		return err
	}
	result, err := solver.Step(opening, job.Seconds)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: wet-pressure INPUT.json")
		os.Exit(2)
	}
	if err := step(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

For an ongoing calculation use `Result.State` as the next prior with the
same graph, recipe and face order; do not call `InitialState` again and lose
`FaceRemainderKg`. Preserve all integers exactly: `LiquidSensibleJ` is a
signed 128-bit integer with `High`/`Low` words, not a floating-point JSON
number of joules. Keep the chosen pressure rule with your saved state:
`NewBound` and `NewBoundWithTightPressure` use the same graph digest for
the same inputs, but different stopping rules.

## Choose at birth, not when reopening

For a full Stable Earth archive, the default `stable-02` keeps the historical
pressure stopping rule (relative tolerance 1e-11). A **new** archive can
select `-recipe numerics-v2` for tighter pressure tolerance (1e-13) **and**
revised latitude-band radiation. Compare using identical input packs and a
verified B day-zero digest, but separate output directories:

```text
soliii-globe new-v3-c-stable -out NEW_ARCHIVE -input INM -joint-mask JOINT \
  -coast COAST -ice-support ICE -terrain TERRAIN -birth B0 -b-d0-sha256 B0_SHA256 \
  -recipe numerics-v2
```

Use one line in PowerShell. To include a pinned static drainage table, choose
`-recipe drainage-numerics-v1 -drainage DRAINAGE_PACK -drainage-sha256 MANIFEST_SHA256`
instead. These are not variants of the standalone file host. Never edit the
archived recipe or supply one to advance, verify or recover. The full runner
reopens the saved `operator_revision`, not the current CLI default.

## Compare like with like

- **Pressure:** `RequestedVolumeM3PerS` is the pre-settlement backward-Euler
  volume flux in m^3/s. Use the same opening heads, graph, and step length
  for a reference. `PressureResidualM` is a head-equation residual in metres,
  not a flux or a bound on climate error. `HeadM` is calculated again after
  paid settlement, not copied from the pressure solve.
- **Water:** the pressure solver contributes an error of
  `1000 * seconds * (model flux - reference flux)` kg before settlement.
  Truncation toward zero includes opening carry; an unlimited face retains
  a signed fractional remainder, not water. `LiquidKg` and
  `AppliedVolumeM3PerS` are realized transport. `DonorLimitedKg` is denied
  demand, never owed on a subsequent step.
- **Heat:** apply the donor's opening specific sensible enthalpy to the water
  it actually pays (integer-joule prefix shares across multiple faces).
  Whole-basin liquid and heat must close exactly, but closure alone cannot
  select the correct flux or timestep.

For a two-box reference with opening head difference `d`, conductance `G`,
areas `A,B`, and step `dt`, backward Euler gives
`Q = G*d/(1 + dt*G*(1/A + 1/B))`. The table is a **recorded numerical
benchmark**, not measurements of your graph. The boxes had areas of 100 and
200 million m^2, extra floating load of 2 billion kg in the first box,
zero opening carry, a 10,800 s step, and an ample donor with 2 J/kg. The
reference solves the corresponding mass balance in exact rational arithmetic:

| Edge and recipe | Iterations | Requested flux error (m^3/s) | Before-settlement mass error (kg) | Paid mass / heat error (kg / J) |
| --- | ---: | ---: | ---: | ---: |
| 50 m, default | 2 | -2.49026039e-7 | -2.68948122 | -3 / -6 |
| 50 m, tight | 3 | +2.00001692e-11 | +0.00021600 | 0 / 0 |
| 6 m sill, either | 2 | -1.61820091e-10 | -0.00174766 | 0 / 0 |

On the 50 m edge the exact discrete demand is 1,333,131,938.333102673 kg.
The default solve pays 1,333,131,935 kg and carries 0.643621445 kg. Carry
explains the fractional part, not the three whole kg difference. At the
same heads but with only 1 kg available, the tight solve still requests
123.43814243827 m^3/s, pays only 1 kg and 2 J (9.25925926e-8 m^3/s), and
discards the denied demand. Comparing this paid flux to the unlimited
pressure request would confound capacity with solve accuracy.

The exact continuous cumulative transfer is another reference: the discrete
masses here are about 201,395 kg (50 m) and 13,842,655 kg (6 m) below it.
Tighter iteration does not remove timestep error. The comparison varies only
the stopping rule rather than two whole Earth recipes. It does not verify
geography or validate the physical closure against observations. Historical
pressure, mass and heat checks retain their legacy red readings.

