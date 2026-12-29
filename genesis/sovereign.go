// The Sovereign is the legacy world kernel — sovereign authority
// over all that exists, the arbiter of every deed,
// the voice that speaks and makes it so.
// It rules one loaded WorldPackage. It is not the Realm path: authority
// there is composed in package kernel.
package genesis

import (
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// ---------------------------------------------------------------------------
// The Sovereign
// ---------------------------------------------------------------------------

// Sovereign is the sole ruler of a world.
// It holds the firmament in one hand and the law in the other.
// No being may change without its word; no moment may pass without its will.
type Sovereign struct {
	mu        sync.Mutex
	worldID   origin.Sigil
	firmament *Firmament
	canons    map[string]Canon
	moment    origin.Moment
	ledger    Inscriber
	worldPkg  *WorldPackage
	schedules []*ScheduledWill
	envelope  *Envelope
	epoch     *EpochDecl
}

// BindEnvelope binds the sovereign to the tier envelope of its world.
// Henceforth no soul may reach beyond the limits its tier declares.
func (s *Sovereign) BindEnvelope(envelope *Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.envelope = envelope
}

// WorldID returns the sovereign's world identifier.
func (s *Sovereign) WorldID() origin.Sigil {
	return s.worldID
}

// Package returns the loaded world package, if available.
func (s *Sovereign) Package() *WorldPackage {
	return s.worldPkg
}

// Inscriber receives decrees and commits them to eternity.
// Through this covenant, GENESIS speaks to CHRONOS.
// A decree may carry the will that begot it, that the whole of a moment —
// petition and verdict — may be walked again.
type Inscriber interface {
	Inscribe(decree *origin.Decree) error
	InscribeWithWill(will *origin.Will, decree *origin.Decree) error
}

// TimeShape is the temporal nature a law declares for a verb — how a single
// will unfolds across moments. The world decides; no oracle may choose it.
type TimeShape struct {
	Mode      origin.WillMode
	Interval  origin.Moment // periodic: the cadence the world declares
	Condition string        // reactive: the condition to test (e.g. "self.health < 40")
}

// Canon is a body of law governing one domain of action.
// Each canon knows which verbs fall under its dominion, the temporal shape
// each verb bears in this world, and renders judgment when invoked.
type Canon interface {
	Name() string
	Governs() []string
	Adjudicate(f *Firmament, will *origin.Will, moment origin.Moment) (*origin.Decree, error)
	ShapeOf(verb string) TimeShape
}

// ---------------------------------------------------------------------------
// The Four Rituals
// ---------------------------------------------------------------------------

// Enthrone raises a sovereign over an empty firmament.
// The world begins in silence: no beings, no law, no time.
func Enthrone(ledger Inscriber) *Sovereign {
	return &Sovereign{
		firmament: NewFirmament(),
		canons:    make(map[string]Canon),
		moment:    0,
		ledger:    ledger,
	}
}

// Ordain inscribes a canon into the sovereign's book of law.
// Henceforth, every verb the canon governs shall be judged by it alone.
func (s *Sovereign) Ordain(canon Canon) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, verb := range canon.Governs() {
		s.canons[verb] = canon
	}
}

