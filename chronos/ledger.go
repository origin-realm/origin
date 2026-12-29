// Package chronos maintains the causality ledger —
// the append-only record of all that has transpired.
package chronos

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/proto/spec"
)

// --- The Ledger ---

// Ledger is the memory of the world. What is inscribed here endures forever.
// It implements genesis.Inscriber.
// journalWriter is the stone's write surface: the chisel that presses verses
// to the storage. *os.File satisfies it; tests inject a failing surface to
// prove that a stone which did not hold fast refuses further inscription.
type journalWriter interface {
	io.Writer
	Sync() error
	Close() error
}

// ErrStoneAmbiguous is raised when a write or sync failed after bytes may
// have reached the stone: the ledger's memory and the storage may disagree,
// and a world that cannot say what it has already recorded must not record
// anything further until the stone is raised again.
var ErrStoneAmbiguous = errors.New("chronos: the stone is ambiguous; raise it again before writing")

// ErrUnverifiedHistory refuses a reader that would speak of raised bytes as
// a world's history before a verification replay has entitled them. Raising
// a journal is storage; this error is the named refusal of every surface
// that would narrate those bytes without that runtime fact.
var ErrUnverifiedHistory = errors.New("chronos: this history is unverified")

// ErrHistoryChanged refuses authority for a snapshot that no longer describes
// the append-only ledger. It is a runtime guard, not a journal format.
var ErrHistoryChanged = errors.New("chronos: history changed after the replay snapshot")

// ErrHistoryAdopting refuses mutation while a verified snapshot is being joined
// to its rebuilt runtime. Refusal, rather than waiting, permits reentrant readers.
var ErrHistoryAdopting = errors.New("chronos: history is being adopted")

type Ledger struct {
	seal    sync.RWMutex
	decrees []*origin.Decree
	index   map[origin.Sigil]int
	lineage map[origin.Sigil][]origin.Sigil
	wills   map[origin.Sigil]*origin.Will
	journal journalWriter
	// New may own a nonempty file solely to exclude other writers. Its
	// first append must restore the prefix before consulting any index.
	unloaded *ownedJournal
	loading  chan struct{} // closed when the first load finishes or ownership ends
	prefix   *prefixIndex
	// stoneAmbiguous marks a ledger whose memory and stone may disagree: a
	// write or sync failed after bytes may have reached the storage. Nothing
	// more may be inscribed until the stone is raised again from the journal.
	stoneAmbiguous bool
	// Verses set aside at the raising — torn or monstrous — so that the
	// whole chronicle need not fall with them.
	recovered int
	// Bytes struck from the stone's end at the raising: an unclosed word left
	// by a scribe who did not live to close it.
	discarded int64
	// A stone once released holds nothing more.
	released bool
	parked   *ParkedAnchoredJournal

	// The aion-mode verses, in the order inscribed, and the place of each by
	// its event id. They are kept apart from the legacy decrees because the two
	// are addressed by different names — a sigil and an event id — and a single
	// index over both would have to guess which name it was given.
	deeds     []AionDecree
	deedIndex map[spec.EventID]int
	// preparationSeals holds only two recent deed digests from live receipts.
	// Neither the journal nor a restored deed can populate these hints.
	preparationSeals [2]preparationDeedSeal
	// deedMarks lazily folds canonical deed prefixes for readers that request
	// semantic storage marks. It does not participate in an inscription or in
	// physical journal anchors, and nothing in the journal names this cache.
	deedMarks deedMarkCache
	// deedTypes is the set of event types the retained deeds bear, so that
	// asking whether the stone holds a kind of deed does not cost a copy of
	// the whole history. It is derived and rebuildable: nothing outside this
	// package may reach it, no verse carries it, and the raise rebuilds it
	// from the retained prefix rather than trusting any index a journal
	// might claim. It is written at the one door deeds enter retained memory
	// through, so it cannot drift from the slice it describes — and the live
	// path reaches that door only after the stone has taken the verse, so a
	// failed write or press leaves no type behind.
	deedTypes map[string]struct{}

	// perceptIndex is the disposable summary ring the keyed retained read
	// consults before it touches a record. It is derived from the retained
	// slice and rebuildable from it, so it is written at the one door deeds
	// enter retained memory through: it is never serialized, never restored
	// from a sidecar and never authoritative. Its zero value is an
	// unavailable ring — a read then examines records directly and an append
	// leaves it unavailable — so a ledger that lost the ring loses a hint and
	// nothing else: no deed, no event index, no issued cursor and no
	// verification fact lives here. A raise builds a new ring from zero
	// through the same accepted restoration door that rebuilds the slice.
	perceptIndex retainedPerceptIndex

	// referee is present only on an authoritative aion ledger. NewLedger is a
	// storage-only stone: useful for reading and tests, but incapable of claiming
	// that a deed belongs to a summoned aion.
	referee         AionReferee
	aionHash        spec.Hash
	refereeRevision uint64

	// verified is a runtime fact that entitles this ledger's readers to speak
	// of its deeds as a world's history. It is never serialized. Nothing read
	// from disk can set it: recallJournal always leaves it false, and
	// ledgerRecord has no field that names it. summonRecord refuses unknown
	// keys, so a forger who writes "verified": true into the journal is
	// refused as a defaced verse rather than believed. Either way the
	// runtime fact is not set from disk.
	//
	// It is set true only in this process's memory, at two constructors:
	//
	//  1. NewLedger starts true, because the ledger is empty in this process
	//     and every deed that later appears is inscribed through the live
	//     path this process already judges. That is the honest heal path: a
	//     parent that just carved a law's error may descend without a disk
	//     round-trip.
	//  2. Replay verifies every retained deed. A complete snapshot is then
	//     history; an owned native writer may instead close its sole verified
	//     final request with a new live adjudication before it grants authority.
	//
	// A forger who wants this flag true after a raise would have to write
	// this process's memory at Ledger.verified. The journal never names
	// that word.
	verified bool
	// Live-born and adopted ledgers may extend authority through live inscription.
	// A replay alone entitles only the exact append-only prefix it compared.
	liveHistory      bool
	verifiedRevision uint64
	historyRevision  uint64
	adopting         bool

	// restoredUnderReferee is whether recallJournal was handed a referee
	// during restore. RecallFromJournal and RecallAionJournal both pass
	// nil; that nil is load-bearing. Tests watch this so handing a live
	// referee into restore cannot pass silently. The journal cannot set it.
	restoredUnderReferee bool
	// anchoredFile is the actual descriptor behind an owned native journal,
	// even when the writer is wrapped for fault injection. Detached readers
	// and legacy openers cannot authorize a tail recovery.
	anchoredFile *ownedJournal
	// The unbounded intact writer retains its descriptor without creating a
	// prefix index or changing the historical record formats it accepts.
	intactFile *ownedJournal
}

