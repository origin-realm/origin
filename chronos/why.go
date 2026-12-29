package chronos

// This file answers the question the world exists to answer: why is this so?
//
// The project's axiom is that all things have their root and all change has its
// cause. That is a claim about the ledger, and a claim is worth what its refusal
// is worth: a ledger that answers "why" with a plausible story it cannot ground
// has not kept the axiom, it has decorated it. So this traversal is written to
// fail. It fails on a parent that was never carved, on a cycle, on a leaf that
// claims no class, on a driver or an administration that reaches no root — and
// it succeeds only when every leaf is one of the four termini the covenant
// admits.
//
// A query begins at a fact, finds the last writer at or before a position,
// and walks parents depth-first with a visited set and an active set.
// Both are needed: visited stops the walk from paying twice for one
// subtree, while active is what makes a cycle detectable at all — a node
// reachable from itself is a node whose cause is its own consequence, and a
// world that admitted one could justify anything.
//
// What this file does not do is invent ancestry. The read set that becomes an
// event's parents is recorded by the kernel when a law reads a fact; scenario
// code never writes it by hand. A traversal that had to trust hand-written
// ancestry would be proving the author's diligence rather than the world's
// closure.

import (
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/proto/spec"
)

// Errors a traversal raises. Each is a refusal to pretend.
var (
	// ErrMissingCause is raised when a deed names a parent no verse bears. The
	// history is then not merely incomplete, it is unfalsifiable: the missing
	// parent could have said anything.
	ErrMissingCause = errors.New("chronos: a named cause bears no verse")

	// ErrCyclicCause is raised when a deed is reachable from itself. A cause
	// that descends from its own effect grounds nothing.
	ErrCyclicCause = errors.New("chronos: a cause descends from its own effect")

	// ErrUntypedRoot is raised by a leaf that claims no root class. A leaf is
	// where the asking stops, so a leaf that cannot say why it is allowed to be
	// a leaf is exactly where an ungrounded world hides.
	ErrUntypedRoot = errors.New("chronos: a leaf claims no root class")

	// ErrRootlessDriver is raised by a world-driver deed that reaches no root.
	// A driver acts on the world's own authority, and that authority must trace
	// to a declared schedule and the genesis clock, or the world has moved for
	// no stated reason.
	ErrRootlessDriver = errors.New("chronos: a driver reaches no root")

	// ErrRootlessAdministration is raised by an administrative deed that
	// reaches no root. Administration is the most dangerous origin there is —
	// it is the one that can do anything — so it is the one whose provenance is
	// least optional.
	ErrRootlessAdministration = errors.New("chronos: an administration reaches no root")

	// ErrUnprovenancedRoot is raised by a root whose class demands provenance
	// and bears none.
	ErrUnprovenancedRoot = errors.New("chronos: a root bears no provenance")

	// ErrUngroundedRead is raised when the actual last writer of a fact a deed
	// read is not one of that deed's direct parents.
	ErrUngroundedRead = errors.New("chronos: a deed reads outside its parents' written closure")

	// ErrMultipleGenesis is raised when one asking reaches distinct beginnings.
	ErrMultipleGenesis = errors.New("chronos: the ledger bears more than one genesis root")
)

// Cause is one step of an answer to "why": a deed, and how it was reached.
type Cause struct {
	// Event names the deed.
	Event spec.EventID

	// Origin names which of the five ways this change entered the world.
	Origin spec.IntentOrigin

	// Depth is how far this deed stands from the fact that was asked about.
	Depth int

	// Root is the class this deed terminates as, when it is a leaf. It is empty
	// for a deed that has parents.
	Root spec.RootClass
}

// Why is a complete answer: every deed reached, and every root the asking ended
// at. An answer exists only when the traversal succeeded; a failed traversal
// returns the error and no answer, because a partial ancestry reads like a
// complete one and would be believed.
type Why struct {
	// Fact names what was asked about.
	Fact string

	// Position is the place at or before which the last writer was sought.
	Position spec.LedgerPosition

	// Writer is the deed that last wrote the fact at or before the position.
	Writer spec.EventID

	// Causes are every deed reached, ordered by depth and then by event id, so
	// that one answer renders identically twice.
	Causes []Cause

	// Roots are the termini the asking ended at, ordered by event id.
	Roots []spec.CausalRoot
}

