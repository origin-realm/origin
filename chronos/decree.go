package chronos

// This file carries the aion-mode verse: the third tongue the stone speaks.
//
// The legacy verse binds a will to a decree and says nothing of which aion the
// deed befell, which run it belonged to, which scripture governed it, or what
// entropy it consumed. Those silences are tolerable in a single world with one
// history; they are not tolerable in a runtime that must prove a replay. A
// verse that cannot name its governing scripture cannot be compared against
// another runtime's verse, and a verse that cannot name its entropy cannot be
// re-executed at all.
//
// So the stone learns a third tongue rather than forgetting its first two. The
// older verses remain readable exactly as they were written — a ledger carved
// before this file existed loses nothing and is migrated by nobody. What is
// added is a shape that says more, chosen when a caller has more to say.
//
// The event's own shape is not invented here. proto/spec already declares it,
// down to which silences are refused, and a second declaration of one event
// would be two definitions of one truth: the ledger would eventually accept an
// event the covenant refuses, or refuse one it accepts. So this file holds what
// the *stone* owns — the position it assigns, the entropy it witnessed, the
// checkpoint it sealed — and carries the covenant's event unchanged inside it.
//
// The version is the only dispatch. A reader looks at the number, not at which
// fields happen to be present, because absent fields are ambiguous and a
// version is not.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/proto/spec"
)

// aionLedgerVersion is the verse of the stone that names governing scripture,
// run, position, origin, visibility, payload, entropy, and checkpoint.
const aionLedgerVersion = 3

// marshalAionRecord is the single writer encoding, before the final LF.
func marshalAionRecord(deed *AionDecree) ([]byte, error) {
	return json.Marshal(ledgerRecord{Version: aionLedgerVersion, Aion: deed})
}

// CheckAionJournalEncoding compares a complete native journal against the
// exact bytes the current writer would emit for the supplied history. Use
// the independently recomputed deeds of a verified replay, not a decoded
// copy of the input. This checks representation only: it neither replays
// nor authenticates the caller's history. Legacy readers are unchanged.
func CheckAionJournalEncoding(raw []byte, replayed []AionDecree) error {
	if len(replayed) == 0 {
		return errors.New("chronos: expected a nonempty native history")
	}
	for i := range replayed {
		encoded, err := marshalAionRecord(&replayed[i])
		if err != nil {
			return err
		}
		if len(raw) <= len(encoded) || raw[len(encoded)] != '\n' || !bytes.HasPrefix(raw, encoded) {
			return fmt.Errorf("chronos: record %d differs from the native writer encoding", i+1)
		}
		raw = raw[len(encoded)+1:]
	}
	if len(raw) != 0 {
		return errors.New("chronos: extra bytes after native history")
	}
	return nil
}

// AionDecree is one inscribed event of an aion-mode world, as the stone holds it.
//
// It is held canonically: every value the caller handed over was copied at the
// threshold, so an inscribed deed cannot be edited afterwards by whoever
// inscribed it.
type AionDecree struct {
	// Event is the deed as the covenant declares it — identity, run, governing
	// content hash, causal parents, world time, subjects, type, origin,
	// visibility, and sealed payload.
	//
	// Its ledger position is the stone's to fill: the first verse is one, no two
	// verses share a place, and a caller that arrives already bearing a place is
	// refused rather than corrected, because it believed something about the
	// world's order that is not its to believe. A caller that could choose its
	// own place could place itself before its own cause.
	Event spec.Decree `json:"event"`

	// Cause names the will, driver ticket, or boundary admission that begot
	// this deed. Where the causal parents say which deeds this one descends
	// from, this says on whose authority it was done; "ask why" needs both, and
	// conflating them would let a law inherit a resident's authority.
	Cause spec.EventID `json:"cause,omitempty"`

	// Wrote names every fact this deed wrote, by canonical address. It is what
	// makes "why is this fact so?" answerable at all: the asking begins by
	// finding the last deed that wrote the fact at or before a place, and a
	// stone whose deeds did not say what they wrote could only be searched by
	// guessing.
	//
	// Read names every fact this deed read. The kernel records it as the law
	// reads, and unions it into the causal parents of the effect; it is kept
	// here as well as there because the parents say which deeds were depended
	// upon while this says which facts were, and a fact read from a deed that
	// wrote several is not the same evidence as the deed itself.
	Wrote []string `json:"wrote,omitempty"`
	Read  []string `json:"read,omitempty"`

	// Entropy names the entropy.drawn audit event this deed consumed, when it
	// drew. The audit event carries the complete lot and names this deed back;
	// a replay compares the audit before it compares anything else, because a
	// divergence in entropy explains every later divergence, and reporting a
	// state mismatch while the entropy already differed would name the wrong
	// culprit.
	Entropy *spec.EventID `json:"entropy,omitempty"`

	// Percepts is what each subject was shown after this deed, by subject. A
	// verification replay compares it, because perception is the surface a
	// resident actually inhabits: two runtimes that agree about every fact and
	// disagree about what a resident was shown have not reproduced the world the
	// resident lived in, and it is that world the ledger claims to record.
	Percepts map[string]any `json:"percepts,omitempty"`

	// Checkpoint is the seal of the authoritative state as it stood after this
	// deed, when this deed was a checkpoint. It is empty otherwise.
	Checkpoint *spec.StateCheckpoint `json:"checkpoint,omitempty"`
}

