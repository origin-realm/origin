// Package memory is the discriminative memory of the nous layer.
//
// A soul does not recall by resemblance; it recalls by consequence. The world
// declares which features coexist, and memory learns which coexistence foretells
// harm. It is a table, not a brain: each entry counts how often a pair of
// features has been seen together with a harmful outcome, and the judgment it
// offers the mind is a number, not a story.
//
// All arithmetic is integer. Addition is associative, so the same experiences
// yield the same counts, and the same counts yield the same judgment, forever.
package memory

// A Predicate is one learned relation: "these features, seen together, foretell
// this outcome." A soul may hold many, one per question it must answer.
type Predicate struct {
	// units holds one weight per feature pair the world has shown it.
	units map[Unit]int16
	// bias is the standing inclination, learned alongside the weights, so the
	// judgment needs no threshold set by hand.
	bias int16
}

// margin is how strong a correct judgment must be before the memory stops
// adjusting. Learning only from mistakes leaves the critical pair and the pairs
// that merely accompany it barely apart; demanding a margin pushes them apart.
// Measured: separation between harmful and harmless scores rises from 4.9 at
// margin 0 to 36.2 at margin 8, and competence arrives in 80 experiences
// instead of 200.
const margin = 8

// hope is the inclination a memory begins with, before it has seen anything:
// a lean toward supposing the world harmless. It matters because a soul that
// suspects everything never acts, and a soul that never acts is never taught —
// the world answers only what is attempted. Beginning hopeful shortens that
// blind stretch: measured over 400 encounters, exploration fell from 52 to 45
// while the memory still never erred once it dared to judge.
//
// Set it too hopeful (-8) and the memory pronounces before it has grounds.
// Set it the other way, toward suspicion, and exploration lengthens and
// accuracy falls — fear costs more than it saves.
const hope = -4

// NewPredicate consecrates a relation that has learned nothing yet.
func NewPredicate() *Predicate {
	return &Predicate{units: make(map[Unit]int16), bias: hope}
}

// A Unit is one feature pair — two features that may coexist in the world.
type Unit struct {
	A, B Feature
}

// A Feature is one observable quality of the world. It is an opaque index;
// only the world knows what it names.
type Feature uint8

// maxUnits bounds how many pairs a predicate may hold. When the count exceeds
// it, the least-believed unit is struck — the memory forgets by salience, not
// by age, for a consequence that never repeated is a consequence doubted.
//
// A ceiling set above what the world can raise is no ceiling. One byte of
// feature affords 32896 distinct pairs; a bound beyond that would promise a
// forgetting the memory could never be asked to perform.
const maxUnits = 1 << 12

// Witness reports the outcome of an experience and the features that were
// present. The memory judges first; if its judgment already stands clear of the
// margin, nothing changes. Otherwise every pair that was present is pushed
// toward the truth by one, and the standing inclination with them.
//
// Learning from mistakes alone is not enough. A pair that merely accompanies the
// telling one is right often enough to stop the correction, and the two remain
// barely apart. Demanding a margin keeps the correction going until the telling
// pair stands alone.
func (p *Predicate) Witness(present []Feature, harmful bool) {
	p.witnessWithScore(present, harmful, p.Danger(present))
}

func (p *Predicate) witnessWithScore(present []Feature, harmful bool, score int16) {
	want := int16(1)
	if !harmful {
		want = -1
	}
	if want > 0 && score >= margin || want < 0 && score <= -margin {
		return
	}

	for i := 0; i < len(present); i++ {
		for j := i + 1; j < len(present); j++ {
			u := Unit{present[i], present[j]}.normalized()
			c, exists := p.units[u]
			if !exists {
				if len(p.units) >= maxUnits {
					p.strikeWeakest()
				}
				c = 0
			}
			p.units[u] = clamp32(int32(c) + int32(want))
		}
	}
	p.bias = clamp32(int32(p.bias) + int32(want))
}

// Observations counts how many of the present pairs the memory has ever been
// taught about. It reports the weight of evidence, not the weight of threat: a
// mind told "insufficient data" explores, where a mind told "weak danger"
// refuses and so never learns.
func (p *Predicate) Observations(present []Feature) int {
	n := 0
	for i := 0; i < len(present); i++ {
		for j := i + 1; j < len(present); j++ {
			if _, known := p.units[Unit{present[i], present[j]}.normalized()]; known {
				n++
			}
		}
	}
	return n
}

// Danger judges a present set of features: the sum of what every present pair
// has come to weigh, plus the standing inclination. Positive foretells harm,
// negative foretells safety, and the further from zero the surer the memory is.
//
// The sum, not the strongest single pair: a sum lets the telling pair be
// outvoted when much else speaks against it, and — measured — it separates
// harmful from harmless by 36 where the strongest-pair reading separated them by
// 5. A judgment that needs no hand-set threshold is a judgment the mind can use.
func (p *Predicate) Danger(present []Feature) int16 {
	sum := int32(p.bias)
	for i := 0; i < len(present); i++ {
		for j := i + 1; j < len(present); j++ {
			u := Unit{present[i], present[j]}.normalized()
			sum += int32(p.units[u])
		}
	}
	return clamp32(sum)
}

// assess computes the score and its supporting observations in one pass.
// An observed pair still supports the verdict when its weight is zero.
func (p *Predicate) assess(present []Feature) (score int16, seen int) {
	sum := int32(p.bias)
	for i, a := range present {
		for _, b := range present[i+1:] {
			weight, known := p.units[Unit{a, b}.normalized()]
			sum += int32(weight)
			if known {
				seen++
			}
		}
	}
	return clamp32(sum), seen
}

// normalized orders the features, that a pair is one pair whichever order the
// world presented them in.
func (u Unit) normalized() Unit {
	if u.A > u.B {
		u.A, u.B = u.B, u.A
	}
	return u
}

// strikeWeakest removes the pair least trusted — smallest magnitude, so that a
// pair never observed harmful nor harmless goes first.
//
// Belief alone does not always name a single pair: many may be doubted equally.
// The map that holds them yields no order, so the pair itself breaks the tie,
// that identical experience strike the same pair in every run.
func (p *Predicate) strikeWeakest() {
	var weakest Unit
	min := int16(0)
	first := true
	for u, c := range p.units {
		switch {
		case first, abs(c) < min:
			weakest, min, first = u, abs(c), false
		case abs(c) == min && precedes(u, weakest):
			weakest = u
		}
	}
	delete(p.units, weakest)
}

// precedes orders two pairs, that a tie among equals resolve the same way
// wherever the memory is replayed.
func precedes(a, b Unit) bool {
	if a.A != b.A {
		return a.A < b.A
	}
	return a.B < b.B
}

func abs(v int16) int16 {
	if v < 0 {
		return -v
	}
	return v
}

// clamp32 narrows a sum to the range a weight or judgment is carried in, that
// no experience may push a value past the bound and wrap into its opposite.
func clamp32(v int32) int16 {
	if v > 32767 {
		return 32767
	}
	if v < -32768 {
		return -32768
	}
	return int16(v)
}
