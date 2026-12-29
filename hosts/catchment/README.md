# Catchment host

The host keeps its experiment receipts and checkpoints readable.

Catchment is a deterministic, offline host built on ORIGIN's
exported Realm, kernel, CHRONOS, and `nous/resident` attempt APIs. It models one
small freshwater catchment near the authored Basalt Cove setting. It does not
mount canonical Terra, reproduce the full Earth, or claim calibrated hydrology.

The numeric model is authored and dimensionless. The five numeric world
components are carried reserve, effort, hidden catchment store, hidden
obstruction, and a transient inspection reading. Identity, life state, and
location remain mandatory Realm structure. The resident sees only reserve,
effort, and reading. Store and obstruction are absent from its instructions and
fixed four-choice menu.

The qualitative provenance is the USGS description of runoff: rainfall,
antecedent conditions, drainage, and storage affect surface runoff. The source
does not justify Catchment's constants, obstruction rule, effort model, or
clock: [Runoff: Surface and Overland Water Runoff](https://www.usgs.gov/water-science-school/science/runoff-surface-and-overland-water-runoff).

## Run it

From the root of a complete ORIGIN checkout, use a fresh output directory whose
parent already exists:

```powershell
go run ./hosts/catchment/cmd/catchment new -out C:\temp\catchment-run
go run ./hosts/catchment/cmd/catchment run -out C:\temp\catchment-run -pause 3
go run ./hosts/catchment/cmd/catchment resume -out C:\temp\catchment-run
go run ./hosts/catchment/cmd/catchment verify -out C:\temp\catchment-run
```

If you are already in `hosts/catchment`, substitute `go run ./cmd/catchment`
for `go run ./hosts/catchment/cmd/catchment` in these commands. The output
directory and flags do not change.

`run -pause N` saves the proposal for moment `N` before submission and exits.
`resume` must run in another process for the restart demonstration. It restores
the saved `resident.Record`, calls `Propose` with no provider to recover the
already saved answer, submits it, and uses the deterministic policy only for
later decisions. `verify` replays the complete journal through a fresh runtime;
its code has no provider parameter and prints `provider_route=disabled`.

### Change the source of one untouched decision

Start from the same default Catchment rules and observed experience, not from a
saved proposal. From the complete checkout root, use fresh paths whose parent
already exists:

```powershell
$prefix = 'C:\temp\catchment-prefix'
$control = 'C:\temp\catchment-control'
$external = 'C:\temp\catchment-external'
go run ./hosts/catchment/cmd/catchment new -out $prefix
go run ./hosts/catchment/cmd/catchment cut -out $prefix -at 3
go run ./hosts/catchment/cmd/catchment verify -out $prefix -at 3
```

Continue only after successful verification. `cut -at 3` completes moments
0-2 without asking about moment 3. `run -pause 3` is different: it already
saves an answer for moment 3. Stop all writers and copy the entire clean
directory twice, to fresh destinations. Keep the parent unchanged:

```powershell
Copy-Item -LiteralPath $prefix -Destination $control -Recurse
Copy-Item -LiteralPath $prefix -Destination $external -Recurse
go run ./hosts/catchment/cmd/catchment cut -out $control -at 4
go run ./hosts/catchment/cmd/catchment ask -out $external -at 3 -source YOUR-SOURCE-ID -version YOUR-SOURCE-VERSION
```

`ask` asks exactly once and completes exactly one moment. It prints one JSON
`provider_request` with the same petition a Go decision source receives, then
waits for one offered ID on standard input. The petition contains the resident's
authorized observation, explicit memory in the instruction, and offered choices.
Give only that petition to your authorized source and return its actual choice.
The command has no network route; it does not disclose the full journal,
submission envelope, or power to act. Its next successful line is the settled
receipt, not a pending acknowledgement.

```powershell
go run ./hosts/catchment/cmd/catchment verify -out $control -at 4
go run ./hosts/catchment/cmd/catchment verify -out $external -at 4
go run ./hosts/catchment/cmd/catchment verify -out $prefix -at 3
```

Compare the receipt's proposed action, outcome, and relevant settled state. If
both sources chose the same action, report that; different sources need not
produce different histories. The two output directories are isolated copies
with the same resident and run identities, not branches in an installed world
catalogue. Do not merge them.

`source-003.json` and `source-003.json.sha256` retain the host's declared
source ID/version and the exact pre-action binding before the request leaves
the runner. Keep both files together with the native journal and attempts.
Verification reconstructs the prefix, explicit memory, frozen request and
petition without calling any source, then checks the saved proposal against its
exact recorded outcome. An incomplete or inconsistent binding is refused. A
count of zero verified bindings means no source provenance was established; the
runner cannot detect removal of all source evidence from an otherwise complete
old-style directory. Keep independently held copies if you need that assurance.
Even a matching binding does not independently authenticate the source label,
verify a model's identity, or tell you why it chose an action.

If stdin closes, the process stops, or the outcome is unknown after request
entry, keep the stopped files. Do not repeat the request under another name,
version, or copied cut. A restored provider-started, submission-started, or
unresolved submitted attempt is not proof of no effect. Check the available
history and report an unresolved outcome as unknown.

`resume` can settle a fully saved proposal without asking again **only if it
can acquire the attempt lock**. A legacy `attempts/.resident-attempts.lock`
can cause the same refusal while the previous writer is running and after
it has exited without releasing the lock. A successful read does not
distinguish the two. If the lock blocks resumption, stop. Do not remove the
marker or use `ask` to replace the saved proposal.

To embed the same entry in Go, pass a trusted `oracle.Oracle` to
`AdvanceWithSource`. Its `Commune` receives the frozen native petition and can
return only a choice; the host keeps submission and world advancement.

The resident-consequence experiment has a separate sealed configuration and
does not change the default commands above:

```powershell
go run ./hosts/catchment/cmd/catchment experiment-new -out C:\temp\catchment-experiment -profile current -policy adaptive
go run ./hosts/catchment/cmd/catchment experiment-run -out C:\temp\catchment-experiment -pause 6
go run ./hosts/catchment/cmd/catchment experiment-resume -out C:\temp\catchment-experiment
go run ./hosts/catchment/cmd/catchment experiment-verify -out C:\temp\catchment-experiment
```

`experiment-new` requires one of the fixed profiles `current`, `shifted`,
`clustered`, or `sparse`, and one of the policies `baseline` or `adaptive`.
The profiles use rain moments `{2,7,11}`, `{4,9,13}`, `{5,6,7}`, and `{3,12}`
respectively. `experiment-run` and `experiment-resume` load that sealed
configuration; either accepts an optional `-pause MOMENT`. The experimental
`verify` path is provider-free as well.

For each completed action, the adaptive policy retains the authorized Percept
captured before that action and the public outcome recorded afterward. Later
decisions reconstruct a bounded predicate from this ordered experience. Earlier
entries are never backfilled from later or hidden state. Verification uses the
existing Go runtime to recapture each historical decision input before its action.
After a real collect refusal, its eligible exploration rule permits at most one
avoided baseline collect before the next collect probe. This is a fixed bound
for this experiment, not a claim of optimal exploration.

The experiment is finite and deterministic: sixteen moments, four fixed
authored forcing profiles, and two policies. Its predeclared measurements are
the sum of end-of-moment carried reserve, final reserve and effort, granted and
denied collects, and the first policy divergence. These runs do not establish
unseen generalization or learning superiority; record outcomes from the sealed
artifacts rather than treating this README as a result.

### Pass on a collect lesson

The next keeper can opt in once, when creating an adaptive experiment. Use an
unseeded donor that finished the same profile and actually had a collect denied:

```powershell
go run ./hosts/catchment/cmd/catchment experiment-new -out C:\temp\donor -profile current -policy baseline
go run ./hosts/catchment/cmd/catchment experiment-run -out C:\temp\donor
go run ./hosts/catchment/cmd/catchment experiment-new -out C:\temp\recipient -profile current -policy adaptive -learn-from C:\temp\donor
go run ./hosts/catchment/cmd/catchment experiment-run -out C:\temp\recipient -pause 6
go run ./hosts/catchment/cmd/catchment experiment-resume -out C:\temp\recipient
go run ./hosts/catchment/cmd/catchment experiment-verify -out C:\temp\recipient
```

Import replays the donor and checks its attempts and memory before creating the
recipient. It pins the source config and journal head, plus the moment, delivery
ID, and observation hash for each collect witness. The recipient learns from
those observed grants and denials in order through the existing NOUS predicate,
then from its own attempts. Neither the donor's hidden world state nor its rain
schedule is passed to the policy. The bound of at most one avoided collect
between local probes still applies.

The lesson is sealed in `experiment.json` and in initial host memory; no donor
path is stored or needed for restart or replay. Keep the donor archive to audit
the original evidence: the local seal detects changes, not authorship. In an
action's memory, `handoff_changed_choice` means that removing the lesson while
holding this decision's current percept and local history fixed changes the
choice. It is not a claim that the new choice improves the whole run.

The output directory has fixed children:

- `aion.json`: the sealed authored Realm;
- `world.jsonl`: the persistent authoritative CHRONOS journal;
- `attempts/catchment-NNN.jsonl`: revisioned resident attempt records;
- `memory.jsonl`: host-managed operational memory, kept outside world truth.
- `experiment.json`: the sealed fixed profile and policy, present only on the
  explicit experimental path.

The program refuses output reuse, resolved path aliases, missing/empty/torn
world or memory journals, malformed attempt journals, changed saved input,
conflicting future attempts, and an incomplete run presented to `verify`.
Each memory line must contain exactly one JSON value. Every revision, including
the initial empty memory, must match reconstruction from authorized history.
Refusals leave the inspected input bytes unchanged.

## Author a Catchment host

To change the rules in your own module, follow the [Catchment authoring guide](../../docs/extend/README.md#change-when-it-rains-in-catchment). From the root of
a complete ORIGIN source checkout, run:

```text
python scripts/new-catchment-host.py <fresh-outside-source-dir>
```

Replace the placeholder with a fresh directory outside the checkout. Edit
`law.go` in the generated, independent Go module. Keep the complete checkout
available; the generated module still depends on it.

## Authored rules

There are sixteen moments. The world driver runs before the resident action. It
clears the transient reading and consumes one reserve when any remains. Rain at
moments 2, 7, and 11 adds four store units after a cleared obstruction or one
unit while obstructed, capped at eight. Overflow is reported explicitly.

- `inspect` costs one effort and exposes obstruction as the transient reading.
- `collect` costs one effort and transfers exactly two units from store to
  reserve. It creates no water.
- `clear` costs three effort and sets obstruction to zero. It changes no stored
  water until later rain.
- `rest` restores two effort up to the cap of five.

Initial state is reserve 4, effort 1, store 2, obstruction 1, reading absent
(`-1`). Reserve and store are capped at eight. Every action remains offered in
the same order with the same description. Resource refusals use coarse public
reasons and have no resident-action writes, while the earlier driver deed for
that moment remains authoritative.

The policy parses the sealed provider petition produced by `resident.New`. It
uses the current authorized reading when present, otherwise the explicit memory
summary. It rests when inspection or clearing is unaffordable, collects when
the visible reserve is low, and never calls `Behold`. There is no moment-to-answer
table. Memory stores the full authorized inspection Percept and acknowledged
public action outcomes with moment references. Resume reconstructs that memory
from exact attempt inputs and committed history before admitting new work.

## Evidence and limits

Internal regressions cover memory ablation before proposal, hidden-state
indistinguishability before inspection, delayed rain effects, repeated refusal
followed by recovery, unoffered labels, closed inputs, output reuse and aliases,
and a two-process pause/resume comparison. The comparison checks the full world
and memory bytes and each saved request and proposal against an uninterrupted
run. Submission receipt serials are operational channel metadata; the host uses
one channel per decision so those bytes are stable across restart too.

In the default run, inspection at moment 0 supports clearing at moment 3 even
after the current reading has disappeared. The later rain at moment 7 captures
four units instead of one. Collection fails at moments 6, 10, 14, and 15 because
the hidden store cannot supply two units. The run ends with reserve 0 and store
1: completion of the experiment does not mean sustained survival.

The experiment does not show general planning, realistic resident physiology, lifecycle death/resurrection,
saltwater dynamics, uncertain weather, or a reusable NOUS semantic-memory
system. A remembered observation is evidence about an earlier moment, not
current world truth.