// NewLedger consecrates an empty ledger held only in living memory.
func NewLedger() *Ledger {
	return &Ledger{
		decrees:   make([]*origin.Decree, 0, 4096),
		index:     make(map[origin.Sigil]int),
		lineage:   make(map[origin.Sigil][]origin.Sigil),
		wills:     make(map[origin.Sigil]*origin.Will),
		deedIndex: make(map[spec.EventID]int),
		deedTypes: make(map[string]struct{}),
		// The ring is consecrated here and nowhere else, and it stays empty
		// until the first accepted deed is folded into it.
		perceptIndex: newRetainedPerceptIndex(retainedPerceptSummaryLimit),
		verified:     true,
		liveHistory:  true,
	}
}

// RequireVerifiedHistory refuses a reader that would speak of these bytes as
// a world's history. Every unmet condition refuses and none is skipped
// silently: the ledger must be verified — born empty in this process (so
// every deed was inscribed live) or marked by a successful verification
// replay. Raised bytes that have not been replayed refuse.
func (l *Ledger) RequireVerifiedHistory() error {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.requireVerifiedHistoryLocked()
}

// VerifiedDeedCount captures the retained extent in the same reading as the
// verified-history check. Later appends cannot change that accepted prefix.
func (l *Ledger) VerifiedDeedCount() (int, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return 0, err
	}
	return len(l.deeds), nil
}

func (l *Ledger) requireVerifiedHistoryLocked() error {
	if !l.verified || (!l.liveHistory && l.verifiedRevision != l.historyRevision) {
		return ErrUnverifiedHistory
	}
	if l.stoneAmbiguous {
		return ErrStoneAmbiguous
	}
	return nil
}

func (l *Ledger) markHistoryVerified(revision uint64) error {
	l.seal.Lock()
	defer l.seal.Unlock()
	if err := l.matchSnapshotLocked(revision); err != nil {
		return err
	}
	l.verified = true
	l.verifiedRevision = revision
	return nil
}

func (l *Ledger) matchSnapshotLocked(revision uint64) error {
	if l.stoneAmbiguous {
		return ErrStoneAmbiguous
	}
	if l.unloaded != nil || l.historyRevision != revision {
		return ErrHistoryChanged
	}
	return nil
}

// NewPersistentLedger opens an exclusively owned append journal without loading
// existing records until the first append. That append restores the entire
// prefix without repairing it or granting live authority. To recover an
// interrupted tail, Release first and use OpenPersistentLedger.
// Acquisition failures answer in the internal lament its siblings use.
func NewPersistentLedger(path string) (*Ledger, error) {
	return openPersistentJournal(path, true, true)
}

// OpenPersistentLedger acquires ownership before classifying the actual file.
// Existing records are restored; only a newly created empty file starts fresh.
//
// An acquisition failure carries the same internal lament as New's. The former
// opener routed a pathname that already existed into recall and so answered
// LamentNotFound there instead; that Kind and its text are not reproduced,
// because telling the two branches apart beforehand needs exactly the
// pre-acquisition pathname stat this opener exists to remove. Classification
// failures — a defaced record, an unclosed tail — arrive in their own shape.
func OpenPersistentLedger(path string) (*Ledger, error) {
	return openPersistentJournal(path, true, false)
}

// OpenPersistentAionLedger owns and restores the journal as storage, then binds
// the host's referee for later inscriptions. Ownership does not grant replay
// authority. Release is required before another persistent opener may enter.
// Acquisition failures carry the same internal lament as New and Open; a
// parser refusal keeps the kind the classifier gave it.
func OpenPersistentAionLedger(path string, referee AionReferee) (*Ledger, error) {
	if referee == nil {
		return nil, origin.NewLament(origin.LamentInvalid,
			"chronos: an aion stone must be opened under a referee")
	}
	ledger, err := openPersistentJournal(path, true, false)
	if err != nil {
		return nil, err
	}
	return bindPersistentReferee(ledger, referee)
}

// --- Inscription ---

// The ledger speaks in verses; each verse binds a petition to its verdict.
const (
	historicalLedgerVersion = 2
	ledgerVersion           = 4
)

// ledgerRecord is one verse of the stone — the will that asked, and the decree
// that answered. A decree born of the sovereign's own hand bears no will.
//
// The aion-mode verse rides in the same record under its own version and its
// own field. One record shape with three versions keeps the reader's dispatch
// honest: it reads the number and then knows exactly which field to trust,
// rather than guessing a version from which fields happen to be populated.
type ledgerRecord struct {
	Version int            `json:"v"`
	Will    *origin.Will   `json:"will"`
	Decree  *origin.Decree `json:"decree"`

	// Aion is the aion-mode deed, present only in verses of version three.
	Aion *AionDecree `json:"aion,omitempty"`
}

// Inscribe commits a decree to eternity, unaccompanied by any will.
func (l *Ledger) Inscribe(decree *origin.Decree) error {
	return l.InscribeWithWill(nil, decree)
}

// InscribeWithWill commits a decree to eternity together with the will that
// begot it — the petition and the verdict, bound as one. A decree born of the
// sovereign's own hand (genesis) bears no will, and is inscribed with none.
// There is no undoing this act.
//
// A stone that cannot say what it already holds admits no verse: once a write or
// a press has failed, every later inscription is refused with ErrStoneAmbiguous
// until the ledger is raised from the journal again.
func (l *Ledger) InscribeWithWill(will *origin.Will, decree *origin.Decree) error {
	return l.inscribeWithWill(will, decree, false)
}

