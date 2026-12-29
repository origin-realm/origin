# Run a study with your own inputs

Did a campmate's help change what happened **under the same plans**? Use your
own daily weather, write down the question and choices before the run, then
compare the verified settlement with its direct-aid counterfactual. This is a
study of an authored rule world, not a weather forecast or a field experiment.

## Bring the inputs

- A [Winter Lab weather file](README.md#supply-the-weather) with 1 through 90
  daily rows you can use. Choose a run with the same rule number.
- A UTF-8 plan file with `schema: 1`, a nonempty `question`, and an explicit
  `default` pick. Use optional `overrides` for chosen residents at chosen
  decision dawns. Each override names a day, resident ID and full replacement
  pick. The question is copied to the results; it does not control a resident.

For example, start with this plan for rules 1 and edit the question or
choices for your own case. It contains no weather data.

```json
{
  "schema": 1,
  "question": "Does access to a shared fire change which resident runs out of water?",
  "default": {
    "days": ["rest", "rest", "rest", "rest", "rest"]
  },
  "overrides": [
    {
      "day": 1,
      "id": 1,
      "pick": {"days": ["light-fire", "rest", "rest", "rest", "rest"]}
    },
    {
      "day": 1,
      "id": 4,
      "pick": {"days": ["get-water+sew-coat", "rest", "rest", "rest", "rest"]}
    }
  ]
}
```

Each pick is the [same object used by the native command](README.md#run-resume-and-verify):
rules 1 needs five daily strings, with decision dawns 1, 6, 11 and so on;
rules 2 needs two daily strings, with dawns 1, 3, 5 and so on. Use the same
length even at the end of a shorter season. A pilot has eight residents;
speaking and silent runs have 24. The driver sends a choice only when the
native world offers that resident a dawn. An override that never received a
dawn is reported as unused, not silently recorded as a decision.

## Run and read the evidence

With Python 3 and a trusted local Winter Lab executable, run the following.
Build the executable from the full Go source tree if you do not already have
one. Replace the placeholders with your paths; use an executable ending in
`.exe` on Windows. The output directory must not exist.

```sh
go build -o WINTER_LAB_EXECUTABLE ./cmd/winter-lab
python cmd/winter-lab/study.py --engine WINTER_LAB_EXECUTABLE --weather WEATHER.json --plan PLAN.json --run pilot-v1 --out NEW_DIRECTORY
```

The driver sends your picks to the native `serve` command with the receipts
it issues. It uses no model or service and does not implement the camp's
laws itself. After settlement it calls native `replay` and `effects`. Keep
the output directory with your run:

- `forcing.json` and `plan.json` are unchanged copies of the inputs.
- Keep the `.winterlab.journal` and the same rule implementation. The
  [native command](README.md#run-resume-and-verify) can independently verify
  this journal again; the JSON reports alone are not a journal.
- Use `replay.json` to see what happened and `effects.json` to examine
  fixed-plan counterfactuals. Match an effect's `SourceDeed` to a replay's
  `SettlePosition`, then read the recipient's day and benefit.
- `study.json` records the question, input and journal fingerprints, and
  unused overrides. It appears only after both reports returned successfully.
  If the run stops early, retain the input and any intact prefix; there is
  no completed study. Start a new directory for a fresh comparison.

## A check that can prove you wrong

In the rules-1 engineering check, seven declared days at the authored
cold cutoff of 251,150 mK with **zero snow** and the choices above produce
water through a shared-fire waiver. Resident 4 survives the factual run; in
the fixed-plan counterfactual removing resident 1's aid, that resident dies
of dehydration on day 7. At zero snow the evidence must not say that snow
melted. In rules 2, a fire shift cannot stand in for the snow and wood needed
to get water. These are predictions of the authored rules for a deliberately
chosen test input, not measurements, and do not have to hold for your weather
or plans.

In your own results, start with what the ledger recorded. A different plan,
different weather or different rule set is a different case. If
`CensoredAt` is nonzero, the counterfactual lacked a recorded choice from
somebody alive in that branch: do not read the absence of a death as
survival beyond that day. Even when a result is uncensored, the comparison
does not tell you how people would replan with the help removed.