// Errors the aion-mode verse raises.
var (
	// ErrPositionNotOurs refuses a caller-chosen position. The stone assigns
	// places; a caller that chose its own could place itself before its cause.
	ErrPositionNotOurs = errors.New("chronos: a deed may not choose its own position")

	// ErrCheckpointUnsealed refuses a checkpoint claim bearing no state seal.
	// An unsealed checkpoint is worse than no checkpoint: a replay would find
	// nothing to compare and would report agreement.
	ErrCheckpointUnsealed = errors.New("chronos: the checkpoint bears no state seal")
)

// sanctify refuses a deed the stone must not carve. The event's own silences are
// refused by the covenant that declared it; what is checked here is what the
// stone alone knows.
func (d AionDecree) sanctify() error {
	if err := d.Event.Sanctify(); err != nil {
		return fmt.Errorf("chronos: %w", err)
	}
	if d.Event.LedgerPosition != 0 {
		return fmt.Errorf("%w: %s", ErrPositionNotOurs, d.Event.EventID)
	}
	if d.Entropy != nil && *d.Entropy == "" {
		return fmt.Errorf("chronos: %s: the entropy reference is empty", d.Event.EventID)
	}
	// A percept that cannot be rendered canonically cannot be sealed, compared,
	// or replayed. It is refused here, while the caller is present to be told,
	// rather than dropped quietly at the copy — a silently missing percept would
	// make a replay pass by comparing nothing.
	//
	// A stone raised from the journal arrives with its numerals already judged
	// by the canonical number handling: the integer a scribe wrote is restored
	// as that integer, and a numeral that is not one was refused at the
	// raising. The seal here never sees a float the journal half-remembered.
	if d.Percepts != nil {
		if _, err := spec.CanonicalValue(d.Percepts); err != nil {
			return fmt.Errorf("chronos: %s: the percepts cannot be sealed: %w",
				d.Event.EventID, err)
		}
	}

	// A written or read address must be the canonical one. Were two spellings of
	// one address admitted, a fact could be written under one and sought under
	// the other, and the asking would answer "nothing wrote this" about a fact
	// the world holds.
	for _, written := range d.Wrote {
		if canonical, err := spec.CanonicalAddress(written); err != nil || canonical != written {
			return fmt.Errorf("chronos: %s: the written address %q is not canonical",
				d.Event.EventID, written)
		}
	}
	for _, read := range d.Read {
		if canonical, err := canonicalReadAddress(read); err != nil || canonical != read {
			return fmt.Errorf("chronos: %s: the read address %q is not canonical",
				d.Event.EventID, read)
		}
	}

	if d.Checkpoint != nil {
		if d.Checkpoint.StateHash == "" {
			return fmt.Errorf("%w: %s", ErrCheckpointUnsealed, d.Event.EventID)
		}
		if d.Checkpoint.EventID != d.Event.EventID {
			return fmt.Errorf("chronos: %s: the checkpoint names the deed %s",
				d.Event.EventID, d.Checkpoint.EventID)
		}
		// A checkpoint stands at the moment its deed stood. Were the two allowed
		// to differ, a replay comparing state seals would compare two worlds that
		// agree about every fact while disagreeing about when — and world time is
		// authoritative state, so that is a divergence wearing agreement's face.
		// It is refused at inscription because a replay cannot tell which of the
		// two moments was meant.
		if d.Checkpoint.WorldTime != d.Event.WorldTime {
			return fmt.Errorf("chronos: %s: the checkpoint stands at moment %d where the deed stands at %d",
				d.Event.EventID, d.Checkpoint.WorldTime, d.Event.WorldTime)
		}
	}
	return nil
}

