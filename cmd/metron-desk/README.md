# METRON desk

Ask your own research question, compare an intervention with a control, and
record what you conclude. You answer the real METRON residents' requests; the
command supplies no answers and does not send anything to a model. It runs the
built-in First Measure world and its native law, not a simulation of its menu.

## Start, stop and compare

From the ORIGIN source root with Go 1.23 or later and the module dependencies
available, use the following in PowerShell 7. The directory is new; output
receipts are outside the world directory and can be read back without editing.

```powershell
$study = Join-Path ([IO.Path]::GetTempPath()) ("metron-study-" + [guid]::NewGuid())
New-Item -ItemType Directory -Path $study | Out-Null
$world = Join-Path $study 'world'
$one = Join-Path $study 'cut-1.json'
$two = Join-Path $study 'cut-2.json'
$three = Join-Path $study 'cut-3.json'

go run ./cmd/metron-desk --dir "$world" --to 1 > "$one"
```

In the creator's prompt, enter a question of your own, for example
`Does setting X to two move Y, or only change the reading of X?` For the two
researcher prompts enter `WAIT`. The creator's text is published only when the
phase executes. A success receipt means you have reached a safe stop; close
the terminal and continue later with the same paths.

```powershell
go run ./cmd/metron-desk --dir "$world" --to 2 --expect "$one" > "$two"
```

Read the delivered question and calibration at each prompt. To make a
comparison, give the creator `WAIT`, researcher alpha `PREPARE`, and
researcher beta `WAIT`. Preparing a sample is not itself an intervention.

```powershell
go run ./cmd/metron-desk --dir "$world" --to 3 --expect "$two" > "$three"
```

Give the creator `WAIT`, then choose the intervention for alpha (for this
question try `do_X_2`). Give beta `WAIT` again. Always use the actual IDs
shown in the prompts. Then read the outcomes and, if acting as the trusted
local operator, the two researchers' delivered views:

```powershell
go run ./cmd/metron-desk --dir "$world" --inspect
$reading = go run ./cmd/metron-desk --dir "$world" --inspect --operator-observations | ConvertFrom-Json
$reading.observations.'self.metron.researcher.alpha'.observation | ConvertTo-Json -Depth 20
$reading.observations.'self.metron.researcher.beta'.observation | ConvertTo-Json -Depth 20
```

Compare the labs' `measurements`, remaining credits, and calibration. A granted
assay has a committed sample ID and new X and Y values; waiting has no such
measurement. Match the phase outcomes to their world event IDs. A displayed
offer, saved proposal, or submitted prayer alone is not a measurement.
Ordinary inspection shows outcome metadata and verification status only.
`--operator-observations` explicitly attests local operator access; it is
not authentication and does not authorize another resident. It projects
verified deliveries only, never the hidden case or raw private state. Both
inspection modes take temporary native custody, do not advance, never
construct answer devices, and do not append to the world or operations logs.

## Report and return

Advance in further absolute targets as needed; use the last good receipt
outside the world for each continuation. To use the final report slots, reach
`--to 6`, keep that receipt, and then run `--to 7 --expect <cut-6.json>`.
In the final phase answer the creator's offered choice, then enter each
researcher's own report as **one compact JSON line** (up to 1024 UTF-8 bytes).
The prompt carries the real report schema and query domain. Use the delivered
request ID, observed sample IDs and your own exact rational predictions. If
a view only supports multiple candidates, report that rather than inventing
certainty. The world checks the report's shape and request binding, not whether
its scientific conclusion is correct. Inspect the granted/denied events and
the delivered lab's `report` to see what the world actually recorded.

Use `--to` to decide **before** entry where to stop. It is a target, not a
number of additional phases. Repeating a completed target against its receipt
results in zero new requests and phases. For example, repeat target 3 with
`--expect "$three"`; do not redirect over the input receipt. The stdout JSON
contains the native `cuts` map, cumulative and new phases, and `requests`
(the number of local answer-device entries in **that process**, not a durable
call ledger, token allowance or model budget). `--expect` accepts either that
complete prior stdout record or the original native cut map. It must match
every current domain cut before the first question. An omitted `--expect`
uses the audited current position, not rollback detection; an invalid or stale
file is never treated as omission. Keep each good receipt apart from the
installation and do not replace an independent receipt from a suspect copy.

Prompts and errors go to stderr. Type one UTF-8 line terminated by Enter
per prompt: the exact offered ID for a choice, or the exact content for a
writing slot. LF and CRLF are line delimiters, not content. EOF (even after
an unterminated fragment), an unoffered choice, or an input error aborts with
no default answer, retry, or continuation receipt. Once a device has been
entered the native phase can be held, even if no action was executed. EOF,
closing the console, or interrupting a prompt is **not** a resumable pause.
Inspect a failed run; preserve it, and if it does not have a resumable cut,
start a separate new study rather than overriding a hold or deleting journals.

You can optionally pass the same native `--plan PATH` on every invocation.
Use the [installation plan format](../../installation/README.md), with one
domain choosing `metron/first-measure`, `metron/static`, `offline/operator`
and `phase_limit: 7`. You can name the instance and run; this fixed desk does
not load new law, cases or provider code from the plan. The desk's versioned
offer binds its own installations; it does not convert older books.

## Check the continuation from the command line

After the comparison above, while the world is still at phase 3, run these
two commands in the same PowerShell 7 session. They leave both input receipts
untouched. The second command changes only the retained-cut file.

```powershell
$again = go run ./cmd/metron-desk --dir "$world" --to 3 --expect "$three"
if ($LASTEXITCODE -ne 0) { throw 'Reopening phase 3 with its own receipt failed.' }
$result = ($again -join "`n") | ConvertFrom-Json
if ($result.requests -ne 0 -or $result.domains[0].new_phases -ne 0 -or
    $result.domains[0].completed_phases -ne 3) {
    throw 'The repeat should report phase 3 with no new requests or phases.'
}

& {
    $PSNativeCommandUseErrorActionPreference = $false
    $stale = go run ./cmd/metron-desk --dir "$world" --to 3 --expect "$one" 2>&1
    if ($LASTEXITCODE -eq 0) { throw 'The older receipt was unexpectedly accepted.' }
    $diagnosis = $stale -join "`n"
    if ($diagnosis -notmatch 'differs from retained cut' -or
        $diagnosis -notmatch 'after 0 local request\(s\)') {
        throw "The command did not report a stale cut before questions: $diagnosis"
    }
}
```

Neither run should prompt for an answer. These checks distinguish a clean
repeat from a stale receipt rejected before any local request. They do not
test a live model or separate researchers.