// Petition presents a will before the sovereign for judgment.
// The ritual is unvarying:
//
//	validate — the will must exist
//	find canon — a law must govern the verb
//	adjudicate — the canon renders its decree
//	inscribe — the decree enters eternity
//	apply — the firmament is reshaped
//
// If any step fails, the petition is denied and the world is unchanged.
//
// History is written before the world moves, and never the reverse. The ledger
// is the sole witness to cause; a change it never saw did not lawfully happen.
// Were the world to move first, a broken chisel would leave a being displaced
// with no account of why — and no account is no cause.
func (s *Sovereign) Petition(will *origin.Will) (*origin.Decree, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// --- Validate ---
	if will == nil {
		return nil, origin.NewLament(origin.LamentInvalid, "nil will")
	}

	// A soul may not reach beyond the envelope of its tier.
	if s.envelope != nil {
		if err := s.envelope.Enforce(s.firmament.Behold(will.Petitioner), will.Verb); err != nil {
			return s.inscribeDenial(will, "envelope", err)
		}
	}

	// --- Find Canon ---
	canon, governed := s.canons[will.Verb]
	if !governed {
		return s.inscribeDenial(will, "sovereign", origin.NewLament(
			origin.LamentForbidden, fmt.Sprintf("no canon governs the verb %q", will.Verb)))
	}

	// The world's laws declare how a wish unfolds across moments; a wish whose
	// verb bears a long shape is carried, not adjudicated in a single breath.
	if shape := canon.ShapeOf(will.Verb); shape.Mode != origin.WillInstant {
		return s.acceptScheduled(will, shape)
	}

	// --- Adjudicate ---
	// The hour is spoken aloud, not written upon the will — the petition
	// leaves this chamber unaltered, that it may be replayed unchanged.
	decree, err := canon.Adjudicate(s.firmament, will, s.moment)
	if err != nil {
		return s.inscribeDenial(will, canon.Name(), err)
	}

	// Seal the decree with the sovereign's mark.
	decree.Moment = s.moment
	if decree.Seal == "" {
		decree.Seal = origin.MintSigil()
	}

	// One moment may not hold two truths for one fact. A will whose deltas
	// would rewrite a component another decree already moved in this moment
	// is recorded as conflicted: its record stands, its deltas do not apply.
	if delta, contended := s.contendedDelta(decree); contended {
		return s.inscribeConflict(will, canon.Name(), delta)
	}

	// Prepare the world values without changing what the canon returns or the
	// ledger receives. Once inscribed, applying the prepared values cannot fail.
	prepared := prepareDeltaNatures(decree.Deltas)

	// --- Inscribe ---
	// Eternity first. Nothing reaches the firmament until history holds it.
	if s.ledger != nil {
		if err := s.ledger.InscribeWithWill(will, decree); err != nil {
			return nil, origin.NewLament(origin.LamentInternal,
				"the decree could not be inscribed; the world is left as it was").Wrap(err)
		}
	}

	// --- Apply ---
	// The firmament yields without protest — these are guarded assignments,
	// and cannot fail. So nothing can now part the record from the world.
	s.firmament.applyDeltas(s.moment, decree.Seal, prepared)

	return decree, nil
}

// inscribeDenial makes a refused petition part of history without applying a
// delta. The caller still receives the canon's lament, but it also receives the
// decree that proves the refusal happened. A failure to write that proof is an
// internal failure and replaces the original lament: an unrecorded judgment is
// not a judgment this world may claim to have made.
func (s *Sovereign) inscribeDenial(
	will *origin.Will,
	canon string,
	denial error,
) (*origin.Decree, error) {
	decree := &origin.Decree{
		Seal:       origin.MintSigil(),
		Moment:     s.moment,
		WillSigil:  will.Sigil,
		Petitioner: will.Petitioner,
		Verb:       will.Verb,
		Verdict:    origin.VerdictDenied,
		Canon:      canon,
		Subjects:   []origin.Sigil{will.Petitioner},
		Enacted:    time.Now(),
	}

	if s.ledger != nil {
		if err := s.ledger.InscribeWithWill(will, decree); err != nil {
			return nil, origin.NewLament(origin.LamentInternal,
				"the refusal could not be inscribed; the world is left as it was").Wrap(err)
		}
	}

	return decree, denial
}

// inscribeConflict records a will that contends with an earlier one in the
// same moment. Its record is complete — petition, canon, verdict — and its
// deltas are not applied: the first will's truth stands, and the conflict is
// history like any other judgment.
func (s *Sovereign) inscribeConflict(
	will *origin.Will,
	canon string,
	delta origin.Delta,
) (*origin.Decree, error) {
	decree := &origin.Decree{
		Seal:       origin.MintSigil(),
		Moment:     s.moment,
		WillSigil:  will.Sigil,
		Petitioner: will.Petitioner,
		Verb:       will.Verb,
		Verdict:    origin.VerdictConflicted,
		Canon:      canon,
		Subjects:   []origin.Sigil{will.Petitioner},
		Enacted:    time.Now(),
	}

	if s.ledger != nil {
		if err := s.ledger.InscribeWithWill(will, decree); err != nil {
			return nil, origin.NewLament(origin.LamentInternal,
				"the conflict could not be inscribed; the world is left as it was").Wrap(err)
		}
	}

	return decree, origin.NewLament(origin.LamentForbidden,
		fmt.Sprintf("%s.%s was already moved in this moment", delta.Subject, delta.Component))
}

