import { elevationMean, height, latitudeFraction } from './spline.mjs'

export const W = 21600
export const H = 10800
export const R = 6371008.4
export const arc = Math.PI / H
export const minute = R * arc
export const subdivisions = [4, 3, 3, 4, 13, 3, 3, 11]
export const ticks = 185328 * 65536
export const Version = 'kedu/grid/2'
export const LegacyVersion = 'kedu/grid/1'
export const EpochID = 'genesis-pmip4-lgm-21ka-v1'

const { abs, cos, floor, max, min, round, sin } = Math
const dayUS = 86_400_000_000n
const maxTimeUS = 9_223_372_036_854_775_807n
const defaultGeometry = { radius: R, minute }
const legacyGeometry = { radius: 6371000, minute: 6371000 * arc }
const parentSpans = [300, 60, 10, 1]

function geometryFor(version) {
  if (version === Version) return defaultGeometry
  if (version === LegacyVersion) return legacyGeometry
  throw Error(`gridscale: unknown patch version ${version} (want ${LegacyVersion} or ${Version})`)
}

export function cellArea(row, span, version = Version) {
  const { radius } = geometryFor(version)
  const mid = row + 0.5 * span
  return 2 * radius * radius * (span * arc) * sin(0.5 * span * arc) * sin(arc * min(mid, H - mid))
}

function levelGeometry(Row, Col, span, geometry) {
  const NorthSouth = geometry.minute * span
  const rows = round(H / span)
  const EastWest = NorthSouth * sin(arc * ((min(Row, rows - 1 - Row) + 0.5) * span))
  const Area = 2 * geometry.radius * sin(0.5 * span * arc) * EastWest
  return { Row, Col, NorthSouth, EastWest, Area }
}

function copyParents(patch, geometry) {
  if (!Array.isArray(patch.Parents) || patch.Parents.length !== parentSpans.length) {
    throw Error('gridscale: expected four parent levels')
  }
  return patch.Parents.map((level, index) => {
    const span = parentSpans[index]
    const expected = levelGeometry(floor(patch.Row / span), floor(patch.Col / span), span, geometry)
    const dimensionsMatch = ['NorthSouth', 'EastWest', 'Area'].every(key =>
      typeof level?.[key] === 'number' && abs(level[key] - expected[key]) <= 2e-12 * expected[key]
    )
    if (level?.Row !== expected.Row || level.Col !== expected.Col || !dimensionsMatch) {
      throw Error(`gridscale: parent level ${index} geometry does not match ${patch.Version}`)
    }
    return { ...level, Mean: { ...level.Mean } }
  })
}

function elapsedUS(seal) {
  if (seal?.epoch_id !== EpochID || typeof seal.state !== 'string' || seal.state === '') {
    throw Error(`gridscale: invalid sealed identity or unknown epoch (want ${EpochID})`)
  }
  const value = seal.t_us
  if (typeof value !== 'string' || !value.length || value.length > 19 ||
      /[^0-9]/.test(value) || (value.length > 1 && value[0] === '0')) {
    throw Error('gridscale: t_us must be a canonical non-negative int64 decimal string')
  }
  const time = BigInt(value)
  if (time > maxTimeUS) throw Error('gridscale: t_us exceeds non-negative int64')
  return time
}

// Divide as integers before converting the much smaller day and remainder.
export function sealDayParts(seal) {
  const time = elapsedUS(seal)
  return [Number(time / dayUS), Number(time % dayUS)]
}

function copySource(source) {
  const archive = source?.archive
  const seal = source?.seal
  const copy = {}
  if (archive == null && seal == null) throw Error('gridscale: a source archive or sealed state is required')
  if (archive != null) {
    if (!Number.isInteger(archive.day) || archive.day < 0 ||
        typeof archive.state !== 'string' || archive.state === '') {
      throw Error('gridscale: invalid source archive identity')
    }
    copy.archive = { day: archive.day, state: archive.state }
  }
  if (seal != null) {
    elapsedUS(seal)
    copy.seal = { epoch_id: seal.epoch_id, t_us: seal.t_us, state: seal.state }
  }
  return copy
}

export function requireOpenSeal(source, open) {
  const { seal } = copySource(source)
  elapsedUS(open)
  if (!seal || seal.epoch_id !== open.epoch_id || seal.t_us !== open.t_us || seal.state !== open.state) {
    throw Error('gridscale: snapshot does not match the supplied opening seal')
  }
}

export function areaY(row, t) {
  if (t === 0 || t === 1) return t
  const south = row >= H / 2
  const base = south ? H - row : row
  const sign = south ? -1 : 1
  return sin(0.5 * arc * t) * sin(arc * (base + sign * 0.5 * t)) /
    (sin(0.5 * arc) * sin(arc * (base + sign * 0.5)))
}

