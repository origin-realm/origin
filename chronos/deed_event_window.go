package chronos

import "github.com/origin-realm/origin/proto/spec"

// CarvedEventWindow answers the retained extent and owned event fields within
// an inclusive ledger-position interval, from one reading of the stone.
// Positions start at one. Zero may be a bound but names no event. An end past
// the extent is clamped, and an empty interval returns no events.
//
// Like Deeds, this is storage, including records from every run. It does not
// verify history or apply a viewer's grant.
func (l *Ledger) CarvedEventWindow(from, through spec.LedgerPosition) (spec.LedgerPosition, []spec.Decree) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	total := spec.LedgerPosition(len(l.deeds))
	last := min(through, total)
	if last == 0 || from > last {
		return total, nil
	}
	// Accepted live and restored deeds occupy contiguous positions at
	// index+1. Both bounds now fit int because last is within l.deeds.
	first := max(from, 1) - 1
	events := make([]spec.Decree, int(last-first))
	for index, deed := range l.deeds[int(first):int(last)] {
		events[index] = echoOfAionDecree(AionDecree{Event: deed.Event}).Event
	}
	return total, events
}