// contendedDelta answers the first delta of a decree that would rewrite a
// component another decree already moved in this moment, if any. One moment
// holds one truth for one fact; different components are different facts, and
// may each be moved once.
func (s *Sovereign) contendedDelta(decree *origin.Decree) (origin.Delta, bool) {
	for _, delta := range decree.Deltas {
		being := s.firmament.Behold(delta.Subject)
		if being == nil {
			continue
		}
		held, present := being.Components[delta.Component]
		if !present {
			continue
		}
		if held.Modified == s.moment && held.Cause != "" && held.Cause != decree.Seal {
			return delta, true
		}
	}
	return origin.Delta{}, false
}

// Manifest speaks a being into existence, and the ledger records the word.
// No soul enters the world unremarked; even the founding bears a cause.
//
// What the world keeps is the world's own. The caller's component set is
// theirs still — were it stored as handed over, a hand that kept its map
// could add, erase, or rewrite a component long after the founding was
// inscribed, and the ledger would bear the manifest decree as the only record
// of the change. What is returned is an echo, as in Behold: the founder holds
// a likeness, never the being itself.
func (s *Sovereign) Manifest(archetype string, components origin.ComponentSet) (*origin.Being, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// A name is minted first, that the record may speak of what is to come.
	// The being enters the firmament only once its founding is witnessed —
	// otherwise a failed inscription would leave a nameless orphan dwelling in
	// the world, unaccounted for and unreachable by the caller who made it.
	sigil := origin.MintSigil()

	inscription, owned := prepareComponents(components, true)

	if err := s.inscribeGenesis("manifest", sigil, inscription); err != nil {
		return nil, err
	}

	return s.firmament.manifestAs(s.moment, sigil, archetype, owned), nil
}

// ownedComponents keeps the old forms for already detached legacy restoration.
func ownedComponents(components origin.ComponentSet) origin.ComponentSet {
	_, owned := prepareComponents(components, false)
	return owned
}

// prepareComponents separates founding values from their inscription. Restored
// components are already detached and do not need a new inscription or legacy copy.
func prepareComponents(components origin.ComponentSet, founding bool) (inscription, owned origin.ComponentSet) {
	if components == nil {
		return nil, nil
	}
	if founding {
		inscription = make(origin.ComponentSet, len(components))
	}
	owned = make(origin.ComponentSet, len(components))
	for name, component := range components {
		recorded, held := legacyNatureForms(component.Value, founding)
		if founding {
			component.Value = recorded
			inscription[name] = component
		}
		component.Value = held
		owned[name] = component
	}
	return inscription, owned
}

// Dissolve returns a being to the void, and the ledger marks the passing.
// What the void takes is not unmade; it is recorded, then released.
func (s *Sovereign) Dissolve(sigil origin.Sigil) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// A being that does not dwell here cannot be released.
	if s.firmament.Behold(sigil) == nil {
		return false, nil
	}

	// The passing is recorded before it is suffered. Were the order reversed, a
	// broken chisel would leave a being gone from the world with no account of
	// its going — and the ledger would show it still among the living forever.
	if err := s.inscribeGenesis("dissolve", sigil, nil); err != nil {
		return false, err
	}

	return s.firmament.dissolve(s.moment, sigil), nil
}