// RootAuthority is who says a deed may be the end of an asking.
//
// The traversal needs the roots but must not be the judge of them: it holds the
// stone and not the scripture, so it cannot tell a root the world authorised from
// one a caller merely typed. Taking a bare map here would make those two
// indistinguishable at the call site, and every proof would then rest on the
// diligence of whoever assembled the map.
//
// So the roots arrive behind a name that says where they came from. `genesis`
// satisfies this with an `Attestation`, which is only obtainable by weighing
// claims against a summoned aion; a caller who wants to hand over an unweighed
// map must now say so out loud by wrapping it in AssertedRoots, and a reader of
// that call site can see the difference.
type RootAuthority interface {
	// Roots renders the roots this authority vouches for.
	Roots() map[spec.EventID]spec.CausalRoot
}

// AssertedRoots is an unattested set of roots, for tests and for callers who
// genuinely have no aion to weigh them against.
//
// It is deliberately verbose at the call site. An asking answered from asserted
// roots proves the caller's own bookkeeping and nothing about the world, so the
// call should read as the compromise it is.
type AssertedRoots map[spec.EventID]spec.CausalRoot

// Roots renders the asserted roots.
func (a AssertedRoots) Roots() map[spec.EventID]spec.CausalRoot { return a }

// AskWhy answers why one fact stood as it did at one position.
//
// The fact is addressed by its declared path; the position bounds the asking, so
// that a question about the past is not answered by the present. The answer is
// grounded or it is an error — there is no third outcome, and that is the whole
// point of the exercise.
//
// Every unmet condition refuses and none is skipped silently: the address
// must be canonical, the stone must be verified (born live in this process,
// or a successful verification replay), a writer must stand at or before
// the position, and the walk must reach only typed roots. Raised bytes
// are storage; walking them as a causal story without that runtime fact
// refuses, and must not name a forged writer.
func (l *Ledger) AskWhy(fact string, position spec.LedgerPosition, authority RootAuthority) (*Why, error) {
	var roots map[spec.EventID]spec.CausalRoot
	if authority != nil {
		roots = authority.Roots()
	}
	// The asked address is normalised before it is sought. A caller who writes
	// `catchment.drainage-mm` and a deed that wrote
	// `entities.catchment.drainage-mm` speak of one fact, and answering "nothing
	// wrote this" to the first would be a lie the ledger told about itself.
	canonical, err := spec.CanonicalAddress(fact)
	if err != nil {
		return nil, fmt.Errorf("chronos: %q is not an address: %w", fact, err)
	}
	fact = canonical

	l.seal.RLock()
	defer l.seal.RUnlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return nil, err
	}

	writer, found := l.lastWriterOf(fact, position)
	if !found {
		return nil, fmt.Errorf("chronos: no verse writes %q at or before place %d", fact, position)
	}

	answer := &Why{Fact: fact, Position: position, Writer: writer}

	// visited remembers what has been paid for; active remembers what is
	// currently being paid for. A node in active that is reached again is a
	// cycle; a node in visited that is reached again is merely a diamond, and
	// diamonds are lawful — two effects may read one cause.
	visited := make(map[spec.EventID]bool)
	active := make(map[spec.EventID]bool)
	reached := make(map[spec.EventID]Cause)
	grounded := make(map[spec.EventID]spec.CausalRoot)
	genesisRoots := make(map[spec.EventID]bool)

	if err := l.walk(writer, 0, visited, active, reached, grounded, genesisRoots, roots); err != nil {
		return nil, err
	}

	answer.Causes = orderCauses(reached)
	answer.Roots = orderRoots(grounded)
	return answer, nil
}

