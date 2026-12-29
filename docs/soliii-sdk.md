# Compare gridded temperatures by latitude band

Use the ORIGIN SOLIII grid package to compare two independently exported global temperature fields on the **same** grid. This program reads one simulated field and one reference field, joins them by cell coordinates, and writes the 36 latitude-band records for one selected month. It needs neither the SOLIII globe data bundle nor a running simulation.

## Prepare the exports

Use a complete, equal-angle latitude–longitude grid. `ROWS` must be a positive multiple of 36 (so each 5° band contains whole rows), and `COLS` must be positive. In all files, use zero-based `row` and `col`: latitude rows run from south to north, and longitude columns run eastward starting at the 0° meridian. Use the same grid, registration, and cell areas for both temperature fields; align or regrid the exports before running this program if necessary.

| File | Exact CSV header | Values |
| --- | --- | --- |
| `areas.csv` | `row,col,area_m2` | Positive integer square metres of cell area |
| `simulated.csv` | `row,col,temperature_mk` | Nonnegative integer millikelvin of absolute temperature |
| `reference.csv` | `row,col,temperature_mk` | Same units and variable as the simulated field |

Each file must contain every `(row, col)` exactly once. The records can be in three different orders. The SDK places each record by its coordinate rather than its position in the file: if two fields both have 270,000 mK at cell A and 280,000 mK at cell B, reversing one CSV would invent two 10,000 mK errors in a positional comparison. Duplicate, missing, and out-of-range cells are errors, not zero values or partial coverage. An invalid pair is rejected before its sample is counted; fix both exports as needed and retry the entire pair.

## Build the consumer offline

With Go 1.23 or newer installed, create an independent `consumer/` directory next to `origin/`, a local ORIGIN checkout containing the `grid.NewIndexedBands` API. The local replacement below does not require a published version.

```text
workspace/
  origin/
    go.mod
  consumer/
    go.mod
    main.go
```

Save as `consumer/go.mod`:

```mod
module example.com/soliii-temperature-compare

go 1.23

require github.com/origin-realm/origin v0.0.0

replace github.com/origin-realm/origin => ../origin
```

Save as `consumer/main.go`:

```go
package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"

	"github.com/origin-realm/origin/world/earth/grid"
	"github.com/origin-realm/origin/world/earth/model"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 6 {
		return errors.New("usage: go run . ROWS COLS MONTH areas.csv simulated.csv reference.csv")
	}

	const bandsPerGlobe = 36
	rows, err := strconv.Atoi(args[0])
	if err != nil || rows <= 0 || rows%bandsPerGlobe != 0 {
		return fmt.Errorf("ROWS must be a positive multiple of %d, got %q", bandsPerGlobe, args[0])
	}
	cols, err := strconv.Atoi(args[1])
	if err != nil || cols <= 0 {
		return fmt.Errorf("COLS must be a positive integer, got %q", args[1])
	}
	month, err := strconv.Atoi(args[2])
	if err != nil || month < 1 || month > 12 {
		return fmt.Errorf("MONTH must be an integer from 1 to 12, got %q", args[2])
	}

	areas, err := readCells(args[3], "area_m2", 63, func(row, col int, area int64) grid.CellArea {
		return grid.CellArea{Row: row, Col: col, AreaM2: area}
	})
	if err != nil {
		return err
	}
	bands, err := grid.NewIndexedBands(rows, cols, areas)
	if err != nil {
		return fmt.Errorf("area grid in %s: %w", args[3], err)
	}

	temperature := func(row, col int, mk int64) grid.CellTemperature {
		return grid.CellTemperature{Row: row, Col: col, TemperatureMK: int32(mk)}
	}
	simulated, err := readCells(args[4], "temperature_mk", 31, temperature)
	if err != nil {
		return err
	}
	reference, err := readCells(args[5], "temperature_mk", 31, temperature)
	if err != nil {
		return err
	}
	if err := bands.Add(month-1, simulated, reference); err != nil {
		return fmt.Errorf("comparing %s with %s: %w", args[4], args[5], err)
	}

	monthly := make([]model.Band, 0, bandsPerGlobe)
	for _, band := range bands.Report() {
		if band.Month == month {
			monthly = append(monthly, band)
		}
	}
	if len(monthly) != bandsPerGlobe {
		return fmt.Errorf("expected %d bands for month %d, got %d", bandsPerGlobe, month, len(monthly))
	}
	if err := json.NewEncoder(os.Stdout).Encode(monthly); err != nil {
		return fmt.Errorf("write JSON: %w", err)
	}
	return nil
}

func readCells[T any](path, valueName string, valueBits int, makeCell func(int, int, int64) T) (cells []T, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close %s: %w", path, closeErr))
		}
	}()

	expected := []string{"row", "col", valueName}
	reader := csv.NewReader(file)
	reader.FieldsPerRecord = len(expected)
	header, err := reader.Read()
	if err != nil {
		return nil, fmt.Errorf("%s: read CSV header (expected row,col,%s): %w", path, valueName, err)
	}
	if !slices.Equal(header, expected) {
		return nil, fmt.Errorf("%s: expected header %v, got %v", path, expected, header)
	}

	bitSizes := [...]int{strconv.IntSize - 1, strconv.IntSize - 1, valueBits}
	for {
		record, err := reader.Read()
		if err == io.EOF {
			return cells, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%s: read CSV: %w", path, err)
		}

		var values [3]uint64
		for index, field := range record {
			value, err := strconv.ParseUint(field, 10, bitSizes[index])
			if err != nil {
				line, column := reader.FieldPos(index)
				return nil, fmt.Errorf("%s:%d:%d: invalid %s: %w", path, line, column, expected[index], err)
			}
			values[index] = value
		}
		cells = append(cells, makeCell(int(values[0]), int(values[1]), int64(values[2])))
	}
}
```

