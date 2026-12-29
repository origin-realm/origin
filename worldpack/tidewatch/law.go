// Package tidewatch defines the Kelp Hollow tide and stage rules.
package tidewatch

// Tide is the author's domain law, written as one closed recurrence so a reader
// can compute the whole world by hand and hold the machine to it.
//
//	tide(0) = 0
//	tide(n+1) = (5 * tide(n) + 3) mod 29
//
// The modulus is prime and 5 has multiplicative order 14 modulo 29, so the walk
// from 0 visits fourteen residues before it returns to 0. Fourteen is not the
// longest orbit available — 5 is not a primitive root, which would have order
// 28 — but it is more than the eight moments below, so no value in the authored
// table repeats. That is what is wanted here: an oracle that came back around
// after two steps would let a resume land on the wrong moment and still look
// right.
func Tide(previous int64) int64 { return (5*previous + 3) % 29 }

// Stage names the direction the water moved. It is a second authored value in
// a second component, so a resume that rebuilt the tide but lost the stage is
// still caught.
func Stage(previous, next int64) string {
	switch {
	case next > previous:
		return "flood"
	case next < previous:
		return "ebb"
	default:
		return "slack"
	}
}