// inscribeGenesis records an act of the sovereign's own hand — a being spoken
// into existence or returned to the void — that even creation may be traced.
// The deltas name what the act set into the world; a dissolution bears none.
func (s *Sovereign) inscribeGenesis(verb string, subject origin.Sigil, components origin.ComponentSet) error {
	if s.ledger == nil {
		return nil
	}

	var deltas []origin.Delta
	if components != nil {
		names := make([]string, 0, len(components))
		for name := range components {
			names = append(names, name)
		}
		sort.Strings(names)

		deltas = make([]origin.Delta, 0, len(names))
		for _, name := range names {
			deltas = append(deltas, origin.Delta{
				Subject:   subject,
				Component: name,
				Before:    nil,
				After:     components[name].Value,
			})
		}
	}

	decree := &origin.Decree{
		Seal:       origin.MintSigil(),
		Moment:     s.moment,
		Petitioner: subject,
		Verb:       verb,
		Verdict:    origin.VerdictGranted,
		Canon:      "genesis",
		Subjects:   []origin.Sigil{subject},
		Deltas:     deltas,
		Enacted:    time.Now(),
	}

	if err := s.ledger.Inscribe(decree); err != nil {
		return origin.NewLament(origin.LamentInternal,
			fmt.Sprintf("the genesis of %s could not be inscribed", subject)).Wrap(err)
	}
	return nil
}

// Elapse advances the world by exactly one moment.
// Time moves only when the sovereign commands it.
func (s *Sovereign) Elapse() origin.Moment {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.moment++
	return s.moment
}

// Moment returns the current world-moment.
func (s *Sovereign) Moment() origin.Moment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.moment
}

// BindEpoch binds the sovereign to an age of its world — the epoch whose
// rhythm measures the moments. Time flows at the rate the age declares.
func (s *Sovereign) BindEpoch(epoch *EpochDecl) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.epoch = epoch
}

// WorldTime names the hour the world has reached in its own reckoning —
// how many of its moments have passed, and what that means in the age's
// own declared units of time.
func (s *Sovereign) WorldTime() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.epoch == nil || s.epoch.DefaultTickDuration.Value == 0 {
		return fmt.Sprintf("moment %d", s.moment)
	}
	td := s.epoch.DefaultTickDuration
	return fmt.Sprintf("moment %d ≈ %d %s", s.moment, uint64(s.moment)*td.Value, td.Unit)
}

// ScaleOf names the temporal resolution of a being's scale — how fine or
// coarse its own reckoning of time is. It is a description of the being's
// time-sense, not a multiplier upon the world's moments.
func (s *Sovereign) ScaleOf(being *origin.Being) string {
	if being == nil {
		return ""
	}
	comp, present := being.Components["scale"]
	if !present {
		return ""
	}
	scaleName, _ := comp.Value.(string)
	if s.worldPkg == nil {
		return scaleName
	}
	for _, scale := range s.worldPkg.Scales.Scales {
		if scale.ID == scaleName || scale.Name == scaleName {
			return scale.TemporalResolution
		}
	}
	return scaleName
}

// Firmament grants sight upon the present state of all creation.
func (s *Sovereign) Firmament() *Firmament {
	return s.firmament
}

// ---------------------------------------------------------------------------
// The Firmament — totality of all that presently exists
// ---------------------------------------------------------------------------

// Firmament is the living ledger of creation.
// Every being that is, is here. Every being that was, has been released.
// The sovereign alone may reshape it; those who behold it may only read.
type Firmament struct {
	mu     sync.RWMutex
	beings map[origin.Sigil]*origin.Being
}

// NewFirmament creates the void — a world with nothing in it.
func NewFirmament() *Firmament {
	return &Firmament{
		beings: make(map[origin.Sigil]*origin.Being),
	}
}

// manifestAs speaks a being into existence under a name already chosen —
// so that a record may be written before the world is changed.
//
// The being answers as an echo, as in Behold: the caller may read what it was
// shown, never mark upon it.
func (f *Firmament) manifestAs(moment origin.Moment, sigil origin.Sigil, archetype string, components origin.ComponentSet) *origin.Being {
	f.mu.Lock()
	defer f.mu.Unlock()

	being := &origin.Being{
		Sigil:      sigil,
		Archetype:  archetype,
		Components: components,
		Manifested: moment,
	}
	f.beings[sigil] = being
	return echoOf(being)
}