func (l *Ledger) inscribeWithWill(will *origin.Will, decree *origin.Decree, restoring bool) error {
	if decree == nil {
		return origin.NewLament(origin.LamentInvalid,
			"a void decree cannot be inscribed")
	}
	if decree.Seal == "" {
		return origin.NewLament(origin.LamentInvalid,
			"a decree without a seal is a voice without a name — it cannot be inscribed")
	}

	l.seal.Lock()
	defer l.seal.Unlock()
	if err := l.loadBeforeAppendLocked(); err != nil {
		return err
	}
	if err := l.canInscribeLegacyLocked(decree.Seal); err != nil {
		return err
	}

	// Own and validate every caller-reachable value before stone is touched. A
	// func or channel has no value semantics, and discovering one after writing
	// would leave stone bearing a decree memory must refuse.
	persistent := restoring || l.journal != nil
	ownedDecree, err := ownedLegacyDecree(decree, persistent, persistent)
	if err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("decree %s bears a value history cannot own", decree.Seal)).Wrap(err)
	}
	ownedWill, err := ownedLegacyWill(will, persistent)
	if err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the will bound to decree %s bears a value history cannot own", decree.Seal)).Wrap(err)
	}

	// A stone that cannot say what it already holds has no verse to give: an
	// inscription admitted here could carve a second copy of a decree the stone
	// already bears, and the reader that raises it would then refuse the whole
	// chronicle. The aion door refuses the same condition, and this fence stands
	// after the refusals that read retained memory — release, the seal index and
	// the ownership gate — so those keep their precedence, and before any journal
	// byte or retained decree, so an ambiguous stone advances nothing.
	if l.stoneAmbiguous {
		return ErrStoneAmbiguous
	}

	// Stone before memory: the world may remember only what stone already holds.
	if l.journal != nil {
		// Both rendering and reading can run application code. Do neither
		// under the seal. Release, adoption, a competing append or an I/O
		// failure may intervene: recheck before touching the file.
		scripture, err := func() ([]byte, error) {
			l.seal.Unlock()
			defer l.seal.Lock()
			return prepareLegacyVerse(ownedWill, ownedDecree)
		}()
		if err != nil {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("chronos: cannot restore decree %s; check its JSON and registered component types before retrying", ownedDecree.Seal)).Wrap(err)
		}
		if err := l.canInscribeLegacyLocked(ownedDecree.Seal); err != nil {
			return err
		}
		if l.stoneAmbiguous {
			return ErrStoneAmbiguous
		}
		// The chisel's count is part of its answer: a stone that took fewer
		// bytes than the verse and said nothing has not borne the verse, and
		// the ledger must not remember what stone does not hold.
		if err := writeWholeVerse(l.journal, append(scripture, '\n')); err != nil {
			l.stoneAmbiguous = true
			return origin.NewLament(origin.LamentInternal,
				fmt.Sprintf("the stone refused decree %s; the chisel broke mid-word", ownedDecree.Seal)).Wrap(err)
		}
	}

	// The point of no return. After these lines, the world remembers.
	//
	// What is remembered is the same owned copy the stone received. A caller that
	// kept the decree it inscribed can no longer edit history without a verse.
	l.index[ownedDecree.Seal] = len(l.decrees)
	l.decrees = append(l.decrees, ownedDecree)
	l.historyRevision++
	if ownedWill != nil {
		l.wills[ownedDecree.Seal] = ownedWill
	}

	// Weave this decree into the causal tapestry.
	for _, ancestor := range ownedDecree.Ancestry {
		l.lineage[ancestor] = append(l.lineage[ancestor], ownedDecree.Seal)
	}

	return nil
}

func (l *Ledger) canInscribeLegacyLocked(seal origin.Sigil) error {
	if l.prefix != nil {
		return errors.New("chronos: an anchored aion journal refuses a legacy verse")
	}
	if l.adopting {
		return ErrHistoryAdopting
	}

	// A stone let go cannot be written upon. Better a lament than a decree that
	// lives in memory alone while believing itself carved.
	if l.released {
		return origin.NewLament(origin.LamentForbidden,
			fmt.Sprintf("the stone was released; decree %s comes too late to be carved", seal))
	}

	if _, exists := l.index[seal]; exists {
		return origin.NewLament(origin.LamentConflict,
			fmt.Sprintf("decree %s was already inscribed — what is written cannot be written again", seal))
	}

	return nil
}

// --- Durability ---

// Sync bids the stone hold fast what has been written — the journal is
// pressed to the disk, that no sudden darkness may undo it. A ledger held
// only in living memory has nothing to press, and is already at peace.
//
// The pressing is a state-changing durability boundary: a press that fails
// records the stone as ambiguous, so the whole act is held exclusively. Two
// callers cannot press at once, and the mark one failed press leaves is never
// written beside another's. No later press clears that mark — however soundly
// the stone takes the next pressing, only raising it again can say what it
// holds.
func (l *Ledger) Sync() error {
	l.seal.Lock()
	defer l.seal.Unlock()
	if l.adopting {
		return ErrHistoryAdopting
	}

	if l.journal == nil {
		return nil // memory alone holds nothing that needs pressing to stone
	}
	if err := l.journal.Sync(); err != nil {
		l.stoneAmbiguous = true
		return origin.NewLament(origin.LamentInternal,
			"the stone did not hold fast what was written; the chisel slipped in the pressing").Wrap(err)
	}
	return nil
}

// --- Recollection ---

// Recall retrieves a decree by its seal from the depths of memory.
//
// The stone answers a decree or a fault, never nothing: a caller that receives
// (nil, nil) has passed its own error check and will dereference a void.
func (l *Ledger) Recall(seal origin.Sigil) (*origin.Decree, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	idx, exists := l.index[seal]
	if !exists {
		return nil, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("no decree bearing seal %s dwells in this ledger — it was never spoken, or belongs to another age", seal))
	}
	echo, err := echoOfDecree(l.decrees[idx])
	if err != nil {
		return nil, origin.NewLament(origin.LamentInternal,
			fmt.Sprintf("the decree %s bears a value the echo cannot sever", seal)).Wrap(err)
	}
	return echo, nil
}

// RecallWill retrieves the will that begot a decree, if any begot it.
// A decree born of genesis bears no will; the void answers for its cause.
func (l *Ledger) RecallWill(seal origin.Sigil) (*origin.Will, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	will, exists := l.wills[seal]
	if !exists {
		return nil, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("no will begot the decree %s — it was spoken by the sovereign's own hand, or belongs to another age", seal))
	}
	return ownedLegacyWill(will, false)
}

// Ancestors traces the causal chain backward through time —
// each decree that gave rise to the next, receding toward first causes.
func (l *Ledger) Ancestors(seal origin.Sigil, depth int) ([]*origin.Decree, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	var lineage []*origin.Decree
	beheld := make(map[origin.Sigil]bool)
	horizon := []origin.Sigil{seal}

	for generation := 0; generation < depth && len(horizon) > 0; generation++ {
		var priors []origin.Sigil
		for _, sigil := range horizon {
			if beheld[sigil] {
				continue
			}
			beheld[sigil] = true

			idx, known := l.index[sigil]
			if !known {
				continue // lost to ages before this ledger's consecration
			}

			decree := l.decrees[idx]
			lineage = append(lineage, decree)
			priors = append(priors, decree.Ancestry...)
		}
		horizon = priors
	}

	return echoesOfDecrees(lineage)
}

// Descendants traces the causal chain forward through time —
// each decree that was born from the given one, rippling toward the present.
func (l *Ledger) Descendants(seal origin.Sigil, depth int) ([]*origin.Decree, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	var progeny []*origin.Decree
	beheld := make(map[origin.Sigil]bool)
	horizon := []origin.Sigil{seal}

	for generation := 0; generation < depth && len(horizon) > 0; generation++ {
		var heirs []origin.Sigil
		for _, sigil := range horizon {
			if beheld[sigil] {
				continue
			}
			beheld[sigil] = true

			idx, known := l.index[sigil]
			if !known {
				continue // a thread that leads beyond our knowing
			}

			progeny = append(progeny, l.decrees[idx])
			heirs = append(heirs, l.lineage[sigil]...)
		}
		horizon = heirs
	}

	return echoesOfDecrees(progeny)
}

// Span returns all decrees enacted within a passage of moments.
func (l *Ledger) Span(from, to origin.Moment) ([]*origin.Decree, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	var gathered []*origin.Decree
	for _, decree := range l.decrees {
		if decree.Moment >= from && decree.Moment <= to {
			gathered = append(gathered, decree)
		}
	}
	return echoesOfDecrees(gathered)
}

