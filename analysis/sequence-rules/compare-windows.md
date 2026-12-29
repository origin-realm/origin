# Compare your own before/after scores

Run this from the directory containing `analysis/` (Node.js 20 or later):

```sh
node analysis/sequence-rules/compare-windows.mjs my-windows.json
node analysis/sequence-rules/compare-windows.mjs --help
```

Replace `my-windows.json` with the path to your UTF-8 JSON file, or save the example below with that name. The tool reads the file and writes one JSON result to standard output. Invalid input exits nonzero, reports an error to standard error, and writes no result.

## Prepare the input

1. Choose two windows around a change you already know about and name the unit of observation (for example, a task with a stable ID). For each row, decide the expected set of units before looking at their scores. Use that same set for both arms and both windows.
2. In each window, count units with one usable score for each arm (`leftCount` and `rightCount`). Pair on the unit ID. `paired` counts units with scores in both arms in that window; it does not count correct answers or total opportunities.
3. Compute `leftMean` and `rightMean` over the **same paired units in that window**, excluding unmatched scores from both means. When `paired` is zero, enter `null` for both means. Use the same score definition and scale in both windows. If the number of opportunities changes, choose a comparable score upstream (for example, the fraction of opportunities met per unit). `opportunitiesPerUnit` records your design; the tool does not normalize or reweight scores.
4. If you already have an interval for **left minus right** for a window, put its ordered endpoints in `interval`. Do not supply separate arm intervals. Omit the field rather than inventing an interval.

For example, save this synthetic input as `my-windows.json` and run `node analysis/sequence-rules/compare-windows.mjs my-windows.json`:

```json
{
  "unit": "exercise",
  "before": { "label": "Original instructions", "opportunitiesPerUnit": 1 },
  "after": { "label": "Revised instructions", "opportunitiesPerUnit": 2 },
  "comparisons": [
    {
      "left": "Plan A",
      "right": "Plan B",
      "expected": 6,
      "before": {
        "leftCount": 6, "rightCount": 6, "paired": 6,
        "leftMean": 0.25, "rightMean": 0.5, "interval": [-0.375, -0.125]
      },
      "after": {
        "leftCount": 6, "rightCount": 6, "paired": 6,
        "leftMean": 0.75, "rightMean": 0.5, "interval": [0.125, 0.375]
      }
    },
    {
      "left": "Plan C",
      "right": "Plan D",
      "expected": 6,
      "before": {
        "leftCount": 6, "rightCount": 6, "paired": 6,
        "leftMean": 0.75, "rightMean": 0.5, "interval": [0.125, 0.375]
      },
      "after": {
        "leftCount": 6, "rightCount": 6, "paired": 6,
        "leftMean": 0.625, "rightMean": 0.5, "interval": [0, 0.25]
      }
    }
  ]
}
```

Names and labels must not be blank, the two window labels must differ, and each row must have distinct arm names. An arm pair can appear only once, even with its sides swapped. Leading or trailing whitespace does not distinguish names. `expected` and `opportunitiesPerUnit` are positive safe integers. Counts are nonnegative safe integers; the two scored sets and their intersection must fit within `expected`. Means and interval endpoints are finite JSON numbers, with integer-valued readings within JavaScript's safe integer range. Unexpected fields and duplicate object member names are rejected.

## Read the result

- The first example row is `ordering: "reversed"`: the difference moves from −0.25 to +0.25. The second is `ordering: "same-direction"`: the observed differences are both positive, even though the after interval is `"includes-zero"`.
- Each window keeps its observed counts, the missing counts (`left`, `right`, `paired`, and `both`, where `both` counts units scored in neither arm), the paired means and difference, and the interval if supplied. `intervalRelation` is `"above"`, `"below"`, `"includes-zero"`, or `"not-supplied"`. An endpoint at zero counts as including zero. An omitted interval is not evidence either way.
- A row is `complete` and `comparable` only when both windows have all `expected` units paired. In a complete row a tie is `ordering: "tied"`, not `"same-direction"` and not a strict reversal. A partial row is `"not-comparable"` with `reversal: null`. Any paired means and intervals it reports refer to the supplied window data, not the whole expected population.
- For a complete row the adapter calls [the existing `findReversals` kernel](./reversals.mjs) at step `0` (before) and step `1` (after). `reversalEvidence` is its result: `coverage.paired` counts windows, not units; a witness lists mean values and companion scored-unit counts in left/right order. Incomplete rows have no kernel evidence.

The tool checks scored coverage, not answer quality, the validity of upstream scores or intervals, or that the records were actually paired as declared. It does not train a model, detect a change point, establish causation or learning, estimate uncertainty, or run a significance test.

## Use from JavaScript

```js
import { compareWindows } from './analysis/sequence-rules/compare-windows.mjs';

const result = compareWindows(input);
```

The exported function takes the same parsed JSON data and returns the result without reading files, mutating the input, or writing output.