func canonicalReadAddress(path string) (string, error) {
	if path == "world.time" || path == spec.SubjectSelfIDPath || path == spec.SubjectIncarnationIDPath {
		return path, nil
	}
	return spec.CanonicalAddress(path)
}

// InscribeDeed commits one aion-mode event to eternity and answers with the
// place it was given.
//
// The order of inscription is the order of authority. A deed's position is
// assigned here, under the same seal that appends it, so that two deeds cannot
// be given one place and no deed can be placed before the cause it names. A
// caller that arrives with a position already filled in is refused rather than
// corrected: it believed something about the world's order that is not its to
// believe.
func (l *Ledger) InscribeDeed(deed AionDecree) (spec.LedgerPosition, error) {
	receipt, err := l.InscribeDeedWithReceipt(deed)
	if err != nil {
		return 0, err
	}
	return receipt.LedgerPosition, nil
}

// InscribeDeedWithReceipt commits one deed and returns the stone's sealed
// description of what it actually carved.
func (l *Ledger) InscribeDeedWithReceipt(deed AionDecree) (spec.InscriptionReceipt, error) {
	return l.inscribeDeedWithReceipt(deed, nil, false, nil, nil)
}

// InscribeLiveDeedWithReceipt requires authority to extend verified history.
// A raised ledger whose prefix was only verified must first be adopted.
func (l *Ledger) InscribeLiveDeedWithReceipt(deed AionDecree) (spec.InscriptionReceipt, error) {
	return l.inscribeDeedWithReceipt(deed, nil, true, nil, nil)
}

// InscribeLiveDeedAtRevision extends live history only at the captured
// first-light revision.
func (l *Ledger) InscribeLiveDeedAtRevision(deed AionDecree, expected FirstLightRevision) (spec.InscriptionReceipt, error) {
	return l.inscribeDeedWithReceipt(deed, nil, true, &expected, nil)
}

// InscribeDeedWithReceiptConsidering commits one deed under an overlay
// referee that is the sole attestation authority for this call. The
// overlay is not intersected with the mounted referee: a host that must
// admit one address the mounted surface refuses passes a superset, and
// intersecting would refuse the deed this method exists to carve.
// Address attestation is keyed on the overlay's identity, consulted once
// and held for the whole call, so a referee that answers a different
// hash on a second look cannot name one scripture in the deed and
// another in the agreement check. That held identity must still agree
// with the aion the stone is bound to; Considering does not remount
// scripture. The caller is trusted to widen address attestation for
// this one deed. It is not trusted to bind a foreign aion, and the
// overlay is not stored — the next call is bound again by the mounted
// referee. A storage-only stone has nothing to replace and no scripture
// to bind against, so considering there is refused. That refusal reads the
// mounted referee under the stone's seal, inside the same snapshot the
// admission takes, and the referee-revision guard below refuses a mount that
// straddles the admission — so no mount can slip between the check and the
// carve.
func (l *Ledger) InscribeDeedWithReceiptConsidering(deed AionDecree, overlay AionReferee) (spec.InscriptionReceipt, error) {
	if overlay == nil {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
			"chronos: an overlay referee is required")
	}
	return l.inscribeDeedWithReceipt(deed, overlay, false, nil, nil)
}