// DeedCountAndHead answers how many deeds the stone bears and, when one stands,
// the last of them — the two answers the ordered phase needs to name the next
// moment, taken under one read lock so that a caller can never see a count from
// before an append beside a head from after it. It is the same snapshot Deeds
// gives, narrowed to what the question needs.
func (l *Ledger) DeedCountAndHead() (int, AionDecree, bool) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	if len(l.deeds) == 0 {
		return 0, AionDecree{}, false
	}
	return len(l.deeds), echoOfAionDecree(l.deeds[len(l.deeds)-1]), true
}

// DeedsFrom answers the carved deeds from one place to the end of the stone,
// in the order inscribed, as echoes — the same values the corresponding suffix
// of Deeds answers, at a price set by the window's width rather than by the
// history's length.
//
// It stands beside Deeds and HeadDeed in standing: no verification gate of its
// own, the stone's own read lock for one snapshot, and the owned-echo guarantee
// that a caller may keep and mutate what it is handed without reaching the
// stone. A window that begins at or past the end answers nil, as the suffix of
// an empty slice would; a negative place is a caller's error and answers nil
// rather than a panic, because the cost of a wrong question must not be the
// whole run.
func (l *Ledger) DeedsFrom(from int) []AionDecree {
	l.seal.RLock()
	defer l.seal.RUnlock()

	return l.deedsFromLocked(from)
}

// deedsFromLocked renders the suffix window owned by one already-held read lock.
func (l *Ledger) deedsFromLocked(from int) []AionDecree {
	if from < 0 || from >= len(l.deeds) {
		return nil
	}
	echoes := make([]AionDecree, 0, len(l.deeds)-from)
	for _, deed := range l.deeds[from:] {
		echoes = append(echoes, echoOfAionDecree(deed))
	}
	return echoes
}

// Count returns the number of decrees the world remembers.
func (l *Ledger) Count() int {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return len(l.decrees)
}

// Recovered reports how many EOF-unclosed tails failed to parse and were set
// aside when the ledger was raised from stone. A newline-closed verse is never
// recovery: if it is defaced, recall refuses the stone.
func (l *Ledger) Recovered() int {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.recovered
}

// Discarded tells how many bytes were struck from the stone's end at the raising —
// the unclosed word of a scribe who did not live to close it. Silent loss is how
// a broken chronicle passes for a whole one; this is the reckoning.
func (l *Ledger) Discarded() int64 {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.discarded
}

// Release presses the stone one final time and then lets it go.
// A released ledger receives no more scripture, though all it holds may still be
// recalled from memory. To release twice is no sin; the second asking is silence.
// A ledger held only in living memory has no stone to release, and is already free.
func (l *Ledger) Release() error {
	l.seal.Lock()
	defer l.seal.Unlock()
	l.parked = nil
	return l.releaseLocked()
}

func (l *Ledger) releaseLocked() error {
	if l.adopting {
		return ErrHistoryAdopting
	}

	if l.journal == nil || l.released {
		return nil
	}
	l.released = true
	// A decoder may still be running without the seal. Waiters no
	// longer need its result and must not be stranded behind it.
	if l.loading != nil {
		close(l.loading)
		l.loading = nil
	}

	// Press before letting go: what was acknowledged must not be lost in parting.
	pressErr := l.journal.Sync()
	closeErr := l.journal.Close()
	l.journal = nil
	l.anchoredFile = nil
	l.intactFile = nil

	var result error
	if l.stoneAmbiguous {
		result = fmt.Errorf("%w: the stone parts with words unproven; raise it again from the journal", ErrStoneAmbiguous)
	}
	if pressErr != nil {
		// Retiring the journal must not restore authority after a failed press.
		l.stoneAmbiguous = true
		result = errors.Join(result, origin.NewLament(origin.LamentInternal,
			"the stone was let go before it held fast; some acknowledged word may be lost").Wrap(pressErr))
	}
	if closeErr != nil {
		result = errors.Join(result, origin.NewLament(origin.LamentInternal,
			"the stone would not be let go").Wrap(closeErr))
	}
	return result
}

// --- Echoes ---
//
// What the ledger holds, it holds forever. What it hands out is an echo:
// faithful in every part a reader may reach, and severed from the original
// in every part a reader may write.

// echoOfDecree renders a decree as a reader may hold it, harmlessly.
//
// Text validation belongs to journal admission, not the act of reading:
// an in-memory ledger can faithfully hold strings that JSON cannot.
func echoOfDecree(decree *origin.Decree) (*origin.Decree, error) {
	return ownedLegacyDecree(decree, false, true)
}

// ownedLegacyDecree severs every handle a caller retained to a legacy decree.
// Only memory-only admission normalizes raw objects to maps as before. On
// reads keep the forms selected at admission, but do not require JSON text.
func ownedLegacyDecree(decree *origin.Decree, checkText, keepJSONForm bool) (*origin.Decree, error) {
	if decree == nil {
		return nil, nil
	}

	owned := *decree
	owned.Subjects = append([]origin.Sigil(nil), decree.Subjects...)
	owned.Ancestry = append([]origin.Sigil(nil), decree.Ancestry...)

	if decree.Deltas != nil {
		owned.Deltas = make([]origin.Delta, len(decree.Deltas))
		copy(owned.Deltas, decree.Deltas)
		for index := range owned.Deltas {
			before, err := echoOfOpaque(decree.Deltas[index].Before, checkText, keepJSONForm)
			if err != nil {
				return nil, fmt.Errorf("delta %d before: %w", index+1, err)
			}
			after, err := echoOfOpaque(decree.Deltas[index].After, checkText, keepJSONForm)
			if err != nil {
				return nil, fmt.Errorf("delta %d after: %w", index+1, err)
			}
			owned.Deltas[index].Before = before
			owned.Deltas[index].After = after
		}
	}

	return &owned, nil
}

// echoOfOpaque renders a value of unknown type without retaining its graph.
func echoOfOpaque(value any, checkText, keepJSONForm bool) (any, error) {
	if value == nil {
		return nil, nil
	}

	state := opaqueCopyState{
		checkText:    checkText,
		keepJSONForm: keepJSONForm,
		copies:       make(map[opaqueReference]reflect.Value),
		active:       make(map[opaqueReference]bool),
	}
	copied, err := state.copy(reflect.ValueOf(value))
	if err != nil {
		return nil, err
	}

	// The canonical copy retains the established legacy representation where
	// possible. Cyclic graphs bypass it because the covenant deliberately has
	// no cyclic semantic form; the reflective copy remains a private value graph.
	// A canonical struct is a private ordered object. encoding/json would
	// write its entries as {}, losing every field. Use the already isolated
	// Go copy for these values: a reader must be able to copy them again
	// even when a decree lives entirely in memory.
	if !state.cyclic && !state.hasJSONForm {
		if canonical, err := spec.CanonicalValue(value); err == nil {
			return canonical, nil
		}
	}
	return copied.Interface(), nil
}

