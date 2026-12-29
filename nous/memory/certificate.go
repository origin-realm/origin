// Proof that a memory is ripe to be refuted.
//
// An epoch may be sealed only when its claim was a claim worth refuting, and
// age is a poor test of that. A memory seventy-two encounters old may still be
// guessing; one much younger may already be certain. Age was a constant swept
// out of one world, and a swept constant does not travel: another world would
// need another sweep, and nothing in the number itself says which.
//
// The honest test is logical. Declare the family of rules the world might obey,
// keep exactly those still consistent with every label received, and let the
// memory be refutable only where the survivors agree. Where they agree, the
// prediction follows from the labels alone — not from the perceptron's
// confidence, which is a sum of weights and can be large for bad reasons. Where
// they disagree, nothing has been proved and a wrong guess is mere ignorance.
//
// Then one contradiction is a proof rather than a threshold: if the survivors
// were unanimous and the world dissented, every survivor is refuted, the
// consistent set empties, and the epoch that rested on it is finished.
//
// Measured against the inverted world: certificates recover 32 of 32 seeds at
// 26 moments, matching the swept constant's 25, and the consistent set narrows
// to a single rule — the world's own. Stationary worlds seal nothing, 0 of 32
// across six hundred moments.
//
// The converse does not hold and must not be assumed. Unanimity among survivors
// is not truth: the rules that would have disagreed may be the very ones whose
// disagreements the soul keeps refusing to test. A contradiction proves a rule
// false; the absence of one proves nothing.
package memory

// A Canon is one rule the world might obey — a candidate answer to the question
// this memory exists to answer.
//
// The soul does not learn a Canon; it learns weights. The Canon family is
// declared alongside the world, and its only office is to say when a memory's
// claim has been proved rather than merely felt.
type Canon interface {
	// Foretells is what this rule says of these features.
	Foretells(present []Feature) bool
}

// A Consistency is the set of declared rules still consistent with every label
// a memory has received. It is the ground of every certificate.
//
// Empty means the declared family was wrong about the world, or the world
// changed and no seal has yet followed. Both are worth inscribing; neither is
// silently repaired.
type Consistency struct {
	// canons is the declared family, in declaration order. It never changes.
	canons []Canon
	// alive[i] reports whether canons[i] still agrees with every label seen.
	alive []bool
	// living counts the survivors, so the common case costs no scan.
	living int
}

// Declare begins a consistency in which every declared rule is still possible.
func Declare(canons []Canon) *Consistency {
	alive := make([]bool, len(canons))
	for i := range alive {
		alive[i] = true
	}
	return &Consistency{canons: canons, alive: alive, living: len(canons)}
}

// Certified reports what the surviving rules unanimously foretell, and whether
// they are in fact unanimous.
//
// One survivor is unanimous with itself — that is the strongest certificate
// there is, for the world's rule has been singled out. No survivors is not
// unanimity: it means the declared family has already been refuted entire, and
// nothing may be certified from a contradiction.
func (c *Consistency) Certified(present []Feature) (foretold, certain bool) {
	if c.living == 0 {
		return false, false
	}
	first := true
	for i, ok := range c.alive {
		if !ok {
			continue
		}
		says := c.canons[i].Foretells(present)
		if first {
			foretold, first = says, false
			continue
		}
		if says != foretold {
			return false, false
		}
	}
	return foretold, true
}

// Winnow strikes every rule the outcome has refuted. It is called once per
// label received, after the certificate for that encounter has been read.
//
// A rule that mispredicts an outcome the soul actually met is false, and no
// weight of prior agreement redeems it. This is the only way the consistent set
// shrinks, and it is monotone: what is struck is never restored.
func (c *Consistency) Winnow(present []Feature, harmful bool) {
	for i, ok := range c.alive {
		if !ok {
			continue
		}
		if c.canons[i].Foretells(present) != harmful {
			c.alive[i] = false
			c.living--
		}
	}
}

// Survivors counts the rules still consistent with every label received.
// One means the world's rule is known; zero means the declaration failed.
func (c *Consistency) Survivors() int { return c.living }

// Renew restores every declared rule to possibility. It belongs with the
// sealing of an epoch: the successor inherits no weights, and it must inherit
// no eliminations either, for those were deduced under a regime now known to be
// gone. A survivor struck by the old world may be the new world's own rule.
func (c *Consistency) Renew() {
	for i := range c.alive {
		c.alive[i] = true
	}
	c.living = len(c.canons)
}