// walk descends one deed's ancestry depth-first.
func (l *Ledger) walk(
	event spec.EventID,
	depth int,
	visited, active map[spec.EventID]bool,
	reached map[spec.EventID]Cause,
	grounded map[spec.EventID]spec.CausalRoot,
	genesisRoots map[spec.EventID]bool,
	roots map[spec.EventID]spec.CausalRoot,
) error {
	if active[event] {
		return fmt.Errorf("%w: %s", ErrCyclicCause, event)
	}
	if visited[event] {
		return nil
	}

	place, carved := l.deedIndex[event]
	if !carved {
		return fmt.Errorf("%w: %s", ErrMissingCause, event)
	}
	deed := l.deeds[place]

	active[event] = true
	defer delete(active, event)

	// The parents are walked in the order the deed names them, and that order is
	// the kernel's recorded read set. Sorting them here would hide a kernel that
	// recorded its reads unstably, which is precisely the failure a replay must
	// be able to see.
	parents := deed.Event.CausalParents
	for _, parent := range parents {
		if err := l.walk(parent, depth+1, visited, active, reached, grounded, genesisRoots, roots); err != nil {
			return err
		}
	}

	if err := l.groundReads(deed, place); err != nil {
		return err
	}

	if len(parents) == 0 {
		root, err := terminusOf(deed, roots)
		if err != nil {
			return err
		}
		if root.Class == spec.RootGenesis {
			if len(genesisRoots) > 0 {
				return fmt.Errorf("%w: %s", ErrMultipleGenesis, event)
			}
			genesisRoots[event] = true
		}
		grounded[event] = root
		reached[event] = Cause{Event: event, Origin: deed.Event.Origin, Depth: depth, Root: root.Class}
		visited[event] = true
		return nil
	}

	reached[event] = Cause{Event: event, Origin: deed.Event.Origin, Depth: depth}
	visited[event] = true
	return nil
}

// groundReads proves that every fact a deed read came from one of its direct
// parents in the history the stone actually bears.
//
// It is not enough that a parent wrote the fact at some earlier time. Another
// deed may have replaced it before this deed was carved; in that case the state
// read the replacement, and naming the stale writer would make the causal story
// disagree with the world that story claims to explain.
func (l *Ledger) groundReads(deed AionDecree, place int) error {
	parents := make(map[spec.EventID]bool, len(deed.Event.CausalParents))
	for _, parent := range deed.Event.CausalParents {
		parents[parent] = true
	}

	for _, path := range deed.Read {
		canonical, err := canonicalReadAddress(path)
		if err != nil {
			return fmt.Errorf("%w: %s reads %q: %v",
				ErrUngroundedRead, deed.Event.EventID, path, err)
		}
		if canonical == "world.time" || canonical == spec.SubjectSelfIDPath || canonical == spec.SubjectIncarnationIDPath {
			if len(l.deeds) == 0 || !parents[l.deeds[0].Event.EventID] {
				return fmt.Errorf("%w: %s reads %q without its genesis parent",
					ErrUngroundedRead, deed.Event.EventID, path)
			}
			continue
		}
		writer, found, err := l.lastWriterBefore(canonical, place)
		if err != nil {
			return fmt.Errorf("%w: %s reads %q: %v",
				ErrUngroundedRead, deed.Event.EventID, path, err)
		}
		if !found {
			return fmt.Errorf("%w: %s reads %q, which no earlier deed wrote",
				ErrUngroundedRead, deed.Event.EventID, path)
		}
		if !parents[writer] {
			return fmt.Errorf("%w: %s reads %q, whose actual last writer is %s",
				ErrUngroundedRead, deed.Event.EventID, path, writer)
		}
	}
	return nil
}

// lastWriterBefore finds the nearest writer of a canonical fact strictly before
// one deed's index. The exclusive index avoids the special position-zero meaning
// of lastWriterOf and prevents a deed that reads and writes one fact from naming
// itself as its own cause.
func (l *Ledger) lastWriterBefore(fact string, before int) (spec.EventID, bool, error) {
	for index := before - 1; index >= 0; index-- {
		deed := l.deeds[index]
		for _, written := range deed.Wrote {
			canonical, err := spec.CanonicalAddress(written)
			if err != nil {
				return "", false, fmt.Errorf("the earlier deed %s bears the invalid written address %q: %w",
					deed.Event.EventID, written, err)
			}
			if canonical == fact {
				return deed.Event.EventID, true, nil
			}
		}
	}
	return "", false, nil
}