// Fold before adding a longitude offset or converting degrees into ticks.
function canonicalLon(lon) {
  if (lon >= -540 && lon < -180) return lon + 360
  if (lon >= 180 && lon < 540) return lon - 360
  if (lon === 540) return -180
  return lon
}

export function locate(lat, lon) {
  if (!(Number.isFinite(lat) && Number.isFinite(lon) &&
        lat >= -90 && lat <= 90 && lon >= -540 && lon <= 540)) {
    throw Error('gridscale: latitude must be -90..90 and longitude -540..540 (both finite numbers)')
  }
  let x = round((canonicalLon(lon) + 180) * (60 * ticks))
  const y = round((90 - lat) * (60 * ticks))
  x = (x + W * ticks) % (W * ticks)
  if (y === 0 || y === H * ticks) x = W * ticks / 2
  const Row = max(0, floor((y - 1) / ticks))
  return { Row, Col: floor(x / ticks), X: x % ticks, Y: y - Row * ticks }
}

export function camera(lat, lon, version = Version) {
  const { radius } = geometryFor(version)
  if (abs(lat) === 90) lon = 0
  const s = sin(lat * Math.PI / 180)
  const c = abs(lat) === 90 ? 0 : cos(lat * Math.PI / 180)
  return (east, north) => {
    if (east === 0 && north === 0) return [lat, lon]
    const x = east / radius
    const y = north / radius
    const q = 1 - x * x - y * y
    if (q < 0) return null
    const k = Math.sqrt(q)
    const v = c * k - s * y
    let longitude = canonicalLon(lon) + Math.atan2(x, v) * 180 / Math.PI
    if (longitude >= 180) longitude -= 360
    if (longitude < -180) longitude += 360
    return [Math.atan2(s * k + c * y, Math.hypot(v, x)) * 180 / Math.PI, longitude]
  }
}

function weight(i, x, h) {
  const u = x * x * (3 - 2 * x) + (1 - 2 * x) * h * h
  return i === 0 ? 1 - u : u
}

// Average of the unit-integral correction over a subinterval.
function bubble(a, b) {
  const x = (a + b) * 0.5
  const h = (b - a) * 0.5
  const u = x * (1 - x)
  return 30 * (u * u + (1 - 6 * u) * h * h / 3 + h * h * h * h / 5)
}

function stocks(patch, x0, y0, x1, y1) {
  const x = (x0 + x1) * 0.5
  const y = (y0 + y1) * 0.5
  const hx = (x1 - x0) * 0.5
  const hy = (y1 - y0) * 0.5
  let S = 0
  let P = 0
  for (let i = 0; i < 4; i++) {
    const node = patch.Nodes[i]
    const a = weight(i & 1, x, hx) * weight(i >> 1, y, hy)
    S += a * node.S
    P += a * node.P
  }
  const correction = bubble(x0, x1) * bubble(y0, y1)
  return { S: S + correction * patch.Correction.S, P: P + correction * patch.Correction.P }
}

export function field(patch, x, y) {
  return { H: height(patch.Surface, x, latitudeFraction(patch.Row, y)), ...stocks(patch, x, y, x, y) }
}

export function mean(patch, n, i, j) {
  const x0 = i / n
  const x1 = (i + 1) / n
  const t0 = j / n
  const t1 = (j + 1) / n
  return {
    H: elevationMean(patch.Surface, patch.Row, x0, t0, x1, t1),
    ...stocks(patch, x0, areaY(patch.Row, t0), x1, areaY(patch.Row, t1)),
  }
}

export function query(patch, lat, lon, scale = 0.01) {
  const geometry = geometryFor(patch.Version)
  if (!(scale >= 0.01 && scale <= 600000)) throw Error('gridscale: query scale must be 0.01..600000 metres')
  const source = copySource(patch.Source)
  const address = locate(lat, lon)
  if (address.Row !== patch.Row || address.Col !== patch.Col) {
    throw Error('gridscale: coordinates are outside this minute patch')
  }
  const Levels = copyParents(patch, geometry)
  let divisions = 1
  for (const factor of subdivisions) {
    divisions *= factor
    const width = ticks / divisions
    const i = floor(address.X / width)
    const j = max(0, floor((address.Y - 1) / width))
    const Row = address.Row * divisions + j
    const Col = address.Col * divisions + i
    Levels.push({
      ...levelGeometry(Row, Col, 1 / divisions, geometry),
      Mean: mean(patch, divisions, i, j),
      Source: 'Interpolated (reconstructed from input-cell means)',
    })
  }
  let Selected = 0
  while (Selected + 1 < Levels.length && scale * scale < Levels[Selected].NorthSouth * Levels[Selected + 1].NorthSouth) {
    Selected++
  }
  return {
    Version: patch.Version, Source: source, Lat: lat, Lon: lon, ScaleM: scale, Selected, Levels,
    Ground: field(patch, address.X / ticks, areaY(address.Row, address.Y / ticks)),
  }
}