// dissolve returns a being to the void at the given moment.
// Its final moment is recorded; then it is forgotten.
func (f *Firmament) dissolve(moment origin.Moment, sigil origin.Sigil) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	being, exists := f.beings[sigil]
	if !exists {
		return false
	}

	m := moment
	being.Dissolved = &m
	delete(f.beings, sigil)
	return true
}

// prepareDeltaNatures copies the values that will enter the firmament without
// changing the decree presented to the inscriber.
func prepareDeltaNatures(deltas []origin.Delta) []origin.Delta {
	prepared := slices.Clone(deltas)
	for i := range prepared {
		prepared[i].After = copyLegacyNature(prepared[i].After)
	}
	return prepared
}

func copyLegacyNature(value any) any {
	copied, err := chronos.CopyLegacyValue(value)
	if err != nil {
		// Chronos rejects values it cannot copy. Keep this value for the old
		// behavior with no inscriber or a custom one, without sharing any of
		// the other values that can be copied.
		return value
	}
	return copied
}

// legacyNatureForms keeps the canonical representation where possible. For
// other legacy natures, live founding and reads use a copy where possible;
// inscriptions and already detached restoration retain their old form.
func legacyNatureForms(value any, isolate bool) (inscription, held any) {
	if canonical, err := spec.CanonicalValue(value); err == nil {
		return canonical, canonical
	}
	if isolate {
		return value, copyLegacyNature(value)
	}
	return value, value
}

// applyDeltas scars the firmament with the prepared consequences of a decree.
// Only the sovereign calls this, and only for a decree already sealed.
func (f *Firmament) applyDeltas(moment origin.Moment, seal origin.Sigil, deltas []origin.Delta) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, delta := range deltas {
		being := f.beings[delta.Subject]
		if being == nil || being.Components == nil {
			continue
		}
		being.Components[delta.Component] = origin.Component{
			Name:     delta.Component,
			Value:    delta.After,
			Modified: moment,
			Cause:    seal,
		}
	}
}

// Behold reveals a single being by its sigil.
// If the being has dissolved, there is nothing to behold.
//
// What is revealed is an echo, never the being itself. Natures that Chronos can
// inscribe are copied; changing their echo cannot change the firmament. Values
// outside that domain may still be present if there is no inscriber or a custom
// one accepts them.
func (f *Firmament) Behold(sigil origin.Sigil) *origin.Being {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return echoOf(f.beings[sigil])
}

// echoOf renders a being as a likeness, with separate copies of the natures
// Chronos can inscribe.
//
// This comment used to say that should a world ever entrust a component with
// something held by reference, the likeness would share it, and the sharing
// would have to be severed here. That condition was not hypothetical: a
// component's nature is typed `interface{}`, and a component holding a map was
// handed to every beholder by reference. A reader could edit what it was shown
// and thereby rewrite stored truth with no decree to answer for the change,
// which is the one thing this firmament exists to prevent. It was verified by
// probe before being fixed: two successive Beholds, the first one mutated, the
// second bearing the mutation.
//
// Keep the canonical representation where possible, and copy other supported
// legacy values without flattening their Go types.
func echoOf(being *origin.Being) *origin.Being {
	if being == nil {
		return nil
	}

	echo := *being
	if being.Components != nil {
		echo.Components = make(origin.ComponentSet, len(being.Components))
		for name, component := range being.Components {
			_, component.Value = legacyNatureForms(component.Value, true)
			echo.Components[name] = component
		}
	}
	if being.Dissolved != nil {
		hour := *being.Dissolved
		echo.Dissolved = &hour
	}
	return &echo
}

// Census counts all extant beings in the firmament.
func (f *Firmament) Census() int {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return len(f.beings)
}

// Congregation gathers every living being into a single assembly.
// This is how the world is perceived in its entirety.
// Each is an echo, as in Behold: the assembly may be read, never written into.
func (f *Firmament) Congregation() []*origin.Being {
	f.mu.RLock()
	defer f.mu.RUnlock()

	assembly := make([]*origin.Being, 0, len(f.beings))
	for _, being := range f.beings {
		assembly = append(assembly, echoOf(being))
	}
	return assembly
}