func (l *Ledger) inscribeDeedWithReceipt(
	deed AionDecree, overlay AionReferee, requireLiveHistory bool, expected *FirstLightRevision, recovery *tailRecovery,
) (spec.InscriptionReceipt, error) {
	// Referee checks can enter state, so never hold the ledger lock across
	// them. Refuse a check that straddled runtime adoption or another remount.
	l.seal.RLock()
	referee, aionHash, refereeRevision := l.referee, l.aionHash, l.refereeRevision
	adopting := l.adopting
	l.seal.RUnlock()
	// An overlay has nothing to agree with on a stone whose mounted referee is
	// absent: the carve would name a scripture this stone is not bound to. The
	// question is answered from the sealed snapshot above, never from a bare
	// read of the field, and a mount that lands after this point is refused by
	// the revision guard below rather than skipped.
	if overlay != nil && referee == nil {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
			"chronos: considering requires a mounted referee")
	}
	if adopting && recovery == nil {
		return spec.InscriptionReceipt{}, ErrHistoryAdopting
	}
	if err := deed.sanctify(); err != nil {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the deed %s bears what sanctify refuses", deed.Event.EventID)).Wrap(err)
	}
	var overlayHash spec.Hash
	if overlay != nil {
		overlayHash = overlay.ContentHash()
		if err := boundDeedChecksAgainst(deed, overlay, overlayHash); err != nil {
			return spec.InscriptionReceipt{}, err
		}
	} else if err := boundDeedChecksAgainst(deed, referee, aionHash); err != nil {
		return spec.InscriptionReceipt{}, err
	}

	l.seal.Lock()
	defer l.seal.Unlock()
	if err := l.loadBeforeAppendLocked(); err != nil {
		return spec.InscriptionReceipt{}, err
	}
	if l.adopting && recovery == nil {
		return spec.InscriptionReceipt{}, ErrHistoryAdopting
	}
	if recovery != nil {
		if err := l.matchSnapshotLocked(recovery.proof.revision); err != nil {
			return spec.InscriptionReceipt{}, err
		}
	}
	if refereeRevision != l.refereeRevision {
		return spec.InscriptionReceipt{}, fmt.Errorf("chronos: the inscription referee changed during admission")
	}

	if overlay != nil && l.referee != nil && overlayHash != l.aionHash {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the overlay names scripture %s where the aion bears %s",
				overlayHash, l.aionHash))
	}

	if l.released {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInternal,
			"the stone has been released; no further deed may be carved upon it")
	}
	if l.stoneAmbiguous {
		return spec.InscriptionReceipt{}, ErrStoneAmbiguous
	}
	if _, carved := l.deedIndex[deed.Event.EventID]; carved {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentConflict,
			fmt.Sprintf("the deed %s is already carved; history does not repeat itself",
				deed.Event.EventID))
	}
	if deed.Cause != "" {
		causeIndex, known := l.deedIndex[deed.Cause]
		if !known {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("the deed %s names the cause %s, which no verse yet bears",
					deed.Event.EventID, deed.Cause))
		}
		if err := sameLineage(deed, l.deeds[causeIndex]); err != nil {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid, err.Error())
		}
	}

	// Every parent must already stand in the stone. A deed whose cause is not
	// yet written could be inscribed here and orphaned forever, and the closure
	// the ledger promises would fail at the asking rather than at the writing —
	// far from the caller who could have explained it.
	for _, parent := range deed.Event.CausalParents {
		parentIndex, known := l.deedIndex[parent]
		if !known {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("the deed %s names the parent %s, which no verse yet bears",
					deed.Event.EventID, parent))
		}
		if err := sameLineage(deed, l.deeds[parentIndex]); err != nil {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid, err.Error())
		}
	}

	// A persistent receipt must not promise a verse that restoreDeed rejects.
	// Storage-only in-memory fixtures may still refer to detached audits.
	if l.journal != nil {
		if err := l.checkRecordedEntropy(deed.Entropy); err != nil {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("the deed %s %v", deed.Event.EventID, err))
		}
	}
	owned := ownedAionDecree(deed)
	owned.Event.LedgerPosition = spec.LedgerPosition(len(l.deeds) + 1)

	if owned.Checkpoint != nil {
		owned.Checkpoint.LedgerPosition = owned.Event.LedgerPosition
	}
	receipt, err := receiptForDeed(owned)
	if err != nil {
		return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the deed %s cannot issue a receipt", owned.Event.EventID)).Wrap(err)
	}

	if requireLiveHistory && (!l.verified || !l.liveHistory) {
		return spec.InscriptionReceipt{}, ErrUnverifiedHistory
	}
	if expected != nil && *expected != l.firstLightRevisionLocked() {
		return spec.InscriptionReceipt{}, ErrHistoryChanged
	}

	// The stone before the memory: were the two to disagree, the stone must be
	// the one that says more, never less.
	if l.journal != nil {
		scripture, err := marshalAionRecord(&owned)
		if err != nil {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("the deed %s cannot be rendered into scripture", owned.Event.EventID)).Wrap(err)
		}
		// The reader that raises this stone admits no verse past the lawful
		// measure; acknowledging one would leave the deed sealed in a record the
		// next raising refuses whole. The caller is still present to be told.
		if err := admitVerseMeasure(scripture, "deed", string(owned.Event.EventID)); err != nil {
			return spec.InscriptionReceipt{}, err
		}
		if err := checkAionVerse(scripture, receipt.DeedHash); err != nil {
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("chronos: cannot restore deed %s; check its payload and percepts before retrying", owned.Event.EventID)).Wrap(err)
		}
		// The chisel's count is part of its answer here too: a short word that
		// reported no error must not be pressed, retained or receipted.
		verse := append(scripture, '\n')
		if recovery != nil {
			if err := l.recordTailRecoveryIntent(recovery, owned, verse); err != nil {
				return spec.InscriptionReceipt{}, err
			}
		}
		if err := writeWholeVerse(l.journal, verse); err != nil {
			l.stoneAmbiguous = true
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInternal,
				"the stone refuses the chisel; this deed is not yet eternal").Wrap(err)
		}
		if err := l.journal.Sync(); err != nil {
			l.stoneAmbiguous = true
			return spec.InscriptionReceipt{}, origin.NewLament(origin.LamentInternal,
				"the stone bears the mark but has not settled; durability is unproven").Wrap(err)
		}
		if l.prefix != nil {
			l.prefix.add(verse)
		}
	}

	l.retainDeed(owned)
	ordinal := len(l.deeds)
	l.preparationSeals[ordinal%len(l.preparationSeals)] = preparationDeedSeal{
		ordinal: ordinal, seal: receipt.DeedHash,
	}

	return receipt, nil
}

