# Check a bounded experiment

Separate a checked counter-machine claim, an exact grid score, and an observed difference between records before using any of them to make a decision.

These source tools accept different inputs and offer different evidence. Use the [Go module setup](use-go.md) for Go examples, and use Node.js 20 or newer for the sequence reader.

## Check a counter-machine claim rather than a long trace

Import `github.com/origin-realm/origin/lab00/counter`. A machine is a string of underscore-separated instructions labeled internally A through Z in their written order. Registers are numbered 0 through 25. In `0+B_0-BC_1+*`, the first instruction increments register 0 and jumps to B. B decrements register 0 and goes to B when nonzero, or goes to C on zero; C increments register 1 and halts. The certificate starts from the all-zero registers. Replace the string with the machine you actually want to test.

```go
machine, err := counter.Parse("0+B_0-BC_1+*")
if err != nil {
    return err
}
proof := counter.Search(machine, counter.SearchOptions{
    Parameters: 3,
    Stride: 4,
    Modulus: 6,
    Deadline: time.Now().Add(10 * time.Second),
})
if proof == nil {
    return fmt.Errorf("unknown: search found no certificate")
}
decision, err := counter.Check(proof)
fmt.Println(string(decision))
return err
```

The fragment uses `fmt` and `time` from the standard library, inside a function that returns an error. This small machine reaches halt; for a verified result require `accepted:true` and `verdict:"halts"`, not simply a successful call to the searcher. For certificates from another source, match the certificate's `machine` field to your exact assigned string as well as checking the intended verdict. `Check` verifies the certificate it is given, not that you chose the correct problem.

The other accepted verdicts are `nonhalts` and `rule`. A valid reachable rule is not a nontermination proof. If the search finds no certificate, the answer is unknown: it has not shown that the machine halts or that it runs forever. A timed-out run or rejected certificate also proves neither claim. When you pass a positive `PrefixSteps`, `SearchWithStatus` can distinguish a concrete prefix hitting its step budget or entry limit from timeout or a continuing loop without a certificate. That limit counts original instructions and does not bound symbolic induction.

`lab00/counter/cmd/counter` is the source command package for manually examining a machine (`look`, `run`), seeking a certificate (`search`), or submitting evidence to the checker (`check`, `relay`). Its input shapes, limits and exit behavior are documented in `lab00/counter/README.md` within the source. In a Go host, use `CheckRelay` for a JSON object containing the prior `rule` certificate and the new `proof`; it checks the earlier rule again and requires a witnessed non-base-case use. `lab00/counter/precedent.Transfer` and `TransferPair` generate candidate hints from a source rule for a target machine; a hint on its own is not a checked target certificate.

### Propose with Python, then check in a separate process

A complete source copy includes `lab00/counter/prove.py` and `lab00/counter/checker.py`. Both use Python 3 and its standard library; this route does not need the Go command. Start Bash at the source root, create a fresh scratch directory with `out="$(mktemp -d)"`, and save the JSON below as `request.json` in that directory. The `machine` and English `lines` are the known nontermination example from the source guide `docs/research/counter.md`: one family declaration, four proposed macros, and one recurring shape.

```json
{
  "machine": "0+B_1-HC_0-DB_0-IE_1-*F_1+G_2-FB_2+A_1+C",
  "lines": [
    "let P=0:2P+1",
    "B [a,n,c] -> B [a+n,0,c+n]",
    "C [2n,b,c] -> C [0,b+n,c]",
    "F [0,b,n] -> F [0,b+n,0]",
    "C [P+1,0,c] -> C [1,0,c+P]",
    "shape C [P+1,0,P+1]"
  ]
}
```

Pass the proposal to the producer, extract its whole-machine certificate, then feed only that certificate to the independent checker:

