# Compose independently supplied resident offers

The composer creates two separate author modules and a third operator module
outside an existing local ORIGIN source tree. The operator explicitly imports
and registers the offers it accepts. A plan selects compiled offers; it cannot
introduce another author, device or executable implementation.

The supplied authors use the existing METRON realm. Field Notebook observes
for both turns without consuming cartridges or measuring a sample.
Intervention Lab prepares immediately and spends the next turn applying
`do(X=0)` and recording its measurement. The two policies have separate
module paths, offer versions, factories and outcomes. They are reproducible
offline examples, not independently submitted or blind authorship trials.
They exercise phases 1 and 2, not the final research-report phase.

## Create a workspace

Use Go 1.23 or newer. Start from an ORIGIN source root containing
`installation/`. Choose a destination outside that root that does not yet
exist. Its parent must exist.

```sh
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOWORK=off GOFLAGS=-p=1
source_root="$(pwd)"
workspace="/absolute/path/for the new workspace"
go run ./tools/resident-composition -source "$source_root" -destination "$workspace"
```

Alternatively, someone with the composer source can build a standalone
executable using `go build -o resident-composition ./tools/resident-composition`.
Run it with `-source` pointing to the local ORIGIN source root and
`-destination` pointing to the new workspace. On Windows the executable can be
named `resident-composition.exe`. The receiving source tree needs no copy of
the composer, templates, Git history or ZIP file.
If the receiving source is supplied as ROOT/host/source, pass that directory
as -source, not ROOT.

The composer writes `author-a/`, `author-b/`, `operator/` and an empty
`cache/`. Each author can build against the same local ORIGIN source using
its own module. The operator has explicit requirements and replacements for
all three modules. It does not rely on an author's replacement or a workspace.

When the source and workspace are on the same volume, the composer writes
relative paths. Move them together without changing their relative layout
(for example, keep them as siblings). Across volumes the composer uses the
absolute source path you provided; after a move, regenerate or edit the
explicit ORIGIN replacement in all three `go.mod` files. Pass the source
root's current location to `verify -source`.

## Verify authors and cold continuation

From the generated operator directory:

```sh
export GOMODCACHE="$workspace/cache"
cd "$workspace/operator"
go run . verify -source "$source_root" -directory "$workspace/verification"
```

In PowerShell, set the equivalents before generating or running:

```powershell
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOWORK = 'off'
$env:GOFLAGS = '-p=1'
$sourceRoot = (Get-Location).Path
$workspace = 'C:/local work/new resident workspace'
go run ./tools/resident-composition -source $sourceRoot -destination $workspace
$env:GOMODCACHE = Join-Path $workspace 'cache'
Set-Location -LiteralPath (Join-Path $workspace 'operator')
go run . verify -source $sourceRoot -directory (Join-Path $workspace 'verification')
```

Verification checks where Go resolves the host and both author imports.
Separate processes run each authored plan alone and then both together. For
each plan it retains the first cut outside the installation, reopens to phase
2 with that cut, checks the delivered lab state and its resident's granted
actions against verified history, and repeats at the same cut without advancing. A plan with an uncompiled second offer is refused
without creating the requested installation.

## List registered offers

From the generated operator directory, run:

```sh
go run . offers
```

The result is a JSON array with each offer's `world`, `resident_profile`,
`device_profile`, `version`, `minimum_phases`, and `maximum_phases`.
Use the first three fields and a supported phase count to write a plan;
`version` is the registered author's compatibility declaration. This
command takes no arguments, needs no plan or installation, and does not
call an offer's assembly or provider factory. It lists the same compiled
offers that `explain`, `run`, and `inspect` use; it does not discover authors
or verify that a particular plan or installation will work.

## Operate an installed plan

The generated operator works with any JSON plan served by its compiled
catalog. From that operator module, these commands illustrate the normal
path. Use a fresh installation directory and filenames for retained cuts:

```sh
go run . explain -plan plans/combined.json
go run . run -plan plans/combined.json -directory local-installation -cut 1 -save cut-one.json
go run . run -plan plans/combined.json -directory local-installation -cut 2 -expect cut-one.json -save cut-two.json
go run . inspect -plan plans/combined.json -directory local-installation
```

`-cut` is an absolute completed phase target per domain. Save the cut outside
the installation and keep it independently if an older copy must be refused.
`inspect` omits private records by default; use `-private` only for trusted
local inspection. Multiple domains are not a transaction. On a run or cut-file
write failure, inspect before deciding whether to retry. Device factories may
run even when no further provider request is needed.

## Retain cuts after an interrupted run

After saving `cut-one.json` in the first run above, use this command instead
of the plain second run to ask for new, verified cuts if that run fails.
For an actual installation, substitute the independently retained path of
`cut-one.json` and two new paths in independent storage.

```sh
go run . run -plan plans/combined.json -directory local-installation -cut 2 \
  -expect cut-one.json -save cut-two-on-success.json \
  -save-interrupted cut-two-if-interrupted.json
```

This option requires `-expect`. The interrupted output must be a new file
outside the installation, distinct from the normal `-save` target. Use
trusted local paths with existing ordinary parent directories, and keep the
retained cuts independently of the installation and its backups. Do not
change the paths or their parents while the operator runs.

