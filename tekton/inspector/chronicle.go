// The inspector is the lamp carried into the record.
//
// A world that cannot be questioned is a world that cannot be trusted. The
// ledger holds every cause, but holding is not the same as answering; an
// unexamined chronicle keeps its secrets as surely as no chronicle at all.
// Here are the instruments: to trace a decree to its first cause, to follow a
// lineage through its descent, to raise the firmament as it stood at any past
// moment, and to ask of the record whether it is whole.
package inspector

import (
	"fmt"
	"sort"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
)

// --- The Chronicle ---

// Chronicle is a record opened for questioning, never for writing.
// What it holds it will answer for; what it answers it will not alter.
type Chronicle struct {
	ledger  *chronos.Ledger
	decrees []*origin.Decree
	origin  string
}

// Open reads a quiescent chronicle without altering its bytes. A live writer
// or a tail requiring recovery is refused; inspection never repairs the source.
func Open(path string) (*Chronicle, error) {
	ledger, err := chronos.InspectJournal(path)
	if err != nil {
		return nil, err
	}
	return FromLedger(ledger, path), nil
}

// FromLedger opens a chronicle over a ledger already in hand.
func FromLedger(ledger *chronos.Ledger, provenance string) *Chronicle {
	chronicle := &Chronicle{
		ledger: ledger,
		origin: provenance,
	}

	// The record in the order it was written. Span over all of time is the
	// ledger's own account of its sequence. A passage the stone cannot echo is
	// an empty chronicle, not a chronicle with holes in it: the chronicle's
	// account of its sequence must be whole or absent.
	decrees, err := ledger.Span(0, ^origin.Moment(0))
	if err != nil {
		return nil
	}
	chronicle.decrees = decrees

	return chronicle
}

// Count tells how many decrees the chronicle holds.
func (c *Chronicle) Count() int { return len(c.decrees) }

// Provenance names where this chronicle was read from.
func (c *Chronicle) Provenance() string { return c.origin }

// Horizon reports the first and last moments the chronicle witnessed.
// An empty chronicle has no horizon at all.
func (c *Chronicle) Horizon() (first, last origin.Moment, witnessed bool) {
	if len(c.decrees) == 0 {
		return 0, 0, false
	}
	first, last = c.decrees[0].Moment, c.decrees[0].Moment
	for _, decree := range c.decrees {
		if decree.Moment < first {
			first = decree.Moment
		}
		if decree.Moment > last {
			last = decree.Moment
		}
	}
	return first, last, true
}

// Decrees hands back the whole record, in the order it was written.
func (c *Chronicle) Decrees() []*origin.Decree {
	return append([]*origin.Decree(nil), c.decrees...)
}

// --- Tracing ---

// A Cause is one link in the chain that led to a decree — the decree itself,
// and how far it stands from the question that was asked.
type Cause struct {
	Decree     *origin.Decree
	Remove     int  // generations back from the decree first asked after
	FirstCause bool // nothing in this chronicle gave rise to it
}

// Trace follows a decree back toward its first causes, breadth by breadth.
// A decree whose forebears lie beyond this chronicle is a first cause here,
// though it may have had causes in an age this stone does not hold.
func (c *Chronicle) Trace(seal origin.Sigil, depth int) ([]Cause, error) {
	if _, err := c.ledger.Recall(seal); err != nil {
		return nil, err
	}

	var chain []Cause
	beheld := map[origin.Sigil]bool{}
	horizon := []origin.Sigil{seal}

	for remove := 0; remove <= depth && len(horizon) > 0; remove++ {
		var priors []origin.Sigil

		for _, sigil := range horizon {
			if beheld[sigil] {
				continue
			}
			beheld[sigil] = true

			decree, err := c.ledger.Recall(sigil)
			if err != nil {
				continue // a thread that leads beyond this chronicle
			}

			known := 0
			for _, ancestor := range decree.Ancestry {
				if _, err := c.ledger.Recall(ancestor); err == nil {
					priors = append(priors, ancestor)
					known++
				}
			}

			chain = append(chain, Cause{
				Decree:     decree,
				Remove:     remove,
				FirstCause: known == 0,
			})
		}

		horizon = priors
	}

	return chain, nil
}