// ownedLegacyWill severs every handle a caller retained to a legacy will.
func ownedLegacyWill(will *origin.Will, checkText bool) (*origin.Will, error) {
	if will == nil {
		return nil, nil
	}

	owned := *will
	// WillFingerprint distinguishes the JSON spellings [] and null.
	owned.Targets = slices.Clone(will.Targets)

	if will.Substance != nil {
		owned.Substance = make(map[string]interface{}, len(will.Substance))
		for name, value := range will.Substance {
			if checkText && !utf8.ValidString(name) {
				return nil, errors.New("legacy substance key is not UTF-8")
			}
			copied, err := echoOfOpaque(value, checkText, true)
			if err != nil {
				return nil, fmt.Errorf("substance %q: %w", name, err)
			}
			owned.Substance[name] = copied
		}
	}

	return &owned, nil
}

// opaqueReference identifies one node of a caller-owned reference graph.
type opaqueReference struct {
	typeOf   reflect.Type
	pointer  uintptr
	length   int
	capacity int
}

// opaqueCopyState preserves internal aliases while severing the caller's graph.
type opaqueCopyState struct {
	copies       map[opaqueReference]reflect.Value
	active       map[opaqueReference]bool
	cyclic       bool
	hasJSONForm  bool
	checkText    bool
	keepJSONForm bool
}

// copy walks one unknown value without assuming a declared concrete type.
func (s *opaqueCopyState) copy(value reflect.Value) (reflect.Value, error) {
	if !value.IsValid() {
		return reflect.Value{}, nil
	}

	// Clear the interface itself before retaining a JSON form. The root
	// then canonicalizes to nil; concrete RawMessage fields need a nil slice.
	if value.CanInterface() && (value.Kind() == reflect.Interface || value.Kind() == reflect.Slice) {
		if raw, ok := value.Interface().(json.RawMessage); ok && len(raw) == 0 {
			return reflect.Zero(value.Type()), nil
		}
	}
	if s.keepJSONForm && value.CanInterface() {
		// CanonicalValue may flatten a raw object (including duplicate
		// names) or replace an enum by its underlying integer. Let the
		// actual JSON cross the same boundary as a declared structure.
		switch value.Interface().(type) {
		case json.Marshaler, []byte:
			s.hasJSONForm = true
		}
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		copied, err := s.copy(value.Elem())
		if err != nil {
			return reflect.Value{}, err
		}
		echo := reflect.New(value.Type()).Elem()
		echo.Set(copied)
		return echo, nil

	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		key := referenceOf(value)
		if copied, known := s.copies[key]; known {
			if s.active[key] {
				s.cyclic = true
			}
			return copied, nil
		}
		echo := reflect.New(value.Type().Elem())
		s.copies[key] = echo
		s.active[key] = true
		copied, err := s.copy(value.Elem())
		delete(s.active, key)
		if err != nil {
			return reflect.Value{}, err
		}
		echo.Elem().Set(copied)
		return echo, nil

	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		key := referenceOf(value)
		if copied, known := s.copies[key]; known {
			if s.active[key] {
				s.cyclic = true
			}
			return copied, nil
		}
		echo := reflect.MakeMapWithSize(value.Type(), value.Len())
		s.copies[key] = echo
		s.active[key] = true
		iterator := value.MapRange()
		for iterator.Next() {
			copiedKey, err := s.copy(iterator.Key())
			if err != nil {
				delete(s.active, key)
				return reflect.Value{}, err
			}
			copiedValue, err := s.copy(iterator.Value())
			if err != nil {
				delete(s.active, key)
				return reflect.Value{}, err
			}
			echo.SetMapIndex(copiedKey, copiedValue)
		}
		delete(s.active, key)
		return echo, nil

	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type()), nil
		}
		key := referenceOf(value)
		if copied, known := s.copies[key]; known {
			if s.active[key] {
				s.cyclic = true
			}
			return copied, nil
		}
		echo := reflect.MakeSlice(value.Type(), value.Len(), value.Cap())
		s.copies[key] = echo
		s.active[key] = true
		for index := 0; index < value.Len(); index++ {
			copied, err := s.copy(value.Index(index))
			if err != nil {
				delete(s.active, key)
				return reflect.Value{}, err
			}
			echo.Index(index).Set(copied)
		}
		delete(s.active, key)
		return echo, nil

	case reflect.Struct:
		s.hasJSONForm = true
		echo := reflect.New(value.Type()).Elem()
		echo.Set(value)
		for index := 0; index < value.NumField(); index++ {
			field := value.Type().Field(index)
			if field.PkgPath != "" {
				if typeHoldsReference(field.Type, make(map[reflect.Type]bool)) {
					return reflect.Value{}, fmt.Errorf("unexported field %s holds a reference", field.Name)
				}
				continue
			}
			copied, err := s.copy(value.Field(index))
			if err != nil {
				return reflect.Value{}, err
			}
			echo.Field(index).Set(copied)
		}
		return echo, nil

	case reflect.Array:
		echo := reflect.New(value.Type()).Elem()
		for index := 0; index < value.Len(); index++ {
			copied, err := s.copy(value.Index(index))
			if err != nil {
				return reflect.Value{}, err
			}
			echo.Index(index).Set(copied)
		}
		return echo, nil

	case reflect.String:
		if s.checkText && !utf8.ValidString(value.String()) {
			return reflect.Value{}, errors.New("legacy value or key is not UTF-8")
		}
		return value, nil
	case reflect.Func, reflect.Chan:
		return reflect.Value{}, fmt.Errorf("value of kind %s has no copyable state", value.Kind())
	case reflect.UnsafePointer:
		return reflect.Value{}, errors.New("unsafe pointer has no copyable state")
	default:
		return value, nil
	}
}

// referenceOf names an address-bearing node without exposing it to callers.
func referenceOf(value reflect.Value) opaqueReference {
	key := opaqueReference{typeOf: value.Type(), pointer: value.Pointer()}
	if value.Kind() == reflect.Slice {
		key.length = value.Len()
		key.capacity = value.Cap()
	}
	return key
}

// typeHoldsReference detects private fields a safe copier cannot replace.
func typeHoldsReference(value reflect.Type, visiting map[reflect.Type]bool) bool {
	if visiting[value] {
		return false
	}
	visiting[value] = true
	defer delete(visiting, value)

	switch value.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Interface,
		reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return true
	case reflect.Array:
		return typeHoldsReference(value.Elem(), visiting)
	case reflect.Struct:
		for index := 0; index < value.NumField(); index++ {
			if typeHoldsReference(value.Field(index).Type, visiting) {
				return true
			}
		}
	}
	return false
}

