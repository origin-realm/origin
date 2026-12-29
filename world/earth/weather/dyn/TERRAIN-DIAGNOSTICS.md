# Inspect a terrain short run

`dyn.ReadTerrainDiagnostics` reads the snapshots already produced by
`dyn.RunTerrainShort`. It returns one summary for the initial state and each
completed step, without re-running the dynamics or loading the full snapshots
into memory.

For example, from the source module, capture a 5-degree analytic mountain run:

```sh
go run ./world/earth/weather/dyn/cmd/terrain -case mountain -grid 5 -dt 900 -seconds 900 > mountain.bin.gz
```

The command emits gzip; `RunTerrainShort` itself writes raw bytes. Open the
command's file in another Go program and pass a `gzip.Reader` to the API:

```go
package main

import (
	"compress/gzip"
	"fmt"
	"log"
	"os"

	"github.com/origin-realm/origin/world/earth/weather/dyn"
)

func main() {
	input, err := os.Open("mountain.bin.gz")
	if err != nil {
		log.Fatal(err)
	}
	defer input.Close()
	raw, err := gzip.NewReader(input)
	if err != nil {
		log.Fatal(err)
	}
	defer raw.Close()
	frames, err := dyn.ReadTerrainDiagnostics(raw, dyn.TerrainShortOptions{
		Case: "mountain", GridDegrees: 5, StepSeconds: 900, DurationSeconds: 900,
	})
	if err != nil {
		log.Fatal(err)
	}
	for _, frame := range frames {
		for k, layer := range frame.Layers {
			thin := layer.ThicknessPa.Min
			fmt.Printf("t=%ds layer=%d: thinnest %.3f Pa at (%d, %d)\n",
				frame.ElapsedSeconds, k, thin.Value, thin.I, thin.J)
		}
	}
}
```

For a real-terrain capture, use the command's `-case real -heights <height-file>`
with its required height input and pass the original run's options to the
reader. The reader needs only the raw snapshots and the options, never the height
file itself. It also accepts the writer's `old` and `zero` flat cases.

## Reading the summary

- Pressure thickness and surface pressure are in pascals. Thickness is the
  pressure span of a layer, not its geometric depth. Both endpoints locate a
  cell center; the surface range has no layer (`K=-1`).
- `PeakUMetersPerS` and `PeakVMetersPerS` are the signed components with the
  largest absolute values on the west and south faces, respectively. They can
  occur at different locations and cannot be combined into a wind speed.
- `PeakWPaPerS` is the signed maximum by absolute value at layer `K`'s
  lower interface, with positive values downward. At `K=0` it describes
  surface-pressure motion, not a mass transfer or a velocity in m/s. The
  top boundary is closed and has no separate recorded plane.
- `DryStockKG` is the exact sum of the recorded integer kilogram stocks in
  the layer. It is not reconstructed from the pressure thickness.

Indices start at zero. `I` increases east from the 0-degree boundary, `J`
increases north from the South Pole, and `K` increases from bottom to top.
Ties pick the first stored location (lowest `J` then lowest `I`).

## Format and limits

Each frame stores five horizontal planes (height, ground geopotential, surface
pressure, surface pressure increment, area), then nine layered floating-point
fields (`U`, `V`, `W`, potential temperature, model geopotential, physical
geopotential, pressure thickness, `X` transport, `Y` transport), followed
by one layered signed `int64` stock field. Words are little-endian, 8 bytes each.
Each field has longitude varying fastest, then latitude, then layer. The
5-degree grid has 72 columns by 36 rows; 2.5 degrees has 144 by 72. Both have
eight layers, including all eight planes for `W`.

The reader requires exactly `1 + DurationSeconds / StepSeconds` frames.
Truncation, extra decompressed bytes, non-finite floating-point values, zero or
negative thickness, negative stock, and a stock total outside the signed
64-bit range are errors. Errors return no summaries, even when earlier frames
were complete.

The raw format carries no header, timestamps, case, height-file identity, or
checksum. Keep the options and input provenance separately. In particular,
different cases or timings with the same grid and frame count can pass the
same structural checks; reported times come from the supplied options. This is
an inspection aid, not a checkpoint, conservation proof, or physical
validation.
