package chronos

// This file answers a second question about the same stone: why was one
// recorded deed refused?
//
// It is not a second traversal. AskWhy begins at a fact and finds the deed that
// last wrote it; a denial writes nothing, so no fact names it, and the five
// fields of Why are pinned by two tests that exist to keep a verse payload out
// of an ancestry answer. What a refusal needs is the deed itself, the facts it
// read, and the same closure AskWhy already walks. So this file starts the
// existing walk at an event instead of at a writer, and reuses groundReads,
// terminusOf, orderCauses, orderRoots, and lastWriterBefore unchanged.
//
// The discriminators are checked here, once, before any answer exists: a
// refusal is a deed the world typed "denied" and wrote nothing for. A granted
// deed, an error deed, and a denial that somehow bears writes are each refused
// with their own error. No caller receives a refusal-shaped answer for a deed
// that is not one.
//
// What this file does not do is decode the denial payload. The recorded reason,
// law, and prayer are the projection's business (nous/resident); the stone's
// business is that the deed stands, what it read, and what it descends from.

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// Errors an event-addressed asking raises. Each is a refusal to pretend.
var (
	// ErrUnknownDeed is raised when no verse on the stone bears the named deed.
	// The asking then has no subject, and inventing one would be the whole
	// failure this query exists to prevent.
	ErrUnknownDeed = errors.New("chronos: no verse bears this deed")

	// ErrNotADenial is raised when the deed stands but is not a recorded
	// refusal: a granted deed, an error deed, a prayer cause, or any other
	// event. Those are different questions, and answering them here would make
	// one word carry two meanings.
	ErrNotADenial = errors.New("chronos: the deed is not a denial")

	// ErrDenialWrites is raised when a deed typed "denied" bears writes. A
	// refusal is an adjudication that changed nothing; a denial that wrote is a
	// torn record, and naming it a refusal would hide the tear.
	ErrDenialWrites = errors.New("chronos: a denial wrote facts")
)

// ReadWitness is one fact a deed read, and the deed that last wrote it strictly
// before the queried deed.
//
// It is the refusal's read set, not a second ancestry. The writer named here is
// the same writer groundReads required to be a direct parent; this only renders
// what that check already proved.
type ReadWitness struct {
	// Path is the canonical address of the fact that was read.
	Path string `json:"path"`

	// Writer is the deed that last wrote the fact before the queried deed.
	Writer spec.EventID `json:"writer"`
}

// DeedWhy is an event-addressed answer: the carved deed, the facts it read, and
// the closure AskWhy would walk from that deed.
//
// It carries the deed as the stone holds it — including the payload the
// projection must decode — because the traversal does not interpret that
// payload. It deliberately does not extend Why, whose five fields are pinned
// against exactly this kind of addition.
type DeedWhy struct {
	// Deed is the queried deed, as an owned echo of the stone.
	Deed AionDecree `json:"deed"`

	// Reads are the facts the deed read, in the deed's recorded order, each
	// with the deed that actually wrote it.
	Reads []ReadWitness `json:"reads"`

	// Causes are every deed reached, ordered by depth and then by event id.
	Causes []Cause `json:"causes"`

	// Roots are the termini the asking ended at, ordered by event id.
	Roots []spec.CausalRoot `json:"roots"`
}

// WhyEvent answers why one recorded denial stands, addressed by its event.
//
// The answer is grounded or it is an error. The stone must be verified (born
// live in this process, or a successful verification replay), the named deed
// must stand on it, the deed must be a denial, and the denial must have written
// nothing. Then the walk must reach only typed roots. A raised stone that no
// replay has judged is storage; naming a denial in it as history would be the
// same lie AskWhy refuses.
//
// The authority is the same RootAuthority AskWhy takes, for the same reason:
// the traversal holds the stone and not the scripture, so it cannot tell a root
// the world authorised from one a caller merely typed.
func (l *Ledger) WhyEvent(event spec.EventID, authority RootAuthority) (*DeedWhy, error) {
	var roots map[spec.EventID]spec.CausalRoot
	if authority != nil {
		roots = authority.Roots()
	}

	l.seal.RLock()
	defer l.seal.RUnlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return nil, err
	}

	place, carved := l.deedIndex[event]
	if !carved {
		return nil, fmt.Errorf("%w: %s", ErrUnknownDeed, event)
	}
	deed := l.deeds[place]
	if deed.Event.Type != "denied" {
		return nil, fmt.Errorf("%w: %s is %q", ErrNotADenial, event, deed.Event.Type)
	}
	if len(deed.Wrote) != 0 {
		return nil, fmt.Errorf("%w: %s wrote %d facts", ErrDenialWrites, event, len(deed.Wrote))
	}

	reads, err := l.readWitnesses(deed, place)
	if err != nil {
		return nil, err
	}

	// The maps are fresh for every asking. A shared visited set would let one
	// question's ancestry silence another's, and a shared active set would
	// report a cycle across two unrelated asks.
	visited := make(map[spec.EventID]bool)
	active := make(map[spec.EventID]bool)
	reached := make(map[spec.EventID]Cause)
	grounded := make(map[spec.EventID]spec.CausalRoot)
	genesisRoots := make(map[spec.EventID]bool)

	if err := l.walk(event, 0, visited, active, reached, grounded, genesisRoots, roots); err != nil {
		return nil, err
	}

	return &DeedWhy{
		Deed:   echoOfAionDecree(deed),
		Reads:  reads,
		Causes: orderCauses(reached),
		Roots:  orderRoots(grounded),
	}, nil
}

// readWitnesses renders the facts one deed read and the deeds that actually
// wrote them.
//
// The walk's groundReads has already refused any read whose actual last writer
// was not a direct parent. This function performs the same last-writer scan to
// name that writer; it does not re-decide grounding, and it must not grow a
// second set of semantics. The three bound paths — the world clock and the two
// subject identities — are not written by any deed; they are grounded in the
// genesis parent, which groundReads required the deed to name.
func (l *Ledger) readWitnesses(deed AionDecree, place int) ([]ReadWitness, error) {
	witnesses := make([]ReadWitness, 0, len(deed.Read))
	for _, path := range deed.Read {
		canonical, err := canonicalReadAddress(path)
		if err != nil {
			return nil, fmt.Errorf("%w: %s reads %q: %v",
				ErrUngroundedRead, deed.Event.EventID, path, err)
		}
		var writer spec.EventID
		if canonical == "world.time" || canonical == spec.SubjectSelfIDPath ||
			canonical == spec.SubjectIncarnationIDPath {
			if len(l.deeds) == 0 {
				return nil, fmt.Errorf("%w: %s reads %q before any deed stands",
					ErrUngroundedRead, deed.Event.EventID, path)
			}
			writer = l.deeds[0].Event.EventID
		} else {
			found := false
			writer, found, err = l.lastWriterBefore(canonical, place)
			if err != nil {
				return nil, fmt.Errorf("%w: %s reads %q: %v",
					ErrUngroundedRead, deed.Event.EventID, path, err)
			}
			if !found {
				return nil, fmt.Errorf("%w: %s reads %q, which no earlier deed wrote",
					ErrUngroundedRead, deed.Event.EventID, path)
			}
		}
		witnesses = append(witnesses, ReadWitness{Path: canonical, Writer: writer})
	}
	return witnesses, nil
}