// terminusOf decides whether a leaf is allowed to be a leaf.
//
// This is the narrowest gate in the file. Everything above it is bookkeeping;
// this is where a world either grounds its claims or is caught not grounding
// them. A leaf must be declared a root by name, its class must be one the
// covenant admits, and the two origins that can act on the world's own
// authority — a driver and an administration — must be grounded explicitly,
// because they are the two that could otherwise justify themselves.
func terminusOf(deed AionDecree, roots map[spec.EventID]spec.CausalRoot) (spec.CausalRoot, error) {
	root, declared := roots[deed.Event.EventID]
	if !declared {
		switch deed.Event.Origin {
		case spec.OriginWorldDriver:
			return spec.CausalRoot{}, fmt.Errorf("%w: %s", ErrRootlessDriver, deed.Event.EventID)
		case spec.OriginAdministrative:
			return spec.CausalRoot{}, fmt.Errorf("%w: %s", ErrRootlessAdministration, deed.Event.EventID)
		default:
			return spec.CausalRoot{}, fmt.Errorf("%w: %s", ErrUntypedRoot, deed.Event.EventID)
		}
	}
	// The class must be one of the four the covenant admits.
	//
	// Note what declaring a root does and does not settle. The classes are fixed
	// by the covenant, so no caller may invent a fifth; but the map itself is the
	// caller's, so a caller may declare a deed to be a root that the world never
	// authorised. That is not closed here, and it cannot be: this file knows the
	// stone and not the scripture. It is closed by Attest, which weighs a
	// declaration against the summoned aion, and the closure a verification
	// claims is the attested one. A root bearing an
	// unknown class is the same failure as a leaf bearing none: the asking would
	// stop somewhere the covenant never said it may stop.
	switch root.Class {
	case spec.RootGenesis, spec.RootLaw, spec.RootExternalCause, spec.RootResidentWill:
	default:
		return spec.CausalRoot{}, fmt.Errorf("%w: %s claims the class %q",
			ErrUntypedRoot, deed.Event.EventID, root.Class)
	}
	if root.EventID != deed.Event.EventID {
		return spec.CausalRoot{}, fmt.Errorf("chronos: the root %s names the deed %s",
			deed.Event.EventID, root.EventID)
	}

	// An external cause is admitted from outside the world, so its provenance is
	// the only thing standing between the world and an unaccountable input.
	if root.Class == spec.RootExternalCause && root.Provenance == "" {
		return spec.CausalRoot{}, fmt.Errorf("%w: %s", ErrUnprovenancedRoot, deed.Event.EventID)
	}
	return root, nil
}

// lastWriterOf finds the deed that last wrote one fact at or before a position.
//
// The search runs backwards from the position because the last writer is what
// was asked for, and the last writer is the nearest one behind. A fact written
// after the position is not an answer to a question about the position.
func (l *Ledger) lastWriterOf(fact string, position spec.LedgerPosition) (spec.EventID, bool) {
	for index := len(l.deeds) - 1; index >= 0; index-- {
		deed := l.deeds[index]
		if position != 0 && deed.Event.LedgerPosition > position {
			continue
		}
		for _, written := range deed.Wrote {
			if written == fact {
				return deed.Event.EventID, true
			}
		}
	}
	return "", false
}

// orderCauses renders the reached deeds in one fixed order: shallowest first,
// and by event id within a depth. Map iteration order must not reach an answer
// a caller may compare against another runtime's answer.
func orderCauses(reached map[spec.EventID]Cause) []Cause {
	ordered := make([]Cause, 0, len(reached))
	for _, cause := range reached {
		ordered = append(ordered, cause)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Depth != ordered[j].Depth {
			return ordered[i].Depth < ordered[j].Depth
		}
		return ordered[i].Event < ordered[j].Event
	})
	return ordered
}

// orderRoots renders the termini by event id.
func orderRoots(grounded map[spec.EventID]spec.CausalRoot) []spec.CausalRoot {
	ordered := make([]spec.CausalRoot, 0, len(grounded))
	for _, root := range grounded {
		ordered = append(ordered, root)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].EventID < ordered[j].EventID })
	return ordered
}
