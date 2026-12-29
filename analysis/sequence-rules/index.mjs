const maxSteps = 8192;
const maxRuleBytes = 16 * 1024;
const ruleVersion = 1;

const isRecord = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const isText = (value) => typeof value === 'string' && value.length > 0;
const isStep = (value) => Number.isSafeInteger(value) && value >= 0;
const hasPathCount = (paths) => Array.isArray(paths) && (paths.length === 1 || paths.length === 2);

function stepCount(from, to) {
  if (!isStep(from) || !isStep(to) || from > to || to - from >= maxSteps) {
    throw new RangeError('Invalid rule range');
  }
  return to - from + 1;
}

function traceFor(path, key) {
  const lines = path?.lines;
  if (!isRecord(lines) || !Object.hasOwn(lines, key)) return [];
  const trace = lines[key];
  return Array.isArray(trace) ? trace : [];
}

function reading(trace, offset) {
  if (!Object.hasOwn(trace, offset)) return undefined;
  const value = trace[offset];
  return Number.isFinite(value) ? value : undefined;
}

export function ruleStops(series) {
  const steps = stepCount(series.from, series.to);
  if (!hasPathCount(series.paths)) throw new TypeError('Invalid rule paths');
  const stops = new Set();
  for (const path of series.paths) {
    const trace = traceFor(path, series.key);
    for (let offset = 0; offset < steps; offset += 1) {
      const value = reading(trace, offset);
      if (value !== undefined) stops.add(value);
    }
  }
  return [...stops].sort((left, right) => left - right);
}

function countMatches(trace, from, steps, qualifies) {
  const runs = [];
  let count = 0;
  let unknown = 0;
  for (let offset = 0; offset < steps; offset += 1) {
    const value = reading(trace, offset);
    if (value === undefined) {
      unknown += 1;
      continue;
    }
    if (!qualifies(value)) continue;

    count += 1;
    const at = from + offset;
    const last = runs.at(-1);
    // Both a missing reading and a known nonmatch end a run.
    if (last && last[1] === at - 1) last[1] = at;
    else runs.push([at, at]);
  }
  return { first: runs[0]?.[0] ?? null, count, unknown, runs };
}

function findAside(series, selected, steps, qualifies) {
  const [leftPath, rightPath] = series.paths;
  const others = series.quantities.filter(({ key }) => key !== series.key).map(({ key }) => ({
    key, left: traceFor(leftPath, key), right: traceFor(rightPath, key),
  }));
  let fallback = null;
  for (let offset = 0; offset < steps; offset += 1) {
    const left = reading(selected[0], offset);
    const right = reading(selected[1], offset);
    if (left === undefined || right === undefined || (!qualifies(left) && !qualifies(right))) continue;
    if (fallback && left !== right) continue;

    for (const other of others) {
      const a = reading(other.left, offset);
      const b = reading(other.right, offset);
      if (a === undefined || b === undefined || a === b) continue;

      const point = { at: series.from + offset, key: other.key, values: [a, b] };
      if (left === right) return point;
      fallback = point;
      break;
    }
  }
  return fallback;
}

function checkThreshold({ limit, side }) {
  if (!Number.isFinite(limit) || (side !== 'le' && side !== 'ge')) {
    throw new TypeError('Invalid rule threshold');
  }
}

function selectedQuantity({ key, quantities }) {
  if (!Array.isArray(quantities)) throw new TypeError('Invalid rule quantities');
  const declared = new Map();
  for (const quantity of quantities) {
    if (!isRecord(quantity) || !isText(quantity.key) || declared.has(quantity.key)
      || (quantity.unit != null && typeof quantity.unit !== 'string')) {
      throw new TypeError('Invalid or ambiguous rule quantity');
    }
    declared.set(quantity.key, quantity);
  }
  if (!declared.has(key)) throw new TypeError('Unknown rule quantity');
  return declared.get(key);
}

export function measureRule(series, { limit, side }) {
  const steps = stepCount(series.from, series.to);
  if (!hasPathCount(series.paths)) throw new TypeError('Invalid rule paths');
  selectedQuantity(series);
  checkThreshold({ limit, side });
  const qualifies = side === 'le' ? (value) => value <= limit : (value) => value >= limit;
  const selected = series.paths.map((path) => traceFor(path, series.key));
  const rows = selected.map((trace) => countMatches(trace, series.from, steps, qualifies));
  const aside = selected.length === 2 ? findAside(series, selected, steps, qualifies) : null;
  return { rows, aside };
}

function checkSource({ world, key, unit, from, to, paths }) {
  stepCount(from, to);
  if (!isText(world) || !isText(key) || (unit !== null && typeof unit !== 'string') || !hasPathCount(paths)) {
    throw new TypeError('Invalid rule source');
  }
  for (const path of paths) {
    if (!isRecord(path) || !isText(path.name) || !isStep(path.head) || path.head < to || !isText(path.digest)) {
      throw new TypeError('Invalid rule path source');
    }
  }
  if (paths.length === 2 && paths[0].name === paths[1].name) throw new TypeError('Duplicate rule path');
}

function sourceOf(series) {
  const { world, key, from, to, paths } = series;
  const { unit } = selectedQuantity(series);
  if (!hasPathCount(paths) || !paths.every(isRecord)) throw new TypeError('Invalid rule paths');
  const source = {
    world, key, unit: unit ?? null, from, to,
    paths: paths.map(({ name, head, digest }) => ({ name, head, digest })),
  };
  checkSource(source);
  return source;
}

function checkCondition({ limit, side, origin }, { from, to }) {
  checkThreshold({ limit, side });
  if (!isStep(origin) || origin < from || origin > to) throw new RangeError('Invalid rule origin');
}

