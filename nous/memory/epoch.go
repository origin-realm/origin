// Epoch succession — how a memory survives a world that changed its mind.
//
// A predicate learns by degrees, and degrees are the wrong instrument when the
// world does not drift but turns. Once a memory is mature its verdicts are
// deterministic claims about a deterministic world, so a single mature verdict
// contradicted is not one more datum to average in: it is a proof that the
// regime the memory learned no longer holds. Averaging it in buys a step of
// one against a conviction worth sixteen, and the memory argues with itself
// for hundreds of moments while the world it describes is simply gone.
//
// So the memory does not argue. It seals the epoch and begins another.
//
// The old life is not denied — it is inscribed and set aside, auditable
// forever. What changes is only which epoch answers when the soul asks.
//
// Measured against the world that defeated every gradual remedy — a predicate
// wholly inverted, where decay and forced confirmation both failed — this
// recovers in 32 of 32 seeds, 27 moments at the middle, buying fifty further
// labels at the price of ten further harms. Stationary worlds never rotate:
// 0 of 32 across six hundred moments.
package memory

// Recollection is a predicate that keeps its succession. It answers as a
// predicate does, but it knows how long its present epoch has stood and it
// remembers the epochs it has sealed.
//
// The judging methods are those of the living epoch. The soul asks the
// Recollection; the Recollection asks the epoch that is current.
type Recollection struct {
	// living is the epoch that answers now.
	living *Predicate
	// age counts the encounters this epoch has met — not the labels it
	// received. A memory matures by being asked, whether or not it is answered.
	age int
	// sealed holds the epochs set aside, oldest first. They no longer judge.
	sealed []*Predicate
	// consistency, when declared, is the ground of falsification: the rules
	// still consistent with every label this epoch received. Nil means the
	// memory falls back on maturity, which is weaker.
	consistency *Consistency
}

// maturity is how long an epoch must stand before a contradiction is allowed to
// falsify it. Before it, a wrong verdict is ordinary ignorance and deserves the
// gradual correction the perceptron was built for; after it, a wrong verdict is
// evidence about the world rather than about the memory.
//
// Set it too low and honest early error rotates a memory that was merely young:
// calibration over a thousand stationary worlds found the latest first decisive
// error at encounter 66, so arming at 64 sacrifices sound epochs. Set it high
// and the falsification simply waits. Measured: 72 and 80 both leave stationary
// worlds untouched while detecting a turned world within six moments.
const maturity = 72

// Consecrate begins a memory with one epoch that has learned nothing. Lacking a
// declared Canon family, it must fall back on maturity to know when it may be
// refuted.
func NewRecollection() *Recollection {
	return &Recollection{living: NewPredicate()}
}

// NewRecollectionUnder begins a memory that knows which rules the world might
// obey, and so can be refuted by proof rather than by age.
func NewRecollectionUnder(canons []Canon) *Recollection {
	return &Recollection{living: NewPredicate(), consistency: Declare(canons)}
}

// Survivors counts the declared rules still consistent with every label the
// living epoch received. Zero means the declaration was wrong about this world
// — worth inscribing, for it is a fact about the declaration, not a defect of
// the memory. Absent a declaration it is zero and means nothing.
func (r *Recollection) Survivors() int {
	if r.consistency == nil {
		return 0
	}
	return r.consistency.Survivors()
}

// Danger is the judgment of the living epoch.
func (r *Recollection) Danger(present []Feature) int16 {
	return r.living.Danger(present)
}

// Observations counts, in the living epoch, how many of the present pairs have
// ever been taught. A sealed epoch's learning does not count: the new epoch
// speaks only from what it has itself been told.
func (r *Recollection) Observations(present []Feature) int {
	return r.living.Observations(present)
}

// Behold advances the age of the living epoch. A soul calls it once per
// encounter, before it decides — for maturity is measured in questions asked,
// not in answers received. A memory that is consulted and refuses to act still
// grows older, and it must, or one that always refuses would never mature and
// never permit its own falsification.
func (r *Recollection) Behold() {
	r.age++
}

