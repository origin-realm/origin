# Winter Lab

Run two generations of an authored lakeside-camp simulation against weather you
supply. Use the same daily inputs and different planners, or compare speaking
and silent camps with identical starting conditions. The ORIGIN host records
private dawns, plans and settlements. It can reopen a durable run, independently
rederive its recorded consequences, and show how those same decisions fare
when selected direct aid is removed.

This is a rule-world test bed, not a climate model, a replication of a field
study, or a survival guide. The camp's populations, loads, resources and body
counters are authored parameters, not empirical estimates. No weather, external
comparison, historical decision journal, model receipt, or example outcome is
bundled. The new journal identity and input contract deliberately do not open
older recordings. Rules 1 journals from the unpublished English 1.0.0 preview
are also intentionally incompatible with rules book 1.1.0: the dawn receipts and
the wording of water-related evidence changed. Use a new run directory, or
retain that preview to read its journals. Rules 2 remains on rules book 2.0.0.

## Supply the weather

Prepare a UTF-8 JSON file from daily data you can use. The object has exactly
three fields:

| Field | Required value |
| --- | --- |
| `schema` | Integer `1`. |
| `rules` | Integer `1` or `2`, matching the run's suffix. |
| `days` | Array of 1 through 90 day objects in order. Its length is the actual season. |

Each day object has exactly these fields:

| Field | Required value |
| --- | --- |
| `day` | Integer, starting at 1 and increasing by one without gaps. |
| `air_millikelvin` | Positive signed-32-bit integer; Celsius is `(air_millikelvin - 273150) / 1000`. Rules 1 requires a multiple of ten to match its hundredth-degree input precision. Rules 2 accepts each millikelvin. |
| `snow_water_micrometres` | Nonnegative signed-32-bit integer (1 mm = 1,000 micrometres); zero means no snow for the melting rule. Supply snow-water equivalent, not snow depth. |

The command rejects missing, null, unknown or duplicate fields, wrong key case,
non-integer numbers, out-of-range values, invalid UTF-8 and extra JSON. The file
limit is 64 KiB. It does not fill gaps, choose a conversion or download data.
Keep the input with the journal. The checked weather values are bound to native
genesis, including future days; changing even one value creates a different
world, while JSON whitespace or key order does not. Resident views show snow-water
equivalent to the full declared micrometre; air is shown to the declared
precision of each rule set.

## Run, resume and verify

Use Go 1.23 or newer and the ORIGIN root containing this package. Take a new
empty directory for each independent run. Choose one of `pilot-v1`,
`speaking-v1`, `silent-v1`, `pilot-v2`, `speaking-v2`, or
`silent-v2`. Pilots have eight residents, the others 24. Silent runs refuse
speech and teaching but allow gifts and shared work.

```sh
go run ./cmd/winter-lab serve WEATHER.json RUN_DIRECTORY pilot-v2
go run ./cmd/winter-lab replay WEATHER.json RUN_DIRECTORY pilot-v2
go run ./cmd/winter-lab effects WEATHER.json RUN_DIRECTORY pilot-v2
```

Replace the file and directory arguments with your paths. The four modes are:

- `serve`: own or create `<run>.winterlab.journal` and exchange JSON lines
  with a caller. No external service, model or network is used by the command.
- `replay`: verify a complete journal against the same declared input and
  emit rederived journal evidence and outcomes as JSON. It never writes to the
  journal.
- `replay-prefix`: do the same for an intact unfinished journal; the open
  dawn, if any, is included and `Complete` is false. It does not repair torn
  records or accept a native prayer without its decision.
- `effects`: use only a complete, verified journal and recompute the
  recorded plans while omitting specific direct aid.

For `serve`, the caller should read each flushed JSON line before replying:

1. A line with `asks` gives one row per living resident, in ascending ID order.
   Each row contains `day`, `id`, `lane` (0 or 1, if you choose to route
   assignments), `prompt` and `input_sha256`. Route each prompt only to its
   intended planner. The trusted controller sees all asks; the prompts
   themselves contain only the resident's view.
