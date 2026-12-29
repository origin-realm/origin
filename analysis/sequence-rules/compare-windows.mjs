import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
import { findReversals } from './reversals.mjs';

const usage = 'Usage: node analysis/sequence-rules/compare-windows.mjs <file.json>';
const scoreKey = 'paired-mean';
const countKey = 'scored-unit-count';

function checkShape(value, path, required, optional = []) {
  if (value === null || typeof value !== 'object' || Array.isArray(value)) {
    throw new TypeError(`${path} must be an object`);
  }
  for (const key of required) {
    if (!Object.hasOwn(value, key)) throw new TypeError(`${path}.${key} is required`);
  }
  for (const key of Object.keys(value)) {
    if (!required.includes(key) && !optional.includes(key)) {
      throw new TypeError(`${path} has an unknown field: ${JSON.stringify(key)}`);
    }
  }
}

function label(value, path) {
  if (typeof value !== 'string' || !value.trim()) {
    throw new TypeError(`${path} must be a non-empty string`);
  }
  return value;
}

function positiveInteger(value, path) {
  if (!Number.isSafeInteger(value) || value <= 0) {
    throw new RangeError(`${path} must be a positive safe integer`);
  }
  return value;
}

function count(value, expected, path) {
  if (!Number.isSafeInteger(value) || value < 0 || value > expected) {
    throw new RangeError(`${path} must be a safe integer between zero and expected`);
  }
  return value;
}

function reading(value, path) {
  if (!Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value))) {
    throw new RangeError(`${path} must be a finite number within the safe numeric range`);
  }
  return value;
}

function windowMetadata(value, path) {
  checkShape(value, path, ['label', 'opportunitiesPerUnit']);
  return {
    label: label(value.label, `${path}.label`),
    opportunitiesPerUnit: positiveInteger(value.opportunitiesPerUnit, `${path}.opportunitiesPerUnit`),
  };
}

function intervalSummary(value, path) {
  if (!Object.hasOwn(value, 'interval')) return { interval: null, intervalRelation: 'not-supplied' };
  const { interval } = value;
  if (!Array.isArray(interval) || interval.length !== 2
    || !Object.hasOwn(interval, 0) || !Object.hasOwn(interval, 1)) {
    throw new TypeError(`${path}.interval must have two numeric endpoints`);
  }
  const low = reading(interval[0], `${path}.interval[0]`);
  const high = reading(interval[1], `${path}.interval[1]`);
  if (low > high) throw new RangeError(`${path}.interval endpoints must be ordered`);
  let intervalRelation = 'includes-zero';
  if (low > 0) intervalRelation = 'above';
  if (high < 0) intervalRelation = 'below';
  return { interval: [low, high], intervalRelation };
}

function summarizeWindow(value, expected, path) {
  checkShape(value, path, ['leftCount', 'rightCount', 'paired', 'leftMean', 'rightMean'], ['interval']);
  const leftCount = count(value.leftCount, expected, `${path}.leftCount`);
  const rightCount = count(value.rightCount, expected, `${path}.rightCount`);
  const paired = count(value.paired, expected, `${path}.paired`);
  // Avoid adding two potentially large counts: the left-only units must fit outside the right arm.
  if (paired > Math.min(leftCount, rightCount) || leftCount - paired > expected - rightCount) {
    throw new RangeError(`${path} counts do not fit the expected population and paired intersection`);
  }

  let { leftMean, rightMean } = value;
  let difference = null;
  if (paired === 0) {
    if (leftMean !== null || rightMean !== null) {
      throw new TypeError(`${path} means must both be null when there are no pairs`);
    }
  } else {
    leftMean = reading(leftMean, `${path}.leftMean`);
    rightMean = reading(rightMean, `${path}.rightMean`);
    difference = reading(leftMean - rightMean, `${path} left-minus-right difference`);
  }

  return {
    leftCount,
    rightCount,
    paired,
    missing: {
      left: expected - leftCount,
      right: expected - rightCount,
      paired: expected - paired,
      both: expected - rightCount - (leftCount - paired),
    },
    leftMean,
    rightMean,
    difference,
    ...intervalSummary(value, path),
    complete: paired === expected,
  };
}

