# Earth algorithms

Use these Go packages to calculate with values you supply. The examples below contain synthetic inputs, not observations. They need neither an Earth archive nor an external service, and they do not test the skill of a calibrated climate model.

To run a Go block, save it in a new scratch file outside the checkout. Run the command from the root of the [full source checkout](../../README.md) with its specified Go toolchain. Replace the filename placeholder with the absolute path to your saved file, quoting the path if it contains spaces. No repository test files or example data are needed.

Already ran two short `RunHS94` cases (1–10 steps)? [Compare their summaries and optional hourly seals](../../world/earth/weather/dyn/COMPARE-HS94.md) with Python. The comparison reads your saved files; it does not rerun the weather model.

## Measure a temperature difference

Save this program as `bands.go`:

~~~go
package main

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/grid"
	"github.com/origin-realm/origin/world/earth/model"
)

func main() {
	const rows, cols = 36, 2
	layout := model.Grid{Rows: rows, Cols: cols, Cells: make([]model.Cell, rows*cols)}
	reference := make([]int32, len(layout.Cells))
	simulated := make([]int32, len(layout.Cells))
	for index := range layout.Cells {
		column := index % cols
		layout.Cells[index] = model.Cell{
			Row: index / cols, Col: column, GridRows: rows, AreaM2: int64(1 + 2*column),
		}
		reference[index], simulated[index] = 272000, 272000
	}
	simulated[1] += 4000

	bands, err := grid.NewBands(layout)
	if err != nil {
		panic(err)
	}
	if err := bands.Add(0, simulated, reference); err != nil {
		panic(err)
	}
	south := bands.Report()[0]
	fmt.Printf("Month %d, day count %d, bias %.0f mK\n", south.Month, south.Days, south.BiasMK)
}
~~~

~~~sh
go run -p 1 -mod=readonly PATH_TO_BANDS_GO
~~~

In the southernmost band, the two cell areas have a 1:3 ratio. Only the larger cell warms, by 4,000 millikelvin. The area-weighted bias is `(1 × 0 + 3 × 4000) / 4 = 3000 mK`, not the 2,000 mK you would get by weighting the cells equally. Expect `Month 1, day count 1, bias 3000 mK`. Change just `simulated[1] += 4000` to `simulated[1] += 2000` in your scratch file and run again: the hand calculation and the reported bias should both give 1,500 mK.

For your own data, build a row-major [`model.Grid`](../../world/earth/model/model.go) ordered south to north, with complete rows divisible into 36 bands and positive cell areas in square metres. [`grid.NewBands`](../../world/earth/grid/bands.go) groups contiguous rows; it neither sorts cells nor derives their area from latitude. For each day, call `Bands.Add(month, simulated, reference)` with a zero-based month and two complete `[]int32` slices in grid order, both in millikelvin. Check errors from both the constructor and `Add`; a missing cell is not a zero-temperature cell. `Bands.Report` labels months 1–12 and uses 0 for a year summary. Its `Days` field is actual coverage, not a claim to cover a full month or year.

Bias can cancel even where there are large errors. The report also gives area/day-weighted mean absolute error and root-mean-square error. None of those statistics validates the origin, units, geographic alignment, or physical plausibility of the input.

For temperatures already in files, choose the operation you need:

- [Check the arithmetic with shuffled files](../soliii-sdk.md#check-the-arithmetic-with-shuffled-files) to verify a coordinate join rather than assume input row order.
- [Run a temperature history comparison on your own CSVs](../../cmd/temperature-history/README.md#run-on-your-own-csvs) to record an explicit comparison of your exports.
- [Check the saved real-data comparison offline](../../cmd/temperature-history/real-case/README.md#check-the-saved-comparison-offline) to inspect and verify the saved result. This is a read of retained results, not a new comparison of source temperature CSVs.

## Settle a prescribed transport step

Save this program as `transport.go`:

~~~go
package main

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/weather/dyn"
)

func main() {
	result, err := dyn.SettleTransport(dyn.TransportRequest{
		NX: 2, NY: 1, RowAreaM2: []float64{981000}, LayerPa: []float64{5000},
		ActualLayerPa: []float64{5000, 4900}, VaporKG: []int64{5000000, 2450000},
		Steps: []dyn.TransportStep{{
			Seconds: 450, X: []float64{0, 327000}, Y: []float64{0, 0}, W: []float64{0, 0},
		}},
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(result.DryKG, result.TotalDryKG)
	fmt.Println(result.VaporKG, result.TotalVaporKG)
}
~~~

~~~sh
go run -p 1 -mod=readonly PATH_TO_TRANSPORT_GO
~~~

The two cells have area 981,000 m² and actual layer thicknesses of 5,000 and 4,900 Pa. Initial dry stock is area × pressure thickness ÷ 9.81 m/s², rounded to the nearest kilogram with ties to even. The given eastward face flux transfers `327000 × 450 / 9.81 = 15000000 kg` of dry mass. The donor starts at 5,000,000 kg of vapour per 500,000,000 kg of dry mass, so that paid flux carries 150,000 kg of vapour. The function does not predict the fluxes.

| Inventory in kilograms | Final per-cell stocks and total |
| --- | --- |
| Dry mass | `[485000000 505000000] 990000000` |
| Water vapour | `[4850000 2600000] 7450000` |

In your scratch file, change only the second member of `ActualLayerPa` from 4,900 to 5,000 Pa. The dry result becomes `[485000000 515000000] 1000000000`; the vapour line is unchanged. This edit raises the receiving cell's initial dry stock, not the donor's. For a refusal check, set the first `W` entry to a nonzero value: the surface slot must be zero, and there is no partial result.

For your own values, see [`TransportRequest`, `TransportStep`, and `TransportResult`](../../world/earth/weather/dyn/transport.go). Grid order is longitude fastest, then south to north, then bottom to top, with at most 4,096 cells and 64 segments of 450 or 900 seconds. Horizontal `X` and `Y` fluxes, in Pa·m²/s, enter from west and south; vertical `W`, in Pa/s, points down. Longitude wraps. The south-polar and surface slots must be zero; the north and top boundaries are implicitly closed. Omit `ActualLayerPa` to use one thickness per layer, and leave `VaporKG` nil for dry-only accounting. Check errors for malformed grids, invalid boundaries, or unfunded transfers. The fractional vapour remainder is a diagnostic, not another stock or a restart state.

### Why does splitting my run change the vapour in each cell?

In a two-cell check, 32 prescribed steps conserve the same 24 kg of vapour. Keeping one ledger gives `[13, 11]` kg; restarting each step from whole kilograms gives `[24, 0]` kg, an 11 kg difference in each cell. The reset discards fractional payment carry. It is not a failure of mass conservation or a finding about atmospheric model accuracy.

[Keep and resume one transport session](../../world/earth/weather/dyn/TRANSPORT-SESSION.md#run-and-resume) across batches. After a process restart, [restore a trusted checkpoint](../../world/earth/weather/dyn/TRANSPORT-SESSION.md#portable-checkpoints) or replay the original inputs and ordered steps through the last committed step. An inventory report is not a checkpoint.

## Work with an archive

[`soliii-globe`](../../cmd/soliii-globe/main.go) is a separate local engineering tool. From the source root use `go run ./cmd/soliii-globe -help` to inspect the command and materials for your archive generation. `new-v2`, for example, requires `-input`, `-out`, `-joint-mask`, `-coast`, and `-ice-support`. Later generations can additionally require matching terrain, initial or birth state, and exact content digests. A generic climate spreadsheet is not a compatible bundle. Use the commands for the same generation to verify or advance an existing archive; the archive's committed day is the starting boundary for an advance.

To [prepare and run your own climate inputs](../../world/earth/ocean/README.md), supply a global grid and twelve months of data for each of seven forcing fields. Use the synthetic generator only to exercise the input reader. It does not supply observations or a complete Earth archive. Do not mix historical pack manifests or joint-mask and archive bindings with the new format, even if the physical values are the same. The bindings identify exact material, not a claim that any file with matching units is interchangeable.

The `-read-out` publication option for the v3-a/v3-b advance is distinct from advancing alone. It requires a clean, revision-stamped Go executable; a build from a source-only archive can lack that stamp. Neither example above uses this option or starts a server. A reference digest identifies particular input bytes or a protocol; it does not certify a new build or grant access to external materials.

Preserve the [MITgcm copyright and permission notice](../../world/earth/weather/dyn/LICENSE.MITgcm) and relevant source headers with the ported weather code. See [source and data credits](../../NOTICE.md), [Earth equation findings](earth-equation-findings.md), and the [research notes](../research/README.md) for the distinction between checking local calculations and comparing a model with a physical benchmark.