// echoesOfDecrees renders many decrees as readers may hold them. A void among
// them is refused with the decree that caused it, not passed along: a caller
// reading a lineage in bulk cannot tell which generation the stone could not
// echo, and would dereference the gap without knowing it was one.
func echoesOfDecrees(decrees []*origin.Decree) ([]*origin.Decree, error) {
	if decrees == nil {
		return nil, nil
	}
	echoes := make([]*origin.Decree, len(decrees))
	for index, decree := range decrees {
		echo, err := echoOfDecree(decree)
		if err != nil {
			return nil, fmt.Errorf("chronos: the decree %s bears a value the echo cannot sever: %w",
				decree.Seal, err)
		}
		echoes[index] = echo
	}
	return echoes, nil
}

// --- The Registry of Forms ---

// A component passing through script forgets its nature;
// only an ordained form can call that nature back.
var (
	formsSeal sync.RWMutex
	forms     = make(map[string]func(json.RawMessage) (any, error))
)

// RegisterComponentType ordains the form by which a component regains its nature.
// Chronos knows no concrete type of any world; each world declares its own here.
// Register before opening journals. The decoder must be deterministic and
// safe for concurrent use: persistent writes also restore the proposed verse,
// outside the ledger lock. A different decoder on reopen is a schema change.
func RegisterComponentType(name string, decode func(json.RawMessage) (any, error)) {
	formsSeal.Lock()
	defer formsSeal.Unlock()
	forms[name] = decode
}

// seekForm reveals the form ordained for a component, if ever one was declared.
func seekForm(name string) (func(json.RawMessage) (any, error), bool) {
	formsSeal.RLock()
	defer formsSeal.RUnlock()
	decode, isOrdained := forms[name]
	return decode, isOrdained
}

// --- Replay ---

// A verse begins in a modest hand, yet may grow to fill the stone.
const (
	VERSE_BUFFER_BYTES = 64 << 10
	VERSE_LIMIT_BYTES  = 4 << 20
)

// admitVerseMeasure refuses a verse longer than the measure the reader admits.
//
// The raise reads a verse only while its trimmed scripture fits within
// VERSE_LIMIT_BYTES. A closed record past that measure is defacement and falls
// the whole raising; only an unclosed overlong tail at EOF is set aside as
// recovery. Both doors therefore hold the complete encoded record to the
// reader's own measure before a byte reaches the stone: what was acknowledged
// must be raiseable again. The measure is the record alone — the closing
// newline is the seam, not a word — counted as the bytes will lie there.
// Nothing is formatted until a verse has already been refused.
func admitVerseMeasure(scripture []byte, kind, name string) error {
	if len(scripture) <= VERSE_LIMIT_BYTES {
		return nil
	}
	return origin.NewLament(origin.LamentInvalid,
		fmt.Sprintf("the %s %s would be a verse of %d bytes, beyond the lawful measure of %d that the stone can raise again",
			kind, name, len(scripture), VERSE_LIMIT_BYTES))
}

// RecallFromJournal raises a ledger from stone, that history may be walked again.
// The record is read as it was written — in order, and admitting no repetition.
// Only an EOF-unclosed tail may be set aside; the count of that loss may be
// learned from Recovered. A closed malformed verse or a seal spoken twice is a
// breach of the append-only law, and no history may survive that defacement.
//
// Raise is storage. The nil referee is load-bearing: restore must not bind
// live attestation. Passing a referee here, together with boundDeedChecks on
// restoreDeed, would re-impose the live standard at raise. Tests watch
// restoredUnderReferee so that change goes red.
func RecallFromJournal(path string) (*Ledger, error) {
	return recallJournal(path, true, 0)
}

// RecallAionJournal reads a journal as storage and then binds the host's
// referee for later inscriptions. Restoration does not attest addresses or
// rebuild an admitted-body set; a well-formed verse is carried into memory
// even when a live carve would have refused it. Verification replay is what
// judges whether the journal is this aion. The referee is the host's own
// authority; the journal does not choose one. Storage-only reading, which
// claims no aion and will not carve, uses RecallFromJournal.
func RecallAionJournal(path string, referee AionReferee) (*Ledger, error) {
	return recallAionJournal(path, referee, true, 0)
}

func recallAionJournal(path string, referee AionReferee, repair bool, maxBytes int64) (*Ledger, error) {
	if referee == nil {
		return nil, origin.NewLament(origin.LamentInvalid,
			"chronos: an aion journal must be raised under a referee; storage-only reading uses RecallFromJournal")
	}
	ledger, err := recallJournal(path, repair, maxBytes)
	if err != nil {
		return nil, err
	}
	return bindPersistentReferee(ledger, referee)
}

func recallJournal(path string, repair bool, maxBytes int64) (_ *Ledger, err error) {
	stone, _, err := acquireJournal(path, false, true)
	if err != nil {
		return nil, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("the stone at %s yields no record; what it held is beyond recall", path)).Wrap(err)
	}
	retained := false
	defer func() {
		if !retained {
			err = closeJournalFailure(stone, err)
		}
	}()
	// Restore as storage. A referee for future inscriptions only binds after
	// the bytes have been restored.
	ledger, err := recallOwnedJournal(path, stone, nil, repair, maxBytes)
	if err != nil {
		return nil, err
	}
	ledger.journal = stone
	if !repair && maxBytes == 0 {
		// Only RecallIntactAionJournal uses this mode. Bounded recalls may
		// own a writer solely to inspect an exact private copy.
		ledger.intactFile = stone
	}
	retained = true
	return ledger, nil
}

// Classification is shared with non-mutating inspection. All file operations
// use the object already owned by the caller; no pathname is reopened here.
func recallOwnedJournal(path string, stone *ownedJournal, referee AionReferee, repair bool, maxBytes int64) (*Ledger, error) {
	return readOwnedJournal(path, stone, referee, journalReadOptions{repair: repair, maxBytes: maxBytes})
}

type journalReadOptions struct {
	repair   bool
	maxBytes int64
	indexed  bool
	evidence *JournalEvidence
}

func readOwnedJournal(path string, stone *ownedJournal, referee AionReferee, options journalReadOptions) (*Ledger, error) {
	if options.evidence != nil && options.repair {
		return nil, errors.New("chronos: journal evidence requires a read-only inspection")
	}
	initial, err := stone.Stat()
	if err != nil {
		return nil, err
	}
	if options.maxBytes > 0 && initial.Size() > options.maxBytes {
		return nil, fmt.Errorf("%w: %s measures %d bytes, limit %d", ErrJournalReadLimit, path, initial.Size(), options.maxBytes)
	}
	if _, err := stone.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	var source io.Reader = stone
	if options.maxBytes > 0 {
		// The owned Stat already admitted this extent. Keep the parser
		// within it even if the file grows. mendTornTail checks the final
		// stat and rejects a changed extent before accepting the recall.
		source = io.LimitReader(stone, initial.Size())
	}
	var digest hash.Hash
	if options.evidence != nil {
		digest = sha256.New()
		source = io.TeeReader(source, digest)
	}

	decoded, err := decodeJournal(path, source, referee, options.indexed)
	if err != nil {
		return nil, err
	}

	// An unclosed word must be struck away before the next is written, or the two
	// become one line and neither can ever be read again. Only the fragment past
	// the final seam is struck; every verse the scribe closed is inviolate, lawful
	// or not.
	discarded, err := mendTornTail(stone, initial, decoded.consumed, decoded.wholesome, options.repair)
	if err != nil {
		return nil, err
	}
	decoded.ledger.discarded = discarded
	if options.evidence != nil {
		*options.evidence = JournalEvidence{
			Bytes:  decoded.consumed,
			SHA256: spec.Hash(fmt.Sprintf("sha256:%x", digest.Sum(nil))),
		}
	}

	return decoded.ledger, nil
}

