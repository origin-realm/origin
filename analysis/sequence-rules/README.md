# Sequence rules

Analyze one or two aligned, ordered records without a browser or a server. The module has no dependencies or file access. Use Node.js 20 or later for the examples.

A rule describes a selected quantity, an inclusive integer step window, and an inclusive threshold: `le` means at or below; `ge` means at or above. It counts matches and reports inclusive runs in the original step numbers. Missing or nonnumeric readings are unknown, never zero. Both unknowns and known nonmatches break runs. `origin` records where the condition was chosen; it does not change the analysis window.

With two paths, the result also looks for a difference in another declared quantity. It prefers the earliest step where both paths have equal, qualifying readings on the selected quantity. Otherwise it takes the earliest off-axis difference where both selected readings are known and at least one qualifies. If several other quantities differ at that step, their supplied order breaks the tie. `aside: null` means no eligible witness was found, not that the paths are equivalent.

## Read existing ORIGIN histories

Collect one native `show` view for each selected path. Use the same closed interval for both and set `--at` to its first step. The example assumes a Catchment root with `main` and `learner` both reaching step 7.

In PowerShell 7, replace the two example paths with the absolute paths to your ORIGIN console and the history root. Windows portable packages can name the console `ORIGIN-cli.exe`. If `origin-world` is installed on your PATH, you can set `$cli = 'origin-world'` instead.

```powershell
$cli = 'C:/path/to/ORIGIN-cli.exe'
$historyRoot = 'C:/path/to/histories'

& $cli --json list --root $historyRoot --world catchment > catalog.json
if ($LASTEXITCODE -ne 0) { throw 'Catalog read failed' }
& $cli --json show --root $historyRoot --world catchment --history main --at 1 --from 1 --to 7 > main.json
if ($LASTEXITCODE -ne 0) { throw 'Main history read failed' }
& $cli --json show --root $historyRoot --world catchment --history learner --at 1 --from 1 --to 7 > learner.json
if ($LASTEXITCODE -ne 0) { throw 'Learner history read failed' }
```

Use a single ordered set of quantity definitions from the matching world catalog: `quantities` if present, otherwise `metrics`. Do not concatenate the two lists. Keep the units as supplied.

With those exports in your working directory, save the following as `make-rule.mjs` at the source root and run `node make-rule.mjs` from the root:

```js
import { readFileSync, writeFileSync } from 'node:fs';
import {
  measureRule, packRule, ruleStops, seriesFromShow,
} from './analysis/sequence-rules/index.mjs';

const read = (path) => JSON.parse(readFileSync(path, 'utf8'));
const catalog = read('catalog.json');
const world = catalog.worlds.find(({ id }) => id === 'catchment');
const quantities = world.quantities ?? world.metrics;
const views = ['main.json', 'learner.json'].map(read);
const paths = views.map(({ history, head, digest }) => ({ name: history, head, digest }));
const series = seriesFromShow({ world: world.id, key: 'reserve', from: 1, to: 7, quantities, paths }, views);
const condition = { side: 'le', limit: 1, origin: 7 };

console.log(ruleStops(series));
console.log(measureRule(series, condition));
writeFileSync('reserve.rule.json', packRule(series, condition), { encoding: 'utf8', flag: 'wx' });
```

The start reading comes from the native snapshot state. Later readings come from event metrics. At a repeated clock step, the final recorded event supplies the effective values, even if it has a missing reading.

The view must include an event at `--from`, and the last event at that step must match the snapshot position. Native `show` can return a verified state at step 1 even when `--from 4` clips away the step-1 event; that is not a view of steps 1–7. The events must also reach the requested end. A missing interior step remains unknown: these views do not distinguish an original gap from an omitted interior event.

The adapter also rejects conflicting declarations, out-of-order events, and integer readings beyond JavaScript's safe integer range. It does not turn exact decimal strings into binary numbers.

## Find observed reversals

Start with a matching catalog and native `show` exports, not a `compare` or `compare-authors` summary. For this example, both Print Shop histories reach step 6, and `light_plate-true-at1` was forked from `main` at step 1 with `light_plate=true`.

Reuse `$cli` from the previous example and set `$pressRoot` to the absolute path of that Print Shop history root. Export to the separate files below so the Catchment files remain available.

```powershell
& $cli --json list --root $pressRoot --world press > press-catalog.json
if ($LASTEXITCODE -ne 0) { throw 'Print Shop catalog read failed' }
& $cli --json show --root $pressRoot --world press --history main --at 5 --from 5 --to 6 > press-main.json
if ($LASTEXITCODE -ne 0) { throw 'Print Shop main history read failed' }
& $cli --json show --root $pressRoot --world press --history light_plate-true-at1 --at 5 --from 5 --to 6 > press-light.json
if ($LASTEXITCODE -ne 0) { throw 'Print Shop light plate history read failed' }
```

With those three exports, run this as an ES module at the source root:

```js
import { readFileSync } from 'node:fs';
import { seriesFromShow } from './analysis/sequence-rules/index.mjs';
import { findReversals } from './analysis/sequence-rules/reversals.mjs';

const read = (path) => JSON.parse(readFileSync(path, 'utf8'));
const world = read('press-catalog.json').worlds.find(({ id }) => id === 'press');
const quantities = world.quantities ?? world.metrics;
const names = ['main', 'light_plate-true-at1'];
const views = ['press-main.json', 'press-light.json'].map(read);
const paths = views.map(({ head, digest }, index) => ({ name: names[index], head, digest }));
const series = seriesFromShow({ world: world.id, key: 'ink', from: 5, to: 6, quantities, paths }, views);
console.dir(findReversals(series, 'printed'), { depth: null });
```

The series must have two paths and the companion key must name a different declared quantity. The result has `coverage` and `reversals`. Coverage counts selected readings over the entire window: `paired` steps have two numeric readings, `missing` steps lack at least one, and `equal` counts only equal pairs within `paired`. Each reversal contains the `earlier` and `later` observations: `step`, `direction` (`left-higher` or `right-higher`), the selected `values`, and `companionValues`. Both pairs are ordered left, then right. In the example, ink changes from `[1, 2]` to `[1, 0]`, while the sheet counts change from `[5, 5]` to `[5, 6]`. A missing companion reading is `null` and does not affect whether an ink reversal is found.

A reversal pairs successive **unequal, comparable** observations with opposite directions. `between.missing` and `between.equal` independently mark any missing selected reading and any known equality strictly between those two steps. Missing is not equal. An empty `reversals` array means no reversal was observed; it does not imply complete readings, unchanging values, or equivalent paths. A reversal does not locate a continuous crossing, say that higher is better, or establish a cause.

For paired scores from two windows you define around a known change, see [Compare your own before/after scores](./compare-windows.md) or run `node analysis/sequence-rules/compare-windows.mjs --help`.

## Reopen a saved rule

`ruleLocator(ruleText)` describes what to obtain: world, quantity, unit, window, and the ordered history names, heads and whole-history digests. Re-run native `show` for the exact saved range against the intended histories and obtain the corresponding catalog. Do not substitute a newer head even if every value in the interval is unchanged.

With the saved rule and the freshly exported JSON files, save this as `reopen-rule.mjs` at the source root and run `node reopen-rule.mjs`:

```js
import { readFileSync } from 'node:fs';
import { measureRule, ruleLocator, seriesFromShow, unpackRule } from './analysis/sequence-rules/index.mjs';

const read = (path) => JSON.parse(readFileSync(path, 'utf8'));
const ruleText = readFileSync('reserve.rule.json', 'utf8');
const locator = ruleLocator(ruleText);
const world = read('catalog.json').worlds.find(({ id }) => id === locator.world);
const quantities = world.quantities ?? world.metrics;
const views = ['main.json', 'learner.json'].map(read);
const series = seriesFromShow({ ...locator, quantities }, views);
console.log(measureRule(series, unpackRule(ruleText, series)));
```

A compact locator from `describeRule` is only a search hint.

The rule file does not contain readings, the native journals, or a provenance proof. Matching fields cannot authenticate a copied JSON view or show who wrote a journal. Use the native replay against the actual records and keep separate provenance if the result matters. This module does not replace `compare` or `compare --original` for direct ancestry, experiment interpretation or replaying an original proposal. A v1 rule binds the selected unit, not the auxiliary quantity list or its ordering. Preserve the catalog and reader version separately if you need to reproduce an off-axis choice.

## Use another data source

Build a series with `world`, `key`, inclusive `from` and `to`, ordered `quantities: [{ key, unit }]`, and ordered `paths: [{ name, head, digest, lines }]`. Each `lines` entry maps the quantity key to an array whose first slot is step `from`. Omit missing values or represent them as `null`; do not compact the array. `head` must reach `to`. A generic source can provide its own opaque record revision in `digest`. Supply a meaningful step alignment and unit for both paths before comparing; this library does not align dates or grids, convert units, estimate uncertainty, or infer causation. For sampled measurements, ordinal runs are ranges of samples rather than continuous physical intervals.

Rules support one or two paths, at most 8,192 steps per window, and a maximum serialized size of 16 KiB.

## Check a reversal without native history

Save this as `check-reversal.mjs` at the source root and run
`node check-reversal.mjs`. It uses two short in-memory traces, not a
recorded experiment, a native binary, or the internal regression suite.

```js
import assert from 'node:assert/strict';
import { findReversals } from './analysis/sequence-rules/reversals.mjs';

const series = {
  key: 'ink',
  from: 5,
  to: 6,
  quantities: [{ key: 'ink' }, { key: 'sheets' }],
  paths: [
    { lines: { ink: [1, 1], sheets: [5, 5] } },
    { lines: { ink: [2, 0], sheets: [5, 6] } },
  ],
};
assert.deepEqual(findReversals(series, 'sheets'), {
  coverage: { paired: 2, missing: 0, equal: 0 },
  reversals: [{
    earlier: { step: 5, direction: 'right-higher', values: [1, 2], companionValues: [5, 5] },
    later: { step: 6, direction: 'left-higher', values: [1, 0], companionValues: [5, 6] },
    between: { missing: false, equal: false },
  }],
});
console.log('Sequence reversal: right higher at step 5, left higher at step 6.');
```