function compareOrdering(before, after) {
  if (!before.complete || !after.complete) {
    return {
      complete: false,
      comparable: false,
      reversal: null,
      ordering: 'not-comparable',
      reversalEvidence: null,
    };
  }

  const reversalEvidence = findReversals({
    from: 0,
    to: 1,
    key: scoreKey,
    quantities: [{ key: scoreKey }, { key: countKey }],
    paths: [
      { lines: { [scoreKey]: [before.leftMean, after.leftMean], [countKey]: [before.leftCount, after.leftCount] } },
      { lines: { [scoreKey]: [before.rightMean, after.rightMean], [countKey]: [before.rightCount, after.rightCount] } },
    ],
  }, countKey);
  const reversal = reversalEvidence.reversals.length > 0;
  let ordering = 'same-direction';
  if (reversalEvidence.coverage.equal > 0) ordering = 'tied';
  if (reversal) ordering = 'reversed';
  return { complete: true, comparable: true, reversal, ordering, reversalEvidence };
}

function compareRow(value, path, seenPairs) {
  checkShape(value, path, ['left', 'right', 'expected', 'before', 'after']);
  const left = label(value.left, `${path}.left`);
  const right = label(value.right, `${path}.right`);
  const leftKey = left.trim();
  const rightKey = right.trim();
  if (leftKey === rightKey) throw new TypeError(`${path} must name two distinct arms`);

  const pair = JSON.stringify([leftKey, rightKey].sort());
  if (seenPairs.has(pair)) throw new TypeError(`${path} repeats a comparison pair`);
  seenPairs.add(pair);

  const expected = positiveInteger(value.expected, `${path}.expected`);
  const before = summarizeWindow(value.before, expected, `${path}.before`);
  const after = summarizeWindow(value.after, expected, `${path}.after`);
  return { left, right, expected, before, after, ...compareOrdering(before, after) };
}

export function compareWindows(input) {
  checkShape(input, 'input', ['unit', 'before', 'after', 'comparisons']);
  const unit = label(input.unit, 'unit');
  const before = windowMetadata(input.before, 'before');
  const after = windowMetadata(input.after, 'after');
  if (before.label.trim() === after.label.trim()) {
    throw new TypeError('before and after must have distinct labels');
  }
  if (!Array.isArray(input.comparisons)) throw new TypeError('comparisons must be an array');

  const seenPairs = new Set();
  const comparisons = [];
  for (let index = 0; index < input.comparisons.length; index += 1) {
    const path = `comparisons[${index}]`;
    if (!Object.hasOwn(input.comparisons, index)) throw new TypeError(`${path} is required`);
    comparisons.push(compareRow(input.comparisons[index], path, seenPairs));
  }
  return { unit, before, after, comparisons };
}

function parseInput(text) {
  const input = JSON.parse(text);
  // JSON.parse validates syntax but silently keeps only the last value of a repeated member.
  // On valid JSON, a string token followed by a colon can only be an object member name.
  const members = [];
  for (const [token] of text.matchAll(/"(?:[^"\\]|\\[\s\S])*"\s*:?|[{}]/g)) {
    if (token === '{') {
      members.push(new Set());
    } else if (token === '}') {
      members.pop();
    } else if (token.endsWith(':')) {
      const name = JSON.parse(token.slice(0, -1));
      const current = members.at(-1);
      if (current.has(name)) throw new TypeError('Input JSON repeats an object member name');
      current.add(name);
    }
  }
  return input;
}

function run(args) {
  if (args.length === 1 && args[0] === '--help') {
    console.log(`${usage}

Compare paired means from two windows you define around a known change.
See analysis/sequence-rules/compare-windows.md for the input format.`);
    return;
  }
  if (args.length !== 1) throw new TypeError(usage);
  const text = new TextDecoder('utf-8', { fatal: true }).decode(readFileSync(args[0]));
  const result = compareWindows(parseInput(text));
  console.log(JSON.stringify(result, null, 2));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    run(process.argv.slice(2));
  } catch (error) {
    console.error(`compare-windows: ${error.message}`);
    process.exitCode = 1;
  }
}