type journalRead struct {
	ledger    *Ledger
	consumed  int64
	wholesome int64
}

// decodeJournal reads the verses without owning or repairing the source.
func decodeJournal(label string, source io.Reader, referee AionReferee, indexed bool) (journalRead, error) {
	ledger := NewLedger()
	if indexed {
		ledger.prefix = newPrefixIndex()
	}
	// Bytes from disk are not a world's history until a verification replay
	// sets the runtime fact. NewLedger starts verified because it is born
	// empty in this process; a raise must strip that entitlement.
	ledger.verified = false
	ledger.liveHistory = false
	ledger.restoredUnderReferee = referee != nil
	if referee != nil {
		// The host names the aion. The journal does not; a lying referee is
		// a lying host, and that is outside the stone's threat model.
		ledger.referee = referee
		ledger.aionHash = referee.ContentHash()
	}
	reading := bufio.NewReaderSize(source, VERSE_BUFFER_BYTES)

	// The last newline is the high-water mark of wholeness. Everything before it
	// was finished by a hand that lived to finish it; anything after it is the
	// unclosed word of a hand that did not.
	var wholesome, consumed int64

	for verse := 1; ; verse++ {
		line, readErr := reading.ReadString('\n')
		consumed += int64(len(line))
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return journalRead{}, origin.NewLament(origin.LamentInternal,
				fmt.Sprintf("the reading of %s broke off mid-verse", label)).Wrap(readErr)
		}
		ended := errors.Is(readErr, io.EOF)

		// A verse is whole only if the scribe closed it. Whether its content
		// proves lawful is a later question; the seam is what matters here.
		closed := strings.HasSuffix(line, "\n")
		if closed {
			wholesome += int64(len(line))
		}

		scripture := bytes.TrimSpace([]byte(line))
		if len(scripture) == 0 {
			if ended {
				break
			}
			return journalRead{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s is blank but closed", verse, label))
		}
		if len(scripture) > VERSE_LIMIT_BYTES {
			if ended && !closed {
				ledger.recovered++
				break
			}
			return journalRead{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s exceeds the lawful measure", verse, label))
		}

		record, _, err := readJournalRecord(scripture)
		if err != nil {
			if ended && !closed {
				// Only the unclosed word at EOF can be known as an interrupted
				// inscription rather than a completed defacement.
				ledger.recovered++
				break
			}
			return journalRead{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s is defaced beyond reading", verse, label)).Wrap(err)
		}
		if ended && !closed {
			return journalRead{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s bears lawful words but no closing seam", verse, label))
		}

		// The append-only law binds the reader as it bound the writer.
		//
		// An aion-mode verse is restored rather than re-inscribed. Inscription
		// assigns a place and refuses a caller that arrives already bearing one;
		// a verse read back from the stone bears the place it was given, and
		// that place is the one thing about it a reader must not change.
		if record.Aion != nil {
			if err := ledger.restoreDeed(*record.Aion, verse, label); err != nil {
				return journalRead{}, err
			}
			if indexed {
				ledger.prefix.add([]byte(line))
			}
			if ended {
				break
			}
			continue
		}
		if indexed {
			return journalRead{}, errors.New("chronos: anchored aion journal contains a legacy verse")
		}

		if err := ledger.inscribeWithWill(record.Will, record.Decree, true); err != nil {
			return journalRead{}, origin.NewLament(origin.LamentConflict,
				fmt.Sprintf("verse %d of %s may not enter the ledger", verse, label)).Wrap(err)
		}

		if ended {
			break
		}
	}

	return journalRead{ledger: ledger, consumed: consumed, wholesome: wholesome}, nil
}

// mendTornTail strikes away the unclosed word at the end of the stone, and
// answers with the count of bytes struck. A stone that ends in a closed verse
// is already whole, and is left untouched.
func mendTornTail(stone *ownedJournal, initial os.FileInfo, consumed, wholesome int64, repair bool) (int64, error) {
	shape, err := stone.Stat()
	if err != nil {
		return 0, err
	}
	if shape.Size() != initial.Size() || consumed != initial.Size() || !shape.ModTime().Equal(initial.ModTime()) {
		return 0, fmt.Errorf("%w: %s (before=%d read=%d after=%d)",
			ErrJournalChanged, stone.Name(), initial.Size(), consumed, shape.Size())
	}
	torn := consumed - wholesome
	if torn == 0 {
		return 0, nil
	}
	if !repair {
		return 0, fmt.Errorf("%w: %s (%d bytes)", ErrJournalNeedsRepair, stone.Name(), torn)
	}
	if err := stone.Truncate(wholesome); err != nil {
		return 0, origin.NewLament(origin.LamentInternal,
			fmt.Sprintf("the stone at %s bears a broken word that cannot be struck away; "+
				"it must be made whole before more is written", stone.Name())).Wrap(err)
	}
	return torn, nil
}

type recordFields = map[string]json.RawMessage

// A map alone silently loses duplicate keys. Check before dispatching either
// to the ordinary reader or to the explicit historical importer.
func journalFields(scripture []byte) (recordFields, error) {
	if err := refuseDuplicateJSONKeys(scripture); err != nil {
		if !errors.Is(err, errDuplicateJournalKey) {
			return nil, origin.NewLament(origin.LamentInvalid,
				"the script is malformed; no decree may be drawn from it").Wrap(err)
		}
		return nil, origin.NewLament(origin.LamentInvalid,
			"the script bears a duplicate key").Wrap(err)
	}

	var fields recordFields
	if err := json.Unmarshal(scripture, &fields); err != nil {
		return nil, origin.NewLament(origin.LamentInvalid,
			"the script is malformed; no decree may be drawn from it").Wrap(err)
	}
	return fields, nil
}

// summonRecord calls a single verse back out of the script that holds it —
// the will that asked (if any) and the decree that answered, bound as one.
// A verse written in the older, plainer tongue holds the decree alone.
func summonRecord(scripture []byte) (*origin.Decree, *origin.Will, *AionDecree, error) {
	fields, err := journalFields(scripture)
	if err != nil {
		return nil, nil, nil, err
	}

	// The first generation wrote the decree itself. Later generations bear a
	// versioned envelope, whose exact fields are part of the stone's covenant.
	if _, enveloped := fields["v"]; !enveloped {
		return restoreLegacyDecree(scripture, nil, "the olden script")
	}

	var verse struct {
		Version int             `json:"v"`
		Will    *origin.Will    `json:"will"`
		Decree  json.RawMessage `json:"decree"`
		Aion    json.RawMessage `json:"aion"`
	}
	if err := decodeJournalJSON(scripture, &verse); err != nil {
		return nil, nil, nil, origin.NewLament(origin.LamentInvalid,
			"the script is malformed; no decree may be drawn from it").Wrap(err)
	}

	// The aion-mode verse is recognised by its version and by nothing else. A
	// reader that sniffed for the presence of fields would mistake a legacy
	// verse bearing an empty aion for an aion-mode verse bearing nothing.
	if verse.Version == aionLedgerVersion {
		deed := &AionDecree{}
		if err := decodeJournalJSON(verse.Aion, deed); err != nil {
			return nil, nil, nil, origin.NewLament(origin.LamentInvalid,
				"the script bears an aion-mode verse that cannot be read").Wrap(err)
		}
		return nil, nil, deed, nil
	}
	if verse.Version != 1 && verse.Version != historicalLedgerVersion && verse.Version != ledgerVersion {
		return nil, nil, nil, origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the script claims unknown ledger version %d", verse.Version))
	}
	if verse.Will != nil {
		restoreLegacyNumbers(verse.Will.Substance)
	}

	raw := verse.Decree
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil, nil, origin.NewLament(origin.LamentInvalid,
			"the script bears no decree")
	}
	return restoreLegacyDecree(raw, verse.Will, "the script")
}

// Bare, v1, v2 and v4 carry the same decree. Keep the original component bytes
// for registered forms, and preserve the same large integers on both paths.
func restoreLegacyDecree(raw []byte, will *origin.Will, label string) (*origin.Decree, *origin.Will, *AionDecree, error) {
	decree := &origin.Decree{}
	if err := decodeJournalJSON(raw, decree); err != nil {
		return nil, nil, nil, origin.NewLament(origin.LamentInvalid,
			label+" is malformed; no decree may be drawn from it").Wrap(err)
	}

	// A seal is the only proof of lawful inscription.
	if decree.Seal == "" {
		return nil, nil, nil, origin.NewLament(origin.LamentInvalid,
			"a decree without a seal was never lawfully inscribed")
	}

	if err := restoreForms(raw, decree.Deltas); err != nil {
		return nil, nil, nil, err
	}
	return decree, will, nil, nil
}

var errDuplicateJournalKey = errors.New("duplicate journal key")

// Keep numerals exact until the record type is known. Both legacy petitions
// and unregistered deltas contain interface values, as do aion percepts.
func decodeJournalJSON(scripture []byte, vessel any) error {
	decoder := json.NewDecoder(bytes.NewReader(scripture))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(vessel); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("the script bears more than one JSON value")
		}
		return err
	}
	return nil
}