- If the planned run succeeds, the interrupted file is not created.
  `-save`, if supplied, writes the normal cut map. A failure saving the
  normal file or printing the result does not make the run interrupted.
  Check the output before acting; do not treat a partial file as evidence
  or retry just because the command reported an output error.
- If the planned run itself fails, the command exits unsuccessfully and
  does not write the normal `-save` file. It attempts to write the separate
  interrupted file in the same cut-map format only if the run supplies new
  verified evidence. Read the error and compare the new cuts with the
  independently retained old cuts before deciding what to do next. An
  absent, partial, or failed output is not a retained cut map; do not use
  it. Keep the old file.
- A verified cut does not make a multi-domain run atomic, attest to
  provider-side outcomes, or authorize a retry. Do not replace missing
  retained evidence with a cut taken from `inspect`. This option covers
  planned `run` only; the separate `guard` path uses independently retained
  budget positions instead.

## Move or resume a budgeted METRON installation

This is an optional, separate path for **one new static METRON installation**
with one compiled offer. It uses the existing audited world and the existing
call-budget ledger. It does not enroll or convert an installed JSON plan,
does not select multiple domains, and does not add work grants or services.
The normal `run` commands above still use world cuts and do not acquire a
call budget.

Generate a new workspace with `-guarded`. The local ORIGIN source must contain
`installation/callbudget` with the Position handoff API. If the source only
has the ordinary resident installation package, generate without `-guarded`
for the normal commands. There is no remote setup, account, model, or
payment in either supplied offer.

```sh
go run ./tools/resident-composition -source "$source_root" -destination "$workspace" -guarded
export GOMODCACHE="$workspace/cache"
cd "$workspace/operator"
```

Choose an absent directory for the installation and an **existing independent
location** to hold the position files. Substitute your local paths below.
The four commands work from the generated operator module; in PowerShell set
`$store` and `$positions` to the equivalent strings.

```sh
store="/local path/guarded-assay"
positions="/independent storage/assay"
go run . guard init    -offer assay -directory "$store" -save "$positions/P0.json"
go run . guard advance -offer assay -directory "$store" -expect "$positions/P0.json" -save "$positions/P1.json"
go run . guard advance -offer assay -directory "$store" -expect "$positions/P1.json" -save "$positions/P2.json"
go run . guard check   -offer assay -directory "$store" -expect "$positions/P2.json" -lab
```

- `init` creates `world/` and `budget/` and saves P0 without constructing
  or calling any provider. Each `advance` first checks the supplied position
  against both stores, then runs one phase with the selected authored
  provider and saves the new position to a new file. The operator will not
  overwrite any position, including P0. Keep the successful position files
  separately from both stores, not just in another folder in the same backup.
- `assay` prepares an unused sample in the first phase and measures `X=0`
  in the second. The explicit local trusted `-lab` view reports the verified
  sample state and measurements, not the resident's report or request text.
  `notebook` is the alternative, observing without using a sample. Use the
  same offer and compatible version when resuming. The supplied guarded
  example allows two phases, six provider entries in total. This is a
  count of local provider entries, not money, tokens, or upstream billing.
- To move after P1, stop the current writer and copy both `world/` and
  `budget/` together to a new location. Use `guard check` on the new
  location with the independently retained P1, then `guard advance` there
  with P1 and a new P2 path. Keep only one active writer. The older pair with
  newer P1 refuses; the newer pair with older P0 also refuses. Neither
  pairing enters a provider. The older pair with its older P0 can still
  look consistent: without newer independent evidence this tool cannot
  detect that rollback.
- If you have **independent** provider observations, provide
  `-receipts /independent/path/receipts.json` on `check` or `advance`.
  The file is a JSON array of the existing `callbudget.WorkReceipt` values,
  scoped to the budget and the actual work. A contradictory receipt refuses
  continuation, even on an otherwise matching pair. Receipts are not
  authenticated or generated by the composer and never authorize a retry.
- An interrupted or refused phase may leave charged work whose outcome is
  unknown. An empty or partial new position file is not a successor.
  Keep the previous position and both stores for diagnosis. Do not
  re-enroll, choose an older position, or resend unresolved work to get
  past a refusal. This is a clean handoff, not automatic recovery of a
  provider-side result or an exactly-once guarantee.


## Replace either author

1. Obtain the author's local Go module and its import path. It must export
   `Offer() installation.InstallationOffer` from the package you will import.
   It must build against the ORIGIN source selected by the operator.
2. In the operator module's `go.mod`, replace the old author's requirement
   and local replacement. A module at `authors.example/river-observer` might
   use `require authors.example/river-observer v0.0.0` and
   `replace authors.example/river-observer => "/path/to/river observer"`.
   The replacement names the directory with the author's `go.mod`, not
   necessarily its offer package directory. Relative replacement paths are
   resolved from the operator's module root.
3. Change the corresponding `notebook` or `assay` import in the operator's
   `main.go` to the new offer's package path. Keep the alias, or update the
   corresponding `Offer()` call in `registeredOffers`. Leave the other author
   and the explicit ORIGIN replacement alone.
4. Run `go run . offers` to check the new registration. Write a new plan with
   the new offer's exact tuple and supported phase limit, and explain it
   before running it in a new installation directory.
   Existing installations remain bound to their original manifests. The
   supplied `verify` command is a check of the supplied authors and plans;
   use the normal commands above for a substituted author.
