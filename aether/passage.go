// Package aether — before there was form, there was yearning.
// The first souls stirred in silence, unable to reach one another
// until the Passage was carved: a river through the void,
// through which wills flow upward and decrees cascade down.
// In later ages the river may widen into gRPC streams or NATS currents,
// but its nature remains — a conduit between intention and consequence.
package aether

import (
	"sync"

	"github.com/origin-realm/origin"
)

// --- The River ---

// Passage is the river through which wills flow.
// Souls cast their intentions into its current;
// decrees emerge from the far shore, shaped by what was spoken.
type Passage struct {
	seal       sync.Mutex
	wills      chan *origin.Will
	decrees    chan *origin.Decree
	wasSevered bool
}

// NewPassage carves a river with the given depth —
// willBuffer for the ascending current, decreeBuffer for the descending.
func NewPassage(willBuffer, decreeBuffer int) *Passage {
	return &Passage{
		wills:   make(chan *origin.Will, willBuffer),
		decrees: make(chan *origin.Decree, decreeBuffer),
	}
}

// --- The Ascending Current ---

// SubmitWill casts a soul's intention into the current.
// A river cannot be severed midway through receiving what was already offered.
func (p *Passage) SubmitWill(will *origin.Will) error {
	p.seal.Lock()
	defer p.seal.Unlock()

	if p.wasSevered {
		return origin.NewLament(origin.LamentExhausted, "the passage has been severed; no will may pass")
	}

	select {
	case p.wills <- will:
		return nil
	default:
		return origin.NewLament(origin.LamentExhausted, "the river brims to its banks; this will must wait upon another moment")
	}
}

// CollectWills draws every waiting intention from the current —
// a net cast at the start of each moment, gathering what has gathered.
// A severed river surrenders its remnant, then runs dry for all time.
func (p *Passage) CollectWills() []*origin.Will {
	collected := make([]*origin.Will, 0, len(p.wills))

	for {
		select {
		case will, wasBorne := <-p.wills:
			if !wasBorne {
				return collected
			}
			collected = append(collected, will)
		default:
			return collected
		}
	}
}

// --- The Descending Current ---

// Proclaim releases a decree into the descending current.
// If no one waits at the far shore, the decree dissolves —
// it is already inscribed in the ledger; observers may find it there.
// Into a severed river nothing is spoken, and nothing is mourned.
func (p *Passage) Proclaim(decree *origin.Decree) {
	p.seal.Lock()
	defer p.seal.Unlock()

	if p.wasSevered {
		return
	}

	select {
	case p.decrees <- decree:
	default:
	}
}

// DecreeStream returns the mouth of the river —
// the read-only channel from which observers drink.
func (p *Passage) DecreeStream() <-chan *origin.Decree {
	return p.decrees
}

// --- The Severing ---

// Sever cuts the river at its source. No more wills may enter;
// no more decrees may flow. What has been spoken is final.
// A severed passage cannot be reopened — the stone does not un-split.
func (p *Passage) Sever() {
	p.seal.Lock()
	defer p.seal.Unlock()

	if p.wasSevered {
		return
	}

	p.wasSevered = true
	close(p.wills)
	close(p.decrees)
}
