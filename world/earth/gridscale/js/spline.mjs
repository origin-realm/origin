const { abs, asin, sin, sqrt } = Math
const rows = 10800
const arc = Math.PI / rows

export function latitudeFraction(row, y) {
  if (y === 0 || y === 1) return y
  if (row === 0) return 2 * asin(sqrt(y) * sin(0.5 * arc)) / arc
  if (row === rows - 1) return 1 - 2 * asin(sqrt(1 - y) * sin(0.5 * arc)) / arc
  const sign = row < rows / 2 ? 1 : -1
  const base = sign === 1 ? row : rows - row
  const scale = sin(0.5 * arc) * sin(arc * (base + sign * 0.5))
  let t = y
  for (let i = 0; i < 4; i++) {
    const delta = (sin(0.5 * arc * t) * sin(arc * (base + sign * 0.5 * t)) - y * scale) *
      2 / (arc * sin(arc * (base + sign * t)))
    t -= delta
    if (abs(delta) < 2e-15) break
  }
  return t
}

function quartic(q, t) {
  const a = 1 - t
  const u = a * a
  const v = t * t
  return q[0] * u * u + 4 * q[1] * t * a * u + 6 * q[2] * u * v + 4 * q[3] * t * a * v + q[4] * v * v
}

const nodes = [
  0.019855071751231884, 0.10166676129318663, 0.2372337950418355, 0.4082826787521751,
  0.5917173212478249, 0.7627662049581645, 0.8983332387068134, 0.9801449282487681,
]
const weights = [
  0.05061426814518813, 0.11119051722668724, 0.15685332293894364, 0.18134189168918099,
  0.18134189168918099, 0.15685332293894364, 0.11119051722668724, 0.05061426814518813,
]

export function height(surface, x, t) {
  const longitude = surface.map(row => quartic(row, x))
  return quartic(longitude, t)
}

export function elevationMean(surface, row, x0, t0, x1, t1) {
  // Three Gauss points exactly integrate the longitude quartic; eight
  // latitude points also account for the spherical strip density.
  const mid = (x0 + x1) * 0.5
  const dx = (x1 - x0) * 0.5 * sqrt(0.6)
  const longitude = surface.map(line =>
    (5 * quartic(line, mid - dx) + 8 * quartic(line, mid) + 5 * quartic(line, mid + dx)) / 18
  )
  const sign = row < rows / 2 ? 1 : -1
  const base = sign === 1 ? row : rows - row
  let integral = 0
  let area = 0
  for (let j = 0; j < nodes.length; j++) {
    const t = t0 + (t1 - t0) * nodes[j]
    const mass = weights[j] * sin(arc * (base + sign * t))
    integral += mass * quartic(longitude, t)
    area += mass
  }
  return integral / area
}