// Falsified reports whether an arriving outcome refutes the living epoch rather
// than merely correcting it.
//
// The verdict a memory declined to act upon is not tested by anything. Only an
// outcome the soul actually met can falsify, and the soul meets outcomes only
// where it accepted — so this is asked at the moment a label arrives.
//
// Two grounds are accepted, and a memory holds whichever it was given. Where a
// Canon family was declared, the ground is a certificate: the surviving rules
// were unanimous and the world dissented, so every survivor is refuted at once
// and the claim was a proof rather than a feeling. Where none was declared, the
// ground is maturity: an epoch old enough that its decisive verdicts are claims
// about the world rather than about its own inexperience.
//
// The certificate is the better ground. Maturity is a constant swept from one
// world and does not travel; a certificate is deduced from the labels at hand.
func (r *Recollection) Falsified(present []Feature, harmful bool) bool {
	if r.consistency != nil {
		foretold, certain := r.consistency.Certified(present)
		return certain && foretold != harmful
	}
	if r.age < maturity {
		return false
	}
	spoken, decisive := r.Verdict(present)
	return decisive && spoken != harmful
}

// Verdict is what the living epoch would claim of these features, and whether
// it claims it decisively. A memory that has seen too few of the present pairs,
// or whose score has not cleared the margin, claims nothing — and a claim
// never made cannot be refuted.
func (r *Recollection) Verdict(present []Feature) (harmful, decisive bool) {
	return predicateVerdict(r.living.assess(present))
}

func predicateVerdict(score int16, seen int) (harmful, decisive bool) {
	if seen < minWitnessed || score > -margin && score < margin {
		return false, false
	}
	return score > 0, true
}

// minWitnessed is how many of the present pairs must have been taught before a
// score is allowed to stand as a claim. A large score assembled from pairs the
// memory has barely met is confidence without grounds.
const minWitnessed = 3

// Succeed seals the living epoch and consecrates another, empty and hopeful.
// It returns the epoch set aside, so the caller may inscribe what was believed
// at the moment belief failed.
//
// The successor inherits nothing. This is the whole point: what defeated the
// gradual remedies was the weight of the old conviction, and a successor that
// inherited a fraction of it would inherit a fraction of the defeat. Measured:
// halving the old weights recovers 7 of 32 seeds where beginning empty
// recovers 32 of 32.
// The successor also inherits no eliminations. Every rule struck from the
// consistent set was struck under a regime now known to be gone, and one of
// those may be the new world's own rule.
func (r *Recollection) Succeed() *Predicate {
	sealed := r.living
	r.sealed = append(r.sealed, sealed)
	r.living = NewPredicate()
	r.age = 0
	if r.consistency != nil {
		r.consistency.Renew()
	}
	return sealed
}

// Witness teaches the living epoch, as a predicate is taught.
//
// The order is the caller's to keep: ask Falsified first, Succeed if it says so,
// and only then Witness. Teaching a refuted epoch before sealing it would spend
// the contradiction on the memory that the contradiction condemned.
// It also winnows the consistent set, for a rule that mispredicted an outcome
// the soul actually met is false whatever its prior agreement.
func (r *Recollection) Witness(present []Feature, harmful bool) {
	r.living.Witness(present, harmful)
	if r.consistency != nil {
		r.consistency.Winnow(present, harmful)
	}
}

// witnessEncounter checks for succession, then teaches the applicable epoch.
// When maturity is the ground and the epoch survives, its verdict and the
// subsequent margin check can use the same score: neither check learns.
func (r *Recollection) witnessEncounter(present []Feature, harmful bool) {
	if r.consistency == nil && r.age >= maturity {
		score, seen := r.living.assess(present)
		spoken, decisive := predicateVerdict(score, seen)
		if !decisive || spoken == harmful {
			r.living.witnessWithScore(present, harmful, score)
			return
		}
		r.Succeed()
	} else if r.Falsified(present, harmful) {
		r.Succeed()
	}
	r.Witness(present, harmful)
}

// Age is how many encounters the living epoch has met.
func (r *Recollection) Age() int { return r.age }

// Successions is how many epochs this memory has sealed.
func (r *Recollection) Successions() int { return len(r.sealed) }
