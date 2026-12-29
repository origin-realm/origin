# Compare two gridded temperature exports

Use this command when you have two temperature fields and want to know which is closer to one reference on the same global grid for one comparison month. If your exports differ in grid, variable, units or sampling, align them before scoring. The command matches records by their `row,col` cell indexes, not by geographic coordinates or timestamps.

Choose the primary weighting before you see the results. Use `area` to weight each cell by its supplied area. With accurate cell areas, each square metre counts equally. Use `equal-bands` to give each 5° latitude band the same vote, still using the supplied cell areas within each band. Record the comparison and fork its history to test the other weighting. The history shows which weighting ran first, but it does not independently establish when you chose it. The fork changes the scoring rule, not the reference or either candidate. Treat a change in preference as sensitivity to the question, not a reason to replace the original choice. If you have no CSVs, [replay the saved public-data comparison](#replay-a-saved-public-data-comparison) instead.

## Prepare four aligned CSV exports

Export a complete equal-angle latitude–longitude grid with positive dimensions and a row count divisible by 36. Use zero-based indexes: rows run south to north, with the poles on cell boundaries rather than at cell centers. Columns run eastward from 0°. Every `row,col` must denote the same cell in all four files. Use matching grid registration, temperature variable, units, and sampling period in the temperature exports. If comparing analogues, the years can differ; keep the calendar month and sampling convention fixed and retain the dates with your source records. The command does not infer geolocation, align different grids, or check that the reference or areas are physically appropriate.

| Input | Exact CSV header | Value |
| --- | --- | --- |
| Cell areas | `row,col,area_m2` | Positive integer square metres |
| Reference | `row,col,temperature_mk` | Nonnegative integer absolute temperature in millikelvin |
| Candidate A | `row,col,temperature_mk` | Same temperature variable and units |
| Candidate B | `row,col,temperature_mk` | Same temperature variable and units |

Each file must contain every cell exactly once. You can independently shuffle the four files. Missing, duplicate or out-of-range cells, malformed values, and negative missing-value sentinels are errors. Do not fill a missing observation with zero to make the grid pass. The input month is 1–12. It labels one supplied field per export; the command does not infer a date sequence or calculate a climatology. If you have indexed records already and need just one candidate/reference pair, [call the SOLIII library directly](../../docs/guide/worlds/temperature-history.md#use-soliii-as-a-library).

## Build the command

From the ORIGIN source root, set `$tool` to an absolute output path outside the source tree (use an `.exe` suffix on Windows). Build with the local Go toolchain:

```sh
go build -mod=readonly -o "$tool" ./cmd/temperature-history
```

If you already have the executable for your platform, set `$tool` to its path instead. A source checkout also supports `go run ./cmd/temperature-history` followed by the same subcommand and arguments.

## Run on your own CSVs

[Prepare the four aligned CSVs](#prepare-four-aligned-csv-exports) and [build or locate the executable](#build-the-command). Choose your primary weighting before you look at the scores.

Set `$rows`, `$cols`, `$month`, `$areas`, `$reference`, `$aCsv` and `$bCsv` to your exports' dimensions, month and paths. Set `$aLabel` and `$bLabel` to distinct, nonblank UTF-8 labels of at most 128 bytes each. Choose `$original` and `$alternative` as two **new sibling directories** under an existing research directory. Leave the destination paths unused: these commands do not overwrite an existing research history.

On Linux with a source checkout, use the [Bash sequence](../../docs/guide/worlds/temperature-history.md#keep-the-choice-and-test-another-weighting), which starts with area. The PowerShell sequence below starts with equal bands and uses area as the sensitivity check:

```powershell
& $tool record $original equal-bands $rows $cols $month $areas $reference $aLabel $aCsv $bLabel $bCsv
if ($LASTEXITCODE -ne 0) { throw 'Recording failed; do not branch from this directory' }
& $tool reweight $original $alternative area
if ($LASTEXITCODE -ne 0) { throw 'Reweighting failed; no comparison is ready' }
& $tool replay $alternative (Split-Path -Leaf $original)
if ($LASTEXITCODE -ne 0) { throw 'The pair did not verify' }
```

The first command records the measurements at step 1 and scores them at step 2. The second forks at step 1, changes only `weighting`, and runs step 2 again. To evaluate in the opposite direction, start with `area` and fork with `equal-bands`. To verify the original by itself, run `& $tool replay $original`.

Each successful invocation writes one JSON report. Replay opens the committed native histories and re-executes the scoring rule on the retained band statistics. It does not read the CSVs or an imported result report. To replay on another machine with the same tool and compatible receiver, copy the complete native history directories while no command is writing them. Keep the original directory name and the sibling relationship: the fork records the parent's name. Each native directory contains `cut.json`, `history.jsonl` and `owner.lock`. Keep the four original CSVs separately if you want to remeasure the fields or verify the stored file fingerprints; the histories do not contain the raw cells.

A bad input, missing or unrelated parent, unreadable history, or unknown weighting returns nonzero and emits no judgment. For a CSV or grid error, check the file, header, dimensions and coordinates against the exports rather than editing the history. For a pair replay error, check that the replay names the original sibling and that all three files from each history traveled together. A failed or interrupted write can leave an incomplete new directory. Retain it if investigating and use a fresh name for another attempt.

## Interpret the report

In a pair report, compare `original.decision` with `alternative.decision`. Each `winner` is `a`, `b`, or `tie`; lower mean absolute error (MAE) is preferred. The signed exact difference `b_minus_a_mae_mk_exact` is an integer or fraction in mK: positive favors A, negative favors B, and zero is a tie. Divide score differences by 1,000 for K. The displayed `*_approx` scores do not decide the winner, even if they display the same value.

The pair also reports the month, both decision steps and history roots, and the common step-1 prefix (`common_prefix_root`). The latter identifies the measurement boundary the two histories share. `choice_change` is `winner_reversed` if A and B trade first place, `tie_changed` if exactly one weighting yields a tie, or `unchanged` if the winner stays the same, including ties. If the choice changes, inspect the bands to see which regions favor each candidate:

- In `evidence.bands`, each 5° band has an area and two exact sums of `area × abs(simulation − reference)` in mK·m². Divide each sum by its own band's area to get the candidate's area-weighted band MAE in mK.
- **`equal-bands`** averages the 36 band MAEs with one vote per band. **`area`** divides the whole globe's summed absolute error by its total area. Higher-latitude bands typically represent less area but still count as one band each.

To see when a change in weights could change the winner, run the standalone [weight sensitivity tool](WEIGHT-SENSITIVITY.md) with Python 3 on saved evidence or your own band totals.

The tool uses `grid.NewIndexedBands` and `Add` from the SOLIII SDK ([`docs/soliii-sdk.md`](../../docs/soliii-sdk.md)) to validate and align both candidate/reference pairs and get the authoritative 36 band boundaries and areas. The SDK's public `model.Band.MAEMK` is floating-point. The [CSV measurement code](grid.go) accumulates the exact numerator from the same validated cells, and the [scoring rule](study.go) uses rational arithmetic to avoid a false tie or reversal. The sums and areas are decimal strings in JSON so a reader using floating-point JSON numbers cannot accidentally round them.

The input byte fingerprints can identify the specific CSVs you measured, not the quality or authenticity of their source. These comparisons concern the supplied fields; they do not estimate forecast skill, uncertainty, significance or causal effect. Agreement under two weightings does not establish agreement under other choices.

## Replay a saved public-data comparison

Use the [NOAA CORe historical analogue comparison](real-case/README.md) to distinguish three checks:

- The [offline receipt check](real-case/README.md#check-the-saved-comparison-offline) recomputes both decisions from 36 retained area/error totals and checks the bytes of the packaged history files. It does not need the native tool. Both saved weightings prefer January 2020 to January 2021 as an analogue for January 2022; the saved `choice_change` is `unchanged`. The sensitivity check need not reverse the ranking.
- The native tool replays both supplied histories against the retained measurements. The case checker can also compare the replay reports with the receipt. Neither check reads source temperature cells or contacts NOAA.
- The case documents a [separate, optional refetch](real-case/README.md#optional-explicitly-refetch-the-three-source-messages) for checking upstream message bytes, derived CSV fingerprints and recomputed measurements. The source cells and derived CSVs are not packaged. Exit 3 reports drift, even if the winner does not change. A refetch does not alter the offline verdict for the saved comparison.

## Build an independent consumer offline

Use Go 1.23 or newer, the three Go files from this command directory, and an ORIGIN handoff captured with the **research** profile for your target. Use the Go version, OS and architecture recorded for that handoff, the matching trusted receiver, and the archive/inventory SHA-256 pins obtained independently of the archive. No published Go module, online lookup, globe data bundle, model or service is needed.

To [prepare a handoff yourself](../origin-handoff/README.md#pack-from-trusted-source), use the matching receiver from a trusted ORIGIN source tree and run `origin-handoff pack -profile research -out ARCHIVE` with a fresh absolute archive path. Convey its archive and inventory pins separately to the recipient.

Open a **separate PowerShell session** for this build. It changes the working directory and disables automatic toolchain and module downloads in that session. Set these variables to the files, pins and fresh directories you intend to use: `$receiver`, `$archive`, `$archivePin`, `$inventoryPin`, `$installRoot`, `$consumer`. Set `$commandSource` to the directory holding `main.go`, `grid.go`, and `study.go`. Use absolute paths for each directory.

```powershell
& $receiver unpack -archive $archive -out $installRoot -archive-sha256 $archivePin -inventory-sha256 $inventoryPin
if ($LASTEXITCODE -ne 0) { throw 'ORIGIN handoff did not verify' }

$hostSource = Join-Path $installRoot 'host/source'
New-Item -ItemType Directory -Path $consumer -ErrorAction Stop
Copy-Item -LiteralPath (Join-Path $commandSource 'main.go'), (Join-Path $commandSource 'grid.go'), (Join-Path $commandSource 'study.go') -Destination $consumer -ErrorAction Stop
Set-Location -LiteralPath $consumer -ErrorAction Stop
$env:GOWORK = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$go = (Get-Command go -CommandType Application | Select-Object -First 1).Source
$replace = '-replace=github.com/origin-realm/origin={0}' -f $hostSource
$moduleEdit = @('mod', 'edit', '-go=1.23', '-require=github.com/origin-realm/origin@v0.0.0', $replace)
& $go mod init temperature-history
if ($LASTEXITCODE -ne 0) { throw 'Could not initialize the consumer module' }
& $go @moduleEdit
if ($LASTEXITCODE -ne 0) { throw 'Could not bind the consumer to the local ORIGIN module' }
$tool = Join-Path $consumer 'temperature-history.exe'
& $go build -p 1 -trimpath -o $tool .
if ($LASTEXITCODE -ne 0) { throw 'Could not build the consumer' }
$tool
```

This module lives only in your consumer directory. It does not alter the extracted ORIGIN module, the ORIGIN checkout, or another Go workspace.

After the build succeeds, copy the printed executable path back to the original session as `$tool`. [Run on your own CSVs](#run-on-your-own-csvs) with that executable. To [check the saved comparison](real-case/README.md#check-the-saved-comparison-offline), run its commands from the ORIGIN source root, not the consumer directory. The offline library handoff does not include the saved histories.