// restoreDeed returns one deed to memory exactly as the stone bears it, during
// the reading of a persistent ledger.
//
// This is not inscription. Inscription assigns a place and holds the deed to
// the mounted referee; restoration accepts the place already assigned, and
// must, because the stone's order is the authority and a reader that
// renumbered it would rewrite history by reading it. Restoration does not
// re-attest addresses or rebuild an admitted-body set. A journal is bytes.
// Verification replay is what judges whether those bytes are this aion.
// What is still checked is that the stone's order is an order at all: places
// must ascend by one from one, no deed may appear twice, and parent, cause,
// and entropy names must already stand. A stone that fails those checks is
// defaced, and saying so here is better than carrying the defacement forward
// into every later proof. Strip the position temporarily to pass sanctify's
// check; a restored deed already bears the place the stone gave it.
func (l *Ledger) restoreDeed(deed AionDecree, verse int, path string) error {
	originalPosition := deed.Event.LedgerPosition
	deed.Event.LedgerPosition = 0

	if err := deed.sanctify(); err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("verse %d of %s bears a corrupted deed: %v", verse, path, err))
	}

	deed.Event.LedgerPosition = originalPosition

	if deed.Event.EventID == "" {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("verse %d of %s bears a deed with no name", verse, path))
	}
	if expected := spec.LedgerPosition(len(l.deeds) + 1); deed.Event.LedgerPosition != expected {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("verse %d of %s claims place %d where %d was due",
				verse, path, deed.Event.LedgerPosition, expected))
	}
	if _, carved := l.deedIndex[deed.Event.EventID]; carved {
		return origin.NewLament(origin.LamentConflict,
			fmt.Sprintf("verse %d of %s repeats the deed %s", verse, path, deed.Event.EventID))
	}
	if deed.Cause != "" {
		causeIndex, known := l.deedIndex[deed.Cause]
		if !known {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s bears deed %s before its cause %s",
					verse, path, deed.Event.EventID, deed.Cause))
		}
		if err := sameLineage(deed, l.deeds[causeIndex]); err != nil {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s bears a corrupted cause lineage: %v", verse, path, err))
		}
	}
	for _, parent := range deed.Event.CausalParents {
		parentIndex, known := l.deedIndex[parent]
		if !known {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s bears deed %s before its parent %s",
					verse, path, deed.Event.EventID, parent))
		}
		if err := sameLineage(deed, l.deeds[parentIndex]); err != nil {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("verse %d of %s bears a corrupted lineage: %v", verse, path, err))
		}
	}
	if err := l.checkRecordedEntropy(deed.Entropy); err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("verse %d of %s %v", verse, path, err))
	}
	if deed.Checkpoint != nil && deed.Checkpoint.LedgerPosition != deed.Event.LedgerPosition {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("verse %d of %s bears the checkpoint at place %d where its deed stands at %d",
				verse, path, deed.Checkpoint.LedgerPosition, deed.Event.LedgerPosition))
	}

	l.retainDeed(ownedAionDecree(deed))
	return nil
}