// --- Lineage ---

// A Descent is one being's place in a line of descent.
type Descent struct {
	Being      origin.Sigil
	Parent     origin.Sigil // empty for a founder
	Generation int
	Born       origin.Moment
	Died       origin.Moment // the moment of dissolution
	Dissolved  bool
	Issue      []origin.Sigil // those it begot
}

// Lineage follows a being's descent through the record: who begot it, and whom
// it begot in turn. Birth is read from the founding decree, and parentage from
// the ancestry that founding names.
//
// This is how one asks whether a population evolved: not by trusting a summary,
// but by walking the line and seeing what was inherited.
func (c *Chronicle) Lineage(founder origin.Sigil) ([]Descent, error) {
	born := map[origin.Sigil]origin.Moment{}
	died := map[origin.Sigil]origin.Moment{}
	parent := map[origin.Sigil]origin.Sigil{}
	issue := map[origin.Sigil][]origin.Sigil{}

	// Which decree founded which being, so a child's ancestry can be read back
	// to the parent that divided.
	foundedBy := map[origin.Sigil]origin.Sigil{}
	for _, decree := range c.decrees {
		if decree.Canon != "genesis" {
			continue
		}
		for _, subject := range decree.Subjects {
			switch decree.Verb {
			case "manifest":
				born[subject] = decree.Moment
				foundedBy[decree.Seal] = subject
			case "dissolve":
				died[subject] = decree.Moment
			}
		}
	}

	// A founding whose ancestry names a division descends from that division's
	// petitioner. The ledger already holds the tree; here it is read.
	for _, decree := range c.decrees {
		if decree.Canon != "genesis" || decree.Verb != "manifest" {
			continue
		}
		for _, ancestor := range decree.Ancestry {
			forebear, err := c.ledger.Recall(ancestor)
			if err != nil {
				continue
			}
			if forebear.Petitioner == "" {
				continue
			}
			for _, child := range decree.Subjects {
				parent[child] = forebear.Petitioner
				issue[forebear.Petitioner] = append(issue[forebear.Petitioner], child)
			}
		}
	}

	if _, everLived := born[founder]; !everLived {
		return nil, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("no being named %s was ever founded in this chronicle", founder))
	}

	// Walk downward from the founder, generation by generation.
	var line []Descent
	generation := map[origin.Sigil]int{founder: 0}
	horizon := []origin.Sigil{founder}
	beheld := map[origin.Sigil]bool{}

	for len(horizon) > 0 {
		var next []origin.Sigil

		for _, being := range horizon {
			if beheld[being] {
				continue
			}
			beheld[being] = true

			descent := Descent{
				Being:      being,
				Parent:     parent[being],
				Generation: generation[being],
				Born:       born[being],
				Issue:      issue[being],
			}
			if moment, fell := died[being]; fell {
				descent.Died = moment
				descent.Dissolved = true
			}
			line = append(line, descent)

			for _, child := range issue[being] {
				generation[child] = generation[being] + 1
				next = append(next, child)
			}
		}

		horizon = next
	}

	sort.SliceStable(line, func(i, j int) bool {
		if line[i].Generation != line[j].Generation {
			return line[i].Generation < line[j].Generation
		}
		return line[i].Born < line[j].Born
	})

	return line, nil
}

// Founders names every being the chronicle saw come into existence without a
// parent — the first of their kind in this record.
func (c *Chronicle) Founders() []origin.Sigil {
	begotten := map[origin.Sigil]bool{}
	var founded []origin.Sigil

	for _, decree := range c.decrees {
		if decree.Canon != "genesis" || decree.Verb != "manifest" {
			continue
		}
		hasForebear := false
		for _, ancestor := range decree.Ancestry {
			if _, err := c.ledger.Recall(ancestor); err == nil {
				hasForebear = true
				break
			}
		}
		for _, subject := range decree.Subjects {
			if hasForebear {
				begotten[subject] = true
			} else {
				founded = append(founded, subject)
			}
		}
	}

	kept := founded[:0]
	for _, sigil := range founded {
		if !begotten[sigil] {
			kept = append(kept, sigil)
		}
	}
	return kept
}
