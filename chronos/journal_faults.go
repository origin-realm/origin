package chronos

// A journal's failures are the stone's, not the world's. This file adds one
// opt-in seam through which a caller may script a Write or a Sync against a
// stone it opened, so that failure, reopen and replay can be exercised through
// the same public doors a world uses. It adds no durability policy, no second
// protocol and no production mode: with zero hooks the ledger behaves exactly
// as the openers it wraps, byte for byte.
//
// The seam is trusted local instrumentation, not a sandbox. A hook runs
// synchronously inside the ledger operation that reached it, holding that
// ledger's own lock; it must not mutate the verse it was given, retain the
// verse or the forwarding value beyond the call, re-enter the ledger, or start
// deferred I/O. What it may do is what a failing stone may do: take fewer
// bytes, take every byte and still report a failure, or fail a press before or
// after the real one.

import (
	"io"

	"github.com/origin-realm/origin"
)

// JournalFaults is one ledger's optional script of journal faults. A nil field
// delegates to the stone unchanged. The plan is copied into the ledger when it
// is opened, so later edits to this value reach no open ledger.
//
// Write receives a write-only forwarding value for the owned journal and the
// verse about to be written. Sync receives a function that performs the real
// press, which the hook may call once, not at all, or after its own failure.
type JournalFaults struct {
	Write func(next io.Writer, p []byte) (int, error)
	Sync  func(next func() error) error
}

// OpenPersistentLedgerWithFaults opens an exclusively owned append journal
// exactly as OpenPersistentLedger does, then attaches this ledger's fault plan
// before returning it. Open, classification, restoration and repair are the
// real opener's and are not observed by any hook; ownership is unchanged and
// still ends only at Release.
func OpenPersistentLedgerWithFaults(path string, faults JournalFaults) (*Ledger, error) {
	ledger, err := OpenPersistentLedger(path)
	if err != nil {
		return nil, err
	}
	return attachJournalFaults(ledger, faults)
}

// OpenPersistentAionLedgerWithFaults opens, restores and binds the referee
// exactly as OpenPersistentAionLedger does, then attaches this ledger's fault
// plan. A constructor failure returns no ledger and no hook ever runs.
func OpenPersistentAionLedgerWithFaults(path string, referee AionReferee, faults JournalFaults) (*Ledger, error) {
	ledger, err := OpenPersistentAionLedger(path, referee)
	if err != nil {
		return nil, err
	}
	return attachJournalFaults(ledger, faults)
}

// OpenAnchoredAionJournalWithFaults opens exactly as OpenAnchoredAionJournal,
// then attaches this ledger's fault plan for trusted test instrumentation.
func OpenAnchoredAionJournalWithFaults(path string, referee AionReferee, create bool, faults JournalFaults) (*Ledger, error) {
	ledger, err := OpenAnchoredAionJournal(path, referee, create)
	if err != nil {
		return nil, err
	}
	return attachJournalFaults(ledger, faults)
}

// attachJournalFaults wraps the journal an opener has just acquired. The ledger
// is not yet exposed to its caller, so this is the one moment its journal may be
// replaced without a lock; the seal is taken anyway so the rule "journal is
// written only under the seal" has no exception to remember.
func attachJournalFaults(ledger *Ledger, faults JournalFaults) (*Ledger, error) {
	ledger.seal.Lock()
	defer ledger.seal.Unlock()
	if ledger.journal == nil {
		// Every create-capable opener returns a ledger that owns its journal or
		// an error; a void here is a broken invariant. There is nothing to give
		// back: a ledger with no journal owns no file.
		return nil, origin.NewLament(origin.LamentInternal,
			"chronos: the opened stone holds no journal for a fault plan")
	}
	ledger.journal = &faultJournal{journal: ledger.journal, faults: faults}
	return ledger, nil
}

// faultJournal is one ledger's journal with its plan attached. Write and Sync
// pass through the plan when it names them and delegate when it does not; Close
// is never intercepted, so the owned file is always released exactly as it
// would be without this seam.
type faultJournal struct {
	journal journalWriter
	faults  JournalFaults
}

func (f *faultJournal) Write(p []byte) (int, error) {
	if f.faults.Write == nil {
		return f.journal.Write(p)
	}
	return f.faults.Write(writeOnlyJournal{next: f.journal}, p)
}

func (f *faultJournal) Sync() error {
	if f.faults.Sync == nil {
		return f.journal.Sync()
	}
	return f.faults.Sync(f.journal.Sync)
}

func (f *faultJournal) Close() error { return f.journal.Close() }

// writeOnlyJournal is the value a Write hook is given: one Write method and
// nothing else. The owned file's Close, Seek, Truncate, Sync and native handle
// are not reachable through it, so a hook cannot take the ledger's ownership,
// move its append point or press the stone behind the ledger's back.
type writeOnlyJournal struct{ next io.Writer }

func (w writeOnlyJournal) Write(p []byte) (int, error) { return w.next.Write(p) }

// writeWholeVerse presses one verse to the stone and weighs the chisel's count
// as well as its error. A stone that reports success after taking fewer bytes
// than the verse has not borne it whole: the missing bytes are never retried,
// because the record's place on the stone is the one thing a retry would move.
// A stone that reports its own failure keeps that failure's identity.
func writeWholeVerse(journal journalWriter, verse []byte) error {
	n, err := journal.Write(verse)
	if err != nil {
		return err
	}
	if n != len(verse) {
		return io.ErrShortWrite
	}
	return nil
}