// The caller owns the ledger exclusively, either while appending or restoring.
func (l *Ledger) checkRecordedEntropy(id *spec.EventID) error {
	if id == nil {
		return nil
	}
	i, ok := l.deedIndex[*id]
	if !ok {
		return fmt.Errorf("names entropy audit %s before it was carved", *id)
	}
	if kind := l.deeds[i].Event.Type; kind != "entropy.drawn" {
		return fmt.Errorf("names %s as its entropy audit, which is a %s", *id, kind)
	}
	return nil
}

// sameLineage refuses ordinary ancestry that crosses run or scripture.
func sameLineage(deed, parent AionDecree) error {
	if parent.Event.RunID != deed.Event.RunID {
		return fmt.Errorf("the deed %s belongs to run %s but its parent %s belongs to run %s",
			deed.Event.EventID, deed.Event.RunID, parent.Event.EventID, parent.Event.RunID)
	}
	if parent.Event.AionContentHash != deed.Event.AionContentHash {
		return fmt.Errorf("the deed %s names scripture %s but its parent %s names scripture %s",
			deed.Event.EventID, deed.Event.AionContentHash,
			parent.Event.EventID, parent.Event.AionContentHash)
	}
	return nil
}

// RecallDeed answers one carved deed by name, as an echo of history.
//
// Every unmet condition refuses and none is skipped silently: the named
// deed must stand on the stone, and the stone must be verified (born live
// in this process, or a successful verification replay). Raised bytes are
// storage; recalling them as history without that runtime fact refuses.
func (l *Ledger) RecallDeed(event spec.EventID) (AionDecree, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	deed, err := l.recallDeedLocked(event)
	if err != nil {
		return AionDecree{}, err
	}
	return echoOfAionDecree(deed), nil
}

// DeedPercept is one owned percept value and the event coordinates needed to
// check its delivery. It does not represent the rest of the inscribed deed.
type DeedPercept struct {
	EventID         spec.EventID
	RunID           spec.RunID
	AionContentHash spec.Hash
	WorldTime       spec.WorldMoment
	Value           any
}

// RecallDeedPercept reads exactly self's key from a verified deed. A present
// nil value is returned successfully; a missing key is a refusal.
func (l *Ledger) RecallDeedPercept(event spec.EventID, self spec.SelfID) (DeedPercept, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	deed, err := l.recallDeedLocked(event)
	if err != nil {
		return DeedPercept{}, err
	}
	value, present := deed.Percepts[string(self)]
	if !present {
		return DeedPercept{}, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("the deed %s bears no percept for %s", event, self))
	}

	// Live deeds pass receiptForDeed after ownership; restored percepts come
	// from JSON and are owned by restoreDeed. Both retain re-copyable trees,
	// so copying this value cannot skip a sibling that would spoil the echo.
	owned, err := spec.CanonicalValue(value)
	if err != nil {
		return DeedPercept{}, err
	}
	return DeedPercept{
		EventID: deed.Event.EventID, RunID: deed.Event.RunID,
		AionContentHash: deed.Event.AionContentHash, WorldTime: deed.Event.WorldTime,
		Value: owned,
	}, nil
}

// recallDeedLocked returns the retained deed only for use under the seal.
func (l *Ledger) recallDeedLocked(event spec.EventID) (AionDecree, error) {
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return AionDecree{}, err
	}

	place, carved := l.deedIndex[event]
	if !carved {
		return AionDecree{}, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("no verse bears the deed %s", event))
	}
	return l.deeds[place], nil
}