```bash
(
  set -e -o noclobber
  python3 -B lab00/counter/prove.py < "$out/request.json" > "$out/proposal.json"
  python3 -B - "$out" <<'PY'
import json
import sys
from pathlib import Path

out = Path(sys.argv[1])
request = json.loads((out / "request.json").read_text(encoding="utf-8"))
proposal = json.loads((out / "proposal.json").read_text(encoding="utf-8"))
proof = proposal.get("certificate")
if not proposal.get("ok") or not isinstance(proof, dict) or proof.get("machine") != request["machine"]:
    raise SystemExit("No whole-machine certificate for the requested machine")
with (out / "proof.json").open("x", encoding="utf-8") as result:
    json.dump(proof, result)
PY
  python3 -B lab00/counter/checker.py < "$out/proof.json"
)
```

For these known rules, the check should report `"accepted":true` and `"verdict":"nonhalts"`. Inspect the JSON: exit status 0 can also accompany `"accepted":false`. With a different proposal, `"ok":true` can still come with a null whole-machine certificate. An accepted `rule` is only a reachable rule. Rejection is about the supplied proof, and exit status 3 with no verdict means checking was interrupted by a resource guard. Neither decides the machine. Similarly, the Go searcher's `unknown` means it did not find a certificate; giving the producer known rules is not discovery by search. For someone checking your result, send the exact machine string and extracted `proof.json` so they can match the machine and rerun the checker without trusting the producer or seeing its proposal.

## Measure in an exact but deliberately small domain

For raw nonnegative integer heights, use `github.com/origin-realm/origin/lab00/n2grid`. Give `n2grid.Read(root, relative)` a static evidence directory and a relative path to a headerless file of one to `n2grid.MaxBins` little-endian signed 64-bit words. Heights must be nonnegative and total mass nonzero. Or take your existing bytes to `n2grid.ObserveI64LE(raw, nil)`. This calculates the exact coefficients of the zero-extended array convolved with itself; it does not assume circular indexing. Pass a callback instead of `nil` to receive the coefficients in index order. Copy a coefficient using `new(big.Int).Set(coefficient)` if retaining it, and discard observations if scoring fails.

Use the report's `input_sha256` to identify the bytes examined, and read `mass`, `row_sum` and `peak` as decimal strings, not floating-point values. One cross-check is that total coefficient sum equals squared mass. `first_peak_index` and `peak_ties` tell you whether the first maximum was unique. This report describes the raw array; it is not a challenge receipt or an optimality proof. Keep the evidence and chosen search limits if using a separate transfer search; falling short under a work limit does not prove no improvement exists. `lab00/evidencepath` locates static evidence paths for these readers, not a live file confinement service. `lab00/radix2` supplies this research code's in-place modular transform; use the grid interface unless you can supply and verify the transform's size, field and generator assumptions.

For an exact **synthetic intervention** rather than measured grid data, `kosmos/aions/metron` supplies a finite laboratory. `metron.ParseCase("X_to_Y,2,-1")` gives a member of its declared family. With that case, `metron.Measure(c,"X",2)` gives exact `Rat` values `2/1` and `3/1`. Switch to `Measure(c,"Y",1)` and obtain `1/1` for X and Y. The allowed interventions are X in {0,1,2} and Y in {0,1}; use `ProbeOffered` before issuing one. The counterfactual `ValidationQueries` domain is not the offered probe menu. These are properties of known synthetic instruments, not a general method to identify empirical causal laws.

## Measure and reopen a rule from Catchment

`analysis/sequence-rules/index.mjs` is a JavaScript source module, not a Go import. You need Node.js 20 or newer, a source copy containing that file, and a Catchment history with `main` reaching step 3. If you do not have a history yet, follow the [Bash first run](../start/first-run.md) to set `bin`, `work` and `history` and record those steps. The commands below only read the history.

In Bash on Linux, set `origin_src` to the absolute directory containing the ORIGIN source `go.mod`; if you are already there, use `origin_src="$PWD"`. Then export the catalog and one verified window into a fresh directory outside the source:

```bash
mkdir "$work/sequence-rule" &&
  cd "$work/sequence-rule" &&
  "$bin" --json list --root "$history" --world catchment > catalog.json &&
  "$bin" --json show --root "$history" --world catchment --history main --at 1 --from 1 --to 3 > main.json
```

Continue only if both exports succeeded. Save this as `reserve-rule.mjs` in that directory. The same script measures and packages a rule for reserve at or below 1, or reopens the file against a new export of the very same history.

```js
import { readFileSync, writeFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

const [source, viewPath, mode] = process.argv.slice(2);
if (!source || !viewPath || !['save', 'reopen'].includes(mode)) {
  throw new Error('usage: node reserve-rule.mjs SOURCE_ROOT VIEW_JSON save|reopen');
}

const moduleURL = pathToFileURL(resolve(source, 'analysis/sequence-rules/index.mjs'));
const { measureRule, packRule, ruleLocator, seriesFromShow, unpackRule } =
  await import(moduleURL.href);
const read = path => JSON.parse(readFileSync(path, 'utf8'));
const view = read(viewPath);
const filename = 'reserve.rule.json';
const saved = mode === 'reopen' ? readFileSync(filename, 'utf8') : null;
const request = saved === null ? {
  world: 'catchment', key: 'reserve', from: 1, to: 3,
  paths: [{ name: 'main', head: view.head, digest: view.digest }],
} : ruleLocator(saved);

const world = read('catalog.json').worlds.find(({ id }) => id === request.world);
if (!world) throw new Error('Selected world is missing from the catalog');
const series = seriesFromShow({ ...request, quantities: world.quantities ?? world.metrics }, [view]);
const condition = saved === null
  ? { side: 'le', limit: 1, origin: 3 }
  : unpackRule(saved, series);

if (saved === null) writeFileSync(filename, packRule(series, condition), { flag: 'wx' });
console.log(JSON.stringify(measureRule(series, condition)));
```

Run both modes from the export directory:

```bash
(
  set -o noclobber
  node reserve-rule.mjs "$origin_src" main.json save > measured.json &&
    "$bin" --json show --root "$history" --world catchment --history main --at 1 --from 1 --to 3 > main-again.json &&
    node reserve-rule.mjs "$origin_src" main-again.json reopen > reopened.json &&
    cmp measured.json reopened.json
)
```

A successful comparison is silent. In `measured.json`, inspect `rows[0].count`, `unknown`, `first` and `runs`; each run is an inclusive pair in the original step numbers. A known reserve not meeting the threshold and a missing reading both break a run, but only a missing or unusable reading is unknown. With one path `aside` is null. The saved rule's `origin` records where the condition was chosen; it does not shift the range.

Use the same starting step for `--at` and `--from`. The adapter checks the start event against the snapshot position and requires events to reach `--to`. At the start it reads the snapshot; afterward it reads event metrics, using the last event at each repeated step even if that event lacks the reading. An interior gap stays unknown. Keep the original export and catalog: if the head or whole-history digest changed, reopen against the original captured view rather than treating the newer export as the same source. The rule binds the selected unit and ordered source identities, not auxiliary catalog ordering, original readings, or authenticated provenance. Matching exported JSON is not a substitute for native journal replay.

## Apply the same API to other ordered records

For non-ORIGIN data, assemble a series with `world`, `key`, inclusive `from` and `to`, ordered `quantities: [{ key, unit }]`, and one or two ordered `paths: [{ name, head, digest, lines }]`. Each `lines[key]` array starts at `from`. Represent absent readings as `null` or missing indexes without compacting the array. Align your records and units first. A generic source can provide its own stable revision in `digest`; `head` must reach `to`. Measure with `measureRule(series, { side, limit })`, package with `packRule(series, { side, limit, origin })`, and reopen against the same inputs with `unpackRule(text, series)`. The window can span at most 8,192 steps and the rule can occupy at most 16 KiB.

