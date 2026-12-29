package orbit

import "math"

// DE440 mass parameters from JPL SSD, km³/s² converted to AU³/day².
const kmGM = 1e9 * secondsPerDay * secondsPerDay / (metersPerAU * metersPerAU * metersPerAU)

var gm = [bodyCount]float64{
	sun:     132712440041.279419 * kmGM,
	mercury: 22031.868551 * kmGM,
	venus:   324858.592 * kmGM,
	earth:   398600.435507 * kmGM,
	mars:    42828.375816 * kmGM,
	jupiter: 126712764.1 * kmGM,
	saturn:  37940584.8418 * kmGM,
	uranus:  5794556.4 * kmGM,
	neptune: 6836527.10058 * kmGM,
	moon:    4902.800118 * kmGM,
}

// Yoshida (1990), sixth-order symmetric composition (solution A) of
// second-order kick–drift–kick steps for the Newtonian part.
const (
	w1 = -1.17767998417887100695
	w2 = 0.23557321335935813368
	w3 = 0.78451361047755726382
)

var yoshida = [...]float64{w3, w2, w1, 1 - 2*(w1+w2+w3), w1, w2, w3}

const (
	earthRadiusAU = 6378136.6 / metersPerAU
	earthJ2       = 0.00108262668
	// H=(C−A)/C and the present sidereal rotation rate, rad/day.
	spinScale       = 3 * 0.0032737949 / (7.292115e-5 * secondsPerDay)
	lightAUPerDay   = 299792458.0 * secondsPerDay / metersPerAU
	inverseCSquared = 1 / (lightAUPerDay * lightAUPerDay)
)

func drift(s *State, dt float64) {
	for i, v := range s.Velocities {
		s.Positions[i] = s.Positions[i].add(v.mul(dt))
	}
}

func kick(s *State, dt float64) {
	var accel [bodyCount]Vec
	for i := 0; i < bodyCount-1; i++ {
		x, y, z := s.Positions[i][0], s.Positions[i][1], s.Positions[i][2]
		mi := gm[i]
		var ax, ay, az float64
		for j := i + 1; j < bodyCount; j++ {
			dx := s.Positions[j][0] - x
			dy := s.Positions[j][1] - y
			dz := s.Positions[j][2] - z
			dist2 := dx*dx + dy*dy + dz*dz
			inverseR3 := 1 / (dist2 * math.Sqrt(dist2))
			later := inverseR3 * mi
			earlier := inverseR3 * gm[j]
			ax += dx * earlier
			ay += dy * earlier
			az += dz * earlier
			accel[j][0] -= dx * later
			accel[j][1] -= dy * later
			accel[j][2] -= dz * later
		}
		accel[i][0] += ax
		accel[i][1] += ay
		accel[i][2] += az
	}

	spin := s.Spin
	lunar := s.Positions[moon].sub(s.Positions[earth])
	lunarInverseR2 := 1 / lunar.dot(lunar)
	lunarInverseR := math.Sqrt(lunarInverseR2)
	moonAxis := lunar.mul(lunarInverseR)
	// Earth's axial quadrupole, in addition to the monopole.
	z := moonAxis.dot(spin)
	c := 1.5 * earthJ2 * earthRadiusAU * earthRadiusAU * lunarInverseR2
	j2 := moonAxis.mul(5*z*z - 1).sub(spin.mul(2 * z)).mul(c * lunarInverseR2)
	accel[moon] = accel[moon].add(j2.mul(gm[earth]))
	accel[earth] = accel[earth].sub(j2.mul(gm[moon]))
	moonTorque := spinScale * gm[moon] * lunarInverseR2 * lunarInverseR
	var sunAxis Vec
	var sunTorque float64

	// Leading solar Schwarzschild term (test-particle 1PN; remove each
	// relative correction from the Sun by its corresponding mass fraction).
	// Evaluate velocity at the midpoint of its Newtonian kick.
	var solarRecoil Vec
	for j := 1; j < bodyCount; j++ {
		r := s.Positions[j].sub(s.Positions[sun])
		v := s.Velocities[j].sub(s.Velocities[sun]).add(accel[j].sub(accel[sun]).mul(dt / 2))
		inverseR2 := 1 / r.dot(r)
		inverseR := math.Sqrt(inverseR2)
		if j == earth {
			sunAxis = r.mul(inverseR)
			sunTorque = spinScale * gm[sun] * inverseR2 * inverseR
		}
		delta := r.mul(4*gm[sun]*inverseR - v.dot(v)).add(v.mul(4 * r.dot(v)))
		delta = delta.mul(gm[sun] * inverseR2 * inverseR * inverseCSquared * dt)
		fraction := gm[j] / (gm[sun] + gm[j])
		solarRecoil = solarRecoil.sub(delta.mul(fraction))
		s.Velocities[j] = s.Velocities[j].add(delta.mul(1 - fraction))
	}
	s.Velocities[sun] = s.Velocities[sun].add(solarRecoil)
	for i, a := range accel {
		s.Velocities[i] = s.Velocities[i].add(a.mul(dt))
	}

	// Instantaneous solar and lunar torques on the oblate Earth. The
	// midpoint update integrates nutation as well as the secular precession.
	d := spinRate(spin, sunAxis, moonAxis, sunTorque, moonTorque)
	s.Spin = spin.add(spinRate(spin.add(d.mul(dt/2)), sunAxis, moonAxis, sunTorque, moonTorque).mul(dt))
}

func spinRate(s, sunAxis, moonAxis Vec, sunTorque, moonTorque float64) Vec {
	axis := sunAxis.mul(s.dot(sunAxis) * sunTorque).add(moonAxis.mul(s.dot(moonAxis) * moonTorque))
	return axis.cross(s)
}