// CarvedDeed answers one deed the stone bears by name, as an echo, and
// whether it bears one.
//
// It answers exactly what a scan of Deeds answers — a storage observation
// with no verification gate of its own, the same standing Deeds has — and it
// stands where that scan stood. A whole history raised to reach one verse,
// once for every verse judged, made judging a history cost the square of its
// length. A name is carved at most once, so the indexed verse is the one a
// scan would have reached.
//
// It is not RecallDeed, which asks history rather than storage and refuses an
// unjudged stone. A caller that means to hold the answer as history owes that
// gate; a caller re-executing the stone it is judging cannot yet pay it.
func (l *Ledger) CarvedDeed(event spec.EventID) (AionDecree, bool) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	place, carved := l.deedIndex[event]
	if !carved {
		return AionDecree{}, false
	}
	return echoOfAionDecree(l.deeds[place]), true
}

// retainDeed appends one accepted deed to the memory the stone keeps, and is
// the only door into it: the slice, the name it answers to, the type it adds to
// the retained types and the block summary the keyed read consults are written
// together here, so no one of them can come to disagree with the others. Both
// accepted paths arrive through this door — a live inscription, which has
// already pressed the verse to the stone (or holds it in living memory alone),
// and a restoration, which has already judged the verse's place and lineage.
// What is retained is the owned copy: the caller's handles were severed before
// this call.
//
// The summary fold is derived and optional: it can never refuse the deed, and a
// ring found describing some other prefix is discarded rather than returned as
// an error — the verse is already the stone's.
func (l *Ledger) retainDeed(deed AionDecree) {
	ordinal := len(l.deeds)
	l.deedIndex[deed.Event.EventID] = ordinal
	l.deeds = append(l.deeds, deed)
	l.historyRevision++
	l.deedTypes[deed.Event.Type] = struct{}{}
	l.perceptIndex.recordDeed(ordinal, deed)
}

// HasDeedType answers whether any deed this stone retains bears the given
// event type, from any run the stone has ever borne.
//
// It answers exactly what a scan of Deeds would answer, and nothing more: it
// is a storage observation with no verification gate of its own — the same
// standing Deeds has — so a raised journal that no replay has judged still
// answers, and the caller that would treat that answer as history owes the
// verification the stone does not perform here. No run filter, no memo of a
// caller's question, and no refusal live behind it.
func (l *Ledger) HasDeedType(eventType string) bool {
	l.seal.RLock()
	defer l.seal.RUnlock()

	_, retained := l.deedTypes[eventType]
	return retained
}

// Deeds answers every carved deed in the order inscribed, as echoes.
func (l *Ledger) Deeds() []AionDecree {
	deeds, _ := l.replaySnapshot()
	return deeds
}

// FirstLightRevision identifies a prefix and referee mount on one ledger in
// this process. It grants no write authority.
type FirstLightRevision struct {
	ledger          *Ledger
	historyRevision uint64
	refereeRevision uint64
}

// FirstLightPrefix captures owned deeds and their revision in one reading.
// Descendants require verified history. Initial runs inspect for emptiness.
func (l *Ledger) FirstLightPrefix(verifiedOnly bool) ([]AionDecree, FirstLightRevision, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	if verifiedOnly {
		if err := l.requireVerifiedHistoryLocked(); err != nil {
			return nil, FirstLightRevision{}, err
		}
	}
	return l.deedsLocked(), l.firstLightRevisionLocked(), nil
}

func (l *Ledger) firstLightRevisionLocked() FirstLightRevision {
	return FirstLightRevision{ledger: l, historyRevision: l.historyRevision, refereeRevision: l.refereeRevision}
}

// replaySnapshot captures owned deeds and their revision under one read lock.
func (l *Ledger) replaySnapshot() ([]AionDecree, uint64) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.deedsLocked(), l.historyRevision
}

func (l *Ledger) deedsLocked() []AionDecree {
	echoes := make([]AionDecree, 0, len(l.deeds))
	for _, deed := range l.deeds {
		echoes = append(echoes, echoOfAionDecree(deed))
	}
	return echoes
}

// DeedCount reports how many aion-mode verses the stone bears.
func (l *Ledger) DeedCount() int {
	l.seal.RLock()
	defer l.seal.RUnlock()

	return len(l.deeds)
}

// HeadDeed answers the last carved deed, as an echo, and whether one stands.
//
// It answers what the final element of Deeds answers, at the cost of one echo
// rather than a copy of the whole stone. The callers that ask only what the
// stone last held run once per carve, and a full history raised for each of
// them makes the carving of a history cost the square of its length. It bears
// no verification gate of its own, the same standing Deeds has, so a raised
// journal that no replay has judged still answers here.
func (l *Ledger) HeadDeed() (AionDecree, bool) {
	l.seal.RLock()
	defer l.seal.RUnlock()

	if len(l.deeds) == 0 {
		return AionDecree{}, false
	}
	return echoOfAionDecree(l.deeds[len(l.deeds)-1]), true
}

