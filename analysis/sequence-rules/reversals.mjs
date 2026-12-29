const maxSteps = 8192;
const isStep = (value) => Number.isSafeInteger(value) && value >= 0;
const isRecord = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);

function checkQuantities(quantities, selectedKey, companionKey) {
  if (!Array.isArray(quantities)) throw new TypeError('Invalid series quantities');
  const declared = new Set();
  for (const quantity of quantities) {
    if (!isRecord(quantity) || typeof quantity.key !== 'string' || quantity.key.length === 0
      || declared.has(quantity.key) || (quantity.unit != null && typeof quantity.unit !== 'string')) {
      throw new TypeError('Invalid or ambiguous series quantity');
    }
    declared.add(quantity.key);
  }
  if (!declared.has(selectedKey) || !declared.has(companionKey) || selectedKey === companionKey) {
    throw new TypeError('Expected two distinct declared quantities');
  }
}

function traceFor({ lines }, key) {
  if (!isRecord(lines) || !Object.hasOwn(lines, key)) return undefined;
  return Array.isArray(lines[key]) ? lines[key] : undefined;
}

function reading(trace, offset) {
  if (!trace || !Object.hasOwn(trace, offset)) return null;
  const value = trace[offset];
  if (!Number.isFinite(value)) return null;
  if (Number.isInteger(value) && !Number.isSafeInteger(value)) {
    throw new RangeError('A series reading exceeds the safe integer range');
  }
  return value;
}

// The paths and each pair of values are ordered left, then right.
export function findReversals(series, companionKey) {
  if (!isRecord(series)) throw new TypeError('Invalid series');
  const { from, to, key, quantities, paths } = series;
  if (!isStep(from) || !isStep(to) || from > to || to - from >= maxSteps) {
    throw new RangeError('Invalid series range');
  }
  if (!Array.isArray(paths) || paths.length !== 2
    || !Object.hasOwn(paths, 0) || !Object.hasOwn(paths, 1)
    || !isRecord(paths[0]) || !isRecord(paths[1])) {
    throw new TypeError('Expected two series paths');
  }
  checkQuantities(quantities, key, companionKey);

  const [leftPath, rightPath] = paths;
  const leftSelected = traceFor(leftPath, key);
  const rightSelected = traceFor(rightPath, key);
  const leftCompanion = traceFor(leftPath, companionKey);
  const rightCompanion = traceFor(rightPath, companionKey);
  const reversals = [];
  let previous;
  let paired = 0;
  let missing = 0;
  let equal = 0;
  let missingBetween = false;
  let equalBetween = false;
  for (let offset = 0; offset <= to - from; offset += 1) {
    const left = reading(leftSelected, offset);
    const right = reading(rightSelected, offset);
    const companionLeft = reading(leftCompanion, offset);
    const companionRight = reading(rightCompanion, offset);
    if (left === null || right === null) {
      missing += 1;
      missingBetween = true;
      continue;
    }
    paired += 1;
    if (left === right) {
      equal += 1;
      equalBetween = true;
      continue;
    }

    const current = {
      step: from + offset,
      direction: left > right ? 'left-higher' : 'right-higher',
      values: [left, right],
      companionValues: [companionLeft, companionRight],
    };
    if (previous && previous.direction !== current.direction) {
      reversals.push({
        earlier: previous,
        later: current,
        between: { missing: missingBetween, equal: equalBetween },
      });
    }
    previous = current;
    missingBetween = false;
    equalBetween = false;
  }
  return { coverage: { paired, missing, equal }, reversals };
}