function fitsRuleFile(text) {
  return typeof text === 'string' && text.length <= maxRuleBytes && new TextEncoder().encode(text).length <= maxRuleBytes;
}

export function packRule(series, { limit, side, origin }) {
  const source = sourceOf(series);
  const condition = { limit, side, origin };
  checkCondition(condition, source);
  // Store a locator and a condition, not readings, labels, or source proof.
  const text = JSON.stringify({ version: ruleVersion, ...source, ...condition });
  if (!fitsRuleFile(text)) throw new RangeError('Rule file is too large');
  return text;
}

function hasFields(value, fields) {
  return isRecord(value) && Object.keys(value).length === fields.length
    && fields.every((field) => Object.hasOwn(value, field));
}

// JSON.parse has already checked syntax. Scan strings before punctuation so
// neither an escaped field name nor braces inside a value change the scope.
function rejectDuplicateFields(text) {
  const scopes = [];
  let previousString;
  for (const [token] of text.matchAll(/"(?:[^"\\]|\\.)*"|[{}:]/gs)) {
    switch (token) {
      case '{':
        scopes.push(new Set());
        break;
      case '}':
        scopes.pop();
        break;
      case ':': {
        const name = JSON.parse(previousString);
        const scope = scopes.at(-1);
        if (scope.has(name)) throw new TypeError('Duplicate rule field');
        scope.add(name);
        break;
      }
      default:
        previousString = token;
    }
  }
}

function readRule(text) {
  if (!fitsRuleFile(text)) throw new TypeError('Invalid rule file size');
  const saved = JSON.parse(text);
  rejectDuplicateFields(text);
  if (!hasFields(saved, ['version', 'world', 'key', 'unit', 'from', 'to', 'paths', 'limit', 'side', 'origin'])
    || saved.version !== ruleVersion || !hasPathCount(saved.paths)
    || !saved.paths.every((path) => hasFields(path, ['name', 'head', 'digest']))) {
    throw new TypeError('Invalid rule file shape');
  }
  checkSource(saved);
  checkCondition(saved, saved);
  return saved;
}

export function unpackRule(text, series) {
  const saved = readRule(text);
  const source = sourceOf(series);
  if (saved.world !== source.world || saved.key !== source.key || saved.unit !== source.unit
    || saved.from !== source.from || saved.to !== source.to || saved.paths.length !== source.paths.length
    || !source.paths.every(({ name, head, digest }, index) => {
      const path = saved.paths[index];
      return name === path.name && head === path.head && digest === path.digest;
    })) {
    throw new Error('Rule source no longer matches');
  }
  return { limit: saved.limit, side: saved.side, origin: saved.origin };
}

// A request plan, never proof that these readings exist or are still current.
export function ruleLocator(text) {
  const { world, key, unit, from, to, paths } = readRule(text);
  return { world, key, unit, from, to, paths };
}

export function describeRule(text) {
  const { world, key, paths } = ruleLocator(text);
  return { world, key, paths: paths.map((path) => path.name) };
}

function showLines(row, { world, from, to, quantities }, path) {
  if (row?.v !== 1 || row.ok !== true || row.type !== 'view' || row.verified !== true
    || row.world !== world || row.history !== path.name || row.step !== from
    || row.head !== path.head || row.digest !== path.digest || !isStep(row.position)
    || row.position < 1 || !isRecord(row.state) || !Array.isArray(row.events)) {
    throw new Error('Native view does not match the selected source');
  }

  const lines = Object.fromEntries(quantities.map(({ key }) => [key, Array(to - from + 1).fill(null)]));
  function store(step, values) {
    if (values != null && !isRecord(values)) throw new TypeError('Invalid native readings');
    for (const { key } of quantities) {
      const value = values && Object.hasOwn(values, key) ? values[key] : undefined;
      if (Number.isInteger(value) && !Number.isSafeInteger(value)) {
        throw new RangeError('A native reading exceeds the safe integer range');
      }
      lines[key][step - from] = Number.isFinite(value) ? value : null;
    }
  }

  let lastStep = from;
  let lastPosition = 0;
  let startPosition = null;
  for (const event of row.events) {
    const { kind, step, position, metrics } = event ?? {};
    if ((kind !== 'step' && kind !== 'fork' && kind !== 'genesis')
      || !isStep(step) || step < lastStep || step > to
      || !isStep(position) || position <= lastPosition
      || (kind === 'genesis' && (step !== 0 || position !== 1))) {
      throw new Error('Invalid or ambiguous native event order');
    }
    lastStep = step;
    lastPosition = position;

    if (step === from) {
      startPosition = position;
      continue;
    }
    if (position <= row.position) throw new Error('Invalid native event position');
    // At the same step, the later event replaces all earlier values, including holes.
    store(step, metrics);
  }
  if (startPosition !== row.position) {
    throw new Error('Native anchor event is missing or does not match the snapshot position');
  }
  if (lastStep !== to) throw new Error('Native view does not reach the requested end step');
  store(from, row.state);
  return lines;
}

// Use native "show --at FROM --from FROM --to TO --json" views in path order.
// This checks their declared identity and shape. It does not verify journals.
export function seriesFromShow(request, views) {
  const { world, key, from, to, paths } = sourceOf(request);
  if (!Array.isArray(views) || views.length !== paths.length
    || paths.some(({ digest }) => digest.length !== 71 || !/^sha256:[a-f0-9]{64}$/.test(digest))) {
    throw new TypeError('Expected one full native view and whole-history digest per selected path');
  }
  const quantities = request.quantities.map(({ key, unit }) => ({ key, unit: unit ?? null }));
  const source = { world, key, from, to, quantities };
  return {
    ...source,
    paths: paths.map((path, index) => ({ ...path, lines: showLines(views[index], source, path) })),
  };
}