// ownedAionDecree renders a caller's deed as the stone will hold it: every
// slice newly made, every payload copied. The caller may keep and mutate
// whatever it passed; the stone's copy is reachable from nowhere else.
func ownedAionDecree(deed AionDecree) AionDecree {
	owned := deed

	owned.Event.CausalParents = append([]spec.EventID(nil), deed.Event.CausalParents...)
	owned.Wrote = append([]string(nil), deed.Wrote...)

	// The percepts are canonicalised rather than copied key by key: their values
	// are `any`, so a key-by-key copy would duplicate references and share
	// whatever they point at. Canonicalising also refuses a percept that could
	// not be sealed, at the moment the caller can still be told why.
	// Sanctification has already proved the percepts renderable, so this cannot
	// fail; a nil result would mean sanctification was skipped, and an empty map
	// is the safe reading of that — never the caller's own map.
	if deed.Percepts != nil {
		owned.Percepts = ownedPercepts(deed.Percepts)
	}
	owned.Read = append([]string(nil), deed.Read...)
	owned.Event.Payload = append(json.RawMessage(nil), deed.Event.Payload...)
	if deed.Entropy != nil {
		reference := *deed.Entropy
		owned.Entropy = &reference
	}

	// The visibility policy holds two slices naming who may see this deed. They
	// are copied because they are an authorization surface, not a description:
	// a caller retaining the slice it passed could afterwards add itself to the
	// audience of a carved event, or strike another subject from it, and the view
	// that later filtered the ledger would honour the edit. Nothing about that
	// change would appear as a verse.
	owned.Event.VisibilityPolicy.Subjects = append([]spec.SelfID(nil), deed.Event.VisibilityPolicy.Subjects...)
	owned.Event.VisibilityPolicy.Capabilities = append([]spec.CapabilityID(nil), deed.Event.VisibilityPolicy.Capabilities...)

	// A subject names its bearer through pointers, so copying the slice copies
	// the addresses and not what they hold. Each named id is lent a new address
	// of its own, or a caller could rename the subject of a carved deed through
	// the pointer it still holds.
	if deed.Event.Subjects != nil {
		owned.Event.Subjects = make([]spec.SubjectRef, len(deed.Event.Subjects))
		for index, subject := range deed.Event.Subjects {
			owned.Event.Subjects[index] = ownedSubjectRef(subject)
		}
	}

	if deed.Checkpoint != nil {
		checkpoint := *deed.Checkpoint
		owned.Checkpoint = &checkpoint
	}
	return owned
}

func ownedPercepts(percepts map[string]any) map[string]any {
	if canonical, err := spec.CanonicalValue(percepts); err == nil {
		if shown, ok := canonical.(map[string]any); ok {
			return shown
		}
	}
	return map[string]any{}
}

// ownedSubjectRef lends every named id an address of its own.
//
// The three names are held by pointer because a subject may be named in any one
// of three ways and not the others. A copy of the struct copies whichever
// addresses are set, and both copies then point at one id; renaming through
// either renames the subject of a carved deed. So each present name is copied
// by value into a fresh address, and each absent name stays absent.
func ownedSubjectRef(subject spec.SubjectRef) spec.SubjectRef {
	owned := spec.SubjectRef{}
	if subject.SelfID != nil {
		named := *subject.SelfID
		owned.SelfID = &named
	}
	if subject.IncarnationID != nil {
		named := *subject.IncarnationID
		owned.IncarnationID = &named
	}
	if subject.EntityID != nil {
		named := *subject.EntityID
		owned.EntityID = &named
	}
	return owned
}

// echoOfAionDecree renders an inscribed deed as a reader may hold it. Mutating
// an echo changes nothing that was carved.
//
// It is the same rendering as ownedAionDecree, in the other direction, and it is
// deliberately the same code: were the two to drift, one direction of the
// boundary would be weaker than the other, and it would be the read direction —
// the one every caller uses.
func echoOfAionDecree(deed AionDecree) AionDecree {
	return ownedAionDecree(deed)
}