2. Write one JSON array followed by a newline. Each item echoes the
   corresponding `day`, `id` and `input_sha256` and adds `pick`.
   `pick.days` must have exactly five strings for rules 1, two for rules 2,
   even if the end of the declared season is closer. Each string can contain
   at most 120 Unicode code points. The optional fields are `note` (a private
   reminder), `say` and `to` (a message and its recipient ID), and `teach`
   (a recipient ID); notes and messages are limited to 400 code points each.
   A recipient must be a different living resident at the same site for an
   interaction to succeed. Do not put billing fields, receipts, or metadata in
   answers. One input line is bounded by a 1 MiB scanner buffer.
3. If a client disconnects, the observed dawn is durable. Reopen with the
   same file, directory and run. The host emits the same ask rows and the
   number of already committed answers (`applied`); the caller must resend
   those exact answers in the full array. It must not recalculate them. The
   host refuses a replacement before appending other plans. Retain an answer
   array before sending it if you need to recover after a failure.
4. A final line has `done: true` and the native prefix anchor. Use `replay`
   for the result. A nonzero exit means the requested mode did not complete;
   do not shorten or guess a damaged journal.

Each accepted settlement records its entries, new body state and supporting
native positions. Replay verifies the anchored journal with ORIGIN, then
checks the dawn sequence, private observations, plans, and rederived settlements
against the recorded writes. `Rounds[].LookPositions`,
`Rounds[].EventPositions` and `Rounds[].SettlePosition` locate the decisions
that account for each interval.

## What the laws do

Both versions stage dawns before receiving any decisions, rotate who acts first
under contention, debit actual supplies, and keep death final. Text cannot
increase stock or revive a resident. Teaching requires the sender to already
know the skill; it cannot cascade during the same dawn. The simulation accounts
for remaining days after extinction without inventing residents or plans.

- **Rules 1:** up to two actions per day joined by `+`, committed for five
  days. Actions are `forage`, `hunt`, `gather-wood`, `make-spear`,
  `sew-coat`, `get-water`, `light-fire`, `warm`, `rest`,
  `walk:<site>`, and `give:<id>:<food|water|wood>`. The sites are
  `RockShelter`, `OpenWoods` and `Riverbank`. Unknown or empty actions
  are refused. Hunting uses a fixed day, resident, slot, site and snow
  calculation; a lit shared fire lasts up to three nights. Riverbank or an
  accessible lit local fire allows water collection without snow or wood. The
  fire waiver is not a record of snow melting. Elsewhere without fire access,
  getting water requires snow and one wood; only that branch melts snow.
  Without accessible fire, the cold penalty increases below -22 C.
- **Rules 2:** up to eight actions per day committed for two days. Actions
  spend time as well as resources; an empty day is allowed. The action list
  replaces `light-fire` with `watch-fire`, adds `preserve-meat`, and
  allows `give:<id>:meat`. Use `+` to join actions, and `*n` for a
  batch quantity from 1 to 99 where the action allows it. The site names are
  `RockShelter`, `OpenWoods`, `RiverTerrace`, `StoneSlope`,
  `PineValley` and `WindGap` (only the first two in pilots). Hunting
  must be the first action; co-located hunters combine force against the
  assigned 45 kgf threshold. Fresh shares are conserved and spoil after the
  second night if neither eaten nor preserved. At most two staffed shifts
  warm each site at night. Getting water requires existing snow, one wood
  and two hours regardless of site or fire shifts. The cold penalty increases
  below -20 C.

In `effects`, `Source` is the removed aid provider, or 0 for all other
providers to that receiver. The aid can be fire, a transfer, teaching, or
haul force in rules 2. `FirstDay` records first observed aid; `SourceDeed`
locates its settlement in the journal. `WouldDie` reports a model-world
death day under the fixed plans; zero means none within the checked period.
`CensoredAt` marks the first dawn at which a now-living shadow resident
lacks a recorded decision. The shadow stops rather than fabricating a decision.
The result does not remove the provider from the camp, adapt anyone's plan, or
establish a real-world causal conclusion.