With two paths, `aside` can identify a difference on another declared quantity and prefers a step with equal qualifying values on the selected quantity. No aside does not imply equivalent paths. To find changes in which path is higher, use `findReversals(series, companionKey)` from `analysis/sequence-rules/reversals.mjs`. Its `coverage` distinguishes paired readings from gaps; witnesses bracket observed steps, not a continuous crossing or the cause of a change.

### Compare paired scores before and after a known change

Use `analysis/sequence-rules/compare-windows.mjs` when you already have two windows and want to know whether one arm outranked another in both. Unlike `findReversals` on an ordered trace, this command accepts **two summaries**, not raw rows. It needs Node.js 20 or newer and a source copy containing `compare-windows.mjs` and its sibling `reversals.mjs`. It needs no ORIGIN command, world history, npm install or network connection.

For each comparison, decide the expected set of unit IDs before measuring scores. Use that same set for both windows and both arms; pair records by ID within each window. Count usable scores in each arm as `leftCount` and `rightCount`, and the intersection as `paired`. Compute both means over that intersection only; when `paired` is zero, both means must be `null`. Use a comparable score scale across windows. `opportunitiesPerUnit` describes your design, but does not normalize or reweight the scores. An optional `interval` is your already computed interval for **left minus right**, not one interval per arm.

Save your summaries as a UTF-8 JSON file. This one-row example from the source guide shows the required fields:

```json
{
  "unit": "exercise",
  "before": { "label": "Original instructions", "opportunitiesPerUnit": 1 },
  "after": { "label": "Revised instructions", "opportunitiesPerUnit": 2 },
  "comparisons": [
    {
      "left": "Plan A", "right": "Plan B", "expected": 6,
      "before": {
        "leftCount": 6, "rightCount": 6, "paired": 6,
        "leftMean": 0.25, "rightMean": 0.5, "interval": [-0.375, -0.125]
      },
      "after": {
        "leftCount": 6, "rightCount": 6, "paired": 6,
        "leftMean": 0.75, "rightMean": 0.5, "interval": [0.125, 0.375]
      }
    }
  ]
}
```

From the source root, set `windows_file` to the absolute path to your JSON file and run:

```bash
node analysis/sequence-rules/compare-windows.mjs "$windows_file"
```

Pass just `--help` instead of a file for usage. Success writes one JSON object to stdout; an invalid file exits nonzero with a diagnostic on stderr and no result. Check field names and keep counts and their intersection within `expected`. Expected units and opportunities must be positive safe integers; counts must be nonnegative safe integers. Score values must be finite, with integer-valued scores within JavaScript's safe-integer range. Window labels and arm names must be distinct where compared, and a pair cannot be repeated with its sides swapped. The CLI rejects unexpected fields and duplicate JSON member names.

Read each object in `comparisons`:

- `before` and `after` report counts, `missing` counts (including `both`, scored in neither arm), the paired means, and their `difference`. `intervalRelation` is `above`, `below`, `includes-zero` or `not-supplied`; that classification is separate from the ordering.
- A row is `comparable` only when all expected units were paired in **both** windows. The example gives differences of -0.25 and +0.25 and `ordering: "reversed"`. Complete rows can also be `same-direction` or `tied`. A partial row remains `not-comparable` with `reversal: null`, even when its observed paired differences have opposite signs.
- In `reversalEvidence`, `coverage.paired` counts windows, not units. A witness uses steps 0 and 1 for before and after and reports both the means and the scored-unit counts, in left/right order. Partial rows have no such witness.

For a source-root ES module, import `{ compareWindows }` from `./analysis/sequence-rules/compare-windows.mjs` and pass it the parsed object; it does not read files or write output. Keep the actual pairing records and scoring rules independently. The tool checks summary consistency, not whether the IDs really pair as claimed, the validity of a supplied interval, statistical significance, or whether a known change caused the observed difference.