// A legacy float can look like an integer on disk (even 1e20). Preserve
// the old type if its JSON round trip is exact, and always for fractions
// and exponents. Otherwise the integer spelling is the only lossless witness.
func restoreLegacyNumbers(value any) any {
	switch v := value.(type) {
	case json.Number:
		text := v.String()
		f, err := v.Float64()
		if err != nil {
			// An overflow cannot re-encode. The full reader diagnoses it
			// during its token walk, as it did before exact integer support.
			return f
		}
		if strings.ContainsAny(text, ".eE") || (f > -(1<<53) && f < 1<<53) {
			return f
		}
		if encoded, err := json.Marshal(f); err == nil && string(encoded) == text {
			return f
		}
		if n, err := v.Int64(); err == nil {
			return n
		}
		if u, err := strconv.ParseUint(text, 10, 64); err == nil {
			return u
		}
	case []any:
		for i, item := range v {
			v[i] = restoreLegacyNumbers(item)
		}
	case map[string]any:
		for key, item := range v {
			v[key] = restoreLegacyNumbers(item)
		}
	}
	return value
}

// refuseDuplicateJSONKeys walks every object, including opaque delta values.
func refuseDuplicateJSONKeys(scripture []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(scripture))
	if err := scanJournalValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("the script bears more than one JSON value")
		}
		return err
	}
	return nil
}

// scanJournalValue consumes one JSON value while remembering each object's keys.
func scanJournalValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, structured := token.(json.Delim)
	if !structured {
		return nil
	}

	switch delimiter {
	case '{':
		seen := make(map[string]bool)
		for decoder.More() {
			nameToken, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := nameToken.(string)
			if !ok {
				return errors.New("an object key is not a string")
			}
			if seen[name] {
				return fmt.Errorf("%w %q", errDuplicateJournalKey, name)
			}
			seen[name] = true
			if err := scanJournalValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim('}') {
			return errors.New("an object bears no closing brace")
		}
	case '[':
		for decoder.More() {
			if err := scanJournalValue(decoder); err != nil {
				return err
			}
		}
		closing, err := decoder.Token()
		if err != nil {
			return err
		}
		if closing != json.Delim(']') {
			return errors.New("an array bears no closing bracket")
		}
	default:
		return fmt.Errorf("unexpected delimiter %q", delimiter)
	}
	return nil
}

// Every scar reclaims the nature it bore before its passage through script.
// The raw decree is read that the ordained forms may be drawn from the unmarred
// scripture, not from the already-shapeless values.
func restoreForms(rawDecree json.RawMessage, deltas []origin.Delta) error {
	if len(deltas) == 0 {
		return nil
	}

	var shapeless struct {
		Deltas []struct {
			Before json.RawMessage
			After  json.RawMessage
		}
	}
	if err := json.Unmarshal(rawDecree, &shapeless); err != nil {
		return origin.NewLament(origin.LamentInvalid,
			"the scars of this decree are illegible").Wrap(err)
	}

	for i := range deltas {
		component := deltas[i].Component
		decode, isOrdained := seekForm(component)
		if !isOrdained {
			deltas[i].Before = restoreLegacyNumbers(deltas[i].Before)
			deltas[i].After = restoreLegacyNumbers(deltas[i].After)
			continue // no form was declared; the shapeless map stands as sole witness
		}

		before, err := restoreValue(decode, shapeless.Deltas[i].Before, component)
		if err != nil {
			return err
		}
		after, err := restoreValue(decode, shapeless.Deltas[i].After, component)
		if err != nil {
			return err
		}
		deltas[i].Before = before
		deltas[i].After = after
	}

	return nil
}

// The void needs no restoration; nothing is already its own true form.
func restoreValue(decode func(json.RawMessage) (any, error), raw json.RawMessage, component string) (any, error) {
	if isVoid(raw) {
		return nil, nil
	}

	value, err := decode(raw)
	if err != nil {
		return nil, origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the component %q refuses the form ordained for it", component)).Wrap(err)
	}
	return value, nil
}

// isVoid declares the absence of all substance.
func isVoid(raw json.RawMessage) bool {
	substance := bytes.TrimSpace(raw)
	return len(substance) == 0 || bytes.Equal(substance, []byte("null"))
}