From `consumer/`, run this in a POSIX shell (substitute your dimensions, month, and paths). The environment settings keep the build on the installed Go toolchain and local module, even if a Go workspace exists outside this directory.

```sh
GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go run . 36 2 1 areas.csv simulated.csv reference.csv
```

`MONTH` is 1–12 at the command line; the API's `Add` uses 0–11. Standard output is a single JSON array of unmodified `model.Band` records, from the South Pole to the North Pole. The program selects `month == MONTH` and omits the API's `month == 0` annual summary. Errors go to standard error and return a nonzero exit status.

## Check the arithmetic with shuffled files

Optionally save the following as `consumer/make-check-inputs.py` and run `python3 make-check-inputs.py` from `consumer/`. Use a scratch consumer directory without real exports: the generator overwrites the three filenames above. It uses only the Python standard library. The Go consumer itself does not need Python.

```python
import csv

cells = [(row, col) for row in range(36) for col in range(2)]


def write_csv(path, value_name, order, value):
    with open(path, "w", newline="", encoding="utf-8") as file:
        writer = csv.writer(file)
        writer.writerow(("row", "col", value_name))
        writer.writerows((row, col, value(row, col)) for row, col in order)


def reference(row, col):
    return 272_000 + 100 * row + 7 * col


def simulated(row, col):
    error = (1_000 if col == 0 else -1_000) if row == 0 else 0
    return reference(row, col) + error


write_csv("areas.csv", "area_m2", cells[1:] + cells[:1], lambda row, col: 1 + 2 * col)
write_csv("simulated.csv", "temperature_mk", reversed(cells), simulated)
write_csv("reference.csv", "temperature_mk", cells[::2] + cells[1::2], reference)
```

Run the command above unchanged. In the first record (`south_millideg: -90000`, `north_millideg: -85000`), the errors `+1000` and `-1000` have area weights 1 and 3. The weighted bias is `(1000 - 3000) / 4 = -500` mK; `mae_mk`, `rmse_mk`, and `max_abs_error_mk` are all `1000`. The maximum absolute error is tied; the first row-major cell is reported (`max_row: 0`, `max_col: 0`, `max_day: 1`). The last band, 85° to 90°, has zero bias, MAE, RMSE, and maximum absolute error. All 36 records have `month: 1` and `days: 1`. This fixture checks the join and arithmetic; its small nominal areas do not represent Earth.

## Interpret the result

For each band, define the error as simulated minus reference. `bias_mk` is the area-weighted mean error, `mae_mk` is the area-weighted mean absolute error, and `rmse_mk` is the square root of the area-weighted mean squared error. `max_abs_error_mk` and its row/column identify the largest absolute cell error, not the cell with the largest area-weighted contribution. Divide a temperature difference in mK by 1,000 for K.

Every run contributes one full-grid sample, so `days` is 1, `max_day` is 1, and `year` is a sample-year index, not a civil year. The month label neither establishes a timestamp nor makes a snapshot a monthly climatology. If you extend the program to call `Add` on daily pairs, the accumulator uses non-leap month lengths and requires chronological month order with a December-to-January year boundary; it does not infer skipped dates or support February 29.

Choose matching variables, units, times, area weights, and grid conventions before comparison. The SDK validates complete index coverage and limits the total declared area of each band to 101,078,049,813,092,716 m² so that even a full year at the largest accepted temperature difference cannot overflow the squared-error accumulator. It does not verify geolocation or your choice of reference. The consumer reads full fields into memory; it is not a streaming or regional comparison. Band averages can hide local errors and cancel mixed signs. These statistics quantify differences at the supplied spatial and temporal coverage, not physical model quality or predictive skill.
