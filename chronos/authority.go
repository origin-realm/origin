package chronos

import (
	"errors"
	"fmt"
	"reflect"

	origin "github.com/origin-realm/origin"
	"github.com/origin-realm/origin/proto/spec"
)

// MatchVerifiedDeedPrefix proves that the ledgers contain the same verified
// native deeds through position. If both are indexed physical journals, their
// exact physical prefixes must also agree. The common prefix of one owned
// ledger is immutable, so separate readings need no nested ledger locks.
func (l *Ledger) MatchVerifiedDeedPrefix(other *Ledger, position spec.LedgerPosition) error {
	if other == nil {
		return errors.New("chronos: missing comparison ledger")
	}
	left, err := l.verifiedDeedPrefix(position, other != l)
	if err != nil || other == l {
		return err
	}
	right, err := other.verifiedDeedPrefix(position, true)
	if err != nil {
		return err
	}
	if left.deeds != right.deeds || (left.physical != "" && right.physical != "" && left.physical != right.physical) {
		return errors.New("chronos: verified ledger prefixes differ")
	}
	return nil
}

type verifiedPrefixSeal struct {
	deeds    spec.Hash
	physical spec.Hash
}

func (l *Ledger) verifiedDeedPrefix(position spec.LedgerPosition, seal bool) (verifiedPrefixSeal, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return verifiedPrefixSeal{}, err
	}
	if position == 0 || uint64(position) > uint64(len(l.deeds)) {
		return verifiedPrefixSeal{}, fmt.Errorf("chronos: missing verified prefix at position %d", position)
	}
	var result verifiedPrefixSeal
	if !seal {
		return result, nil
	}
	if l.prefix != nil && uint64(position) <= uint64(len(l.prefix.roots)) {
		result.physical = spec.Hash(fmt.Sprintf("sha256:%x", l.prefix.roots[position-1]))
	}
	digest, err := spec.CanonicalDigest(l.deeds[:position])
	result.deeds = digest
	return result, err
}

// AdoptVerified joins a rebuilt runtime to exactly the snapshot its replay
// compared. The callback may read receipts and mount a referee; mutations of
// history, sync and release refuse until it returns. No ledger lock is held
// across the callback. It must not publish a partially adopted runtime on error.
// Successful adoption enables subsequent live inscriptions to extend authority.
// This is an atomic join, not a cross-process or lifetime single-writer lease.
func (l *Ledger) AdoptVerified(verification *Verification, adopt func() error) (err error) {
	if verification == nil || verification.stone != l || adopt == nil {
		return ErrUnverifiedHistory
	}
	l.seal.Lock()
	if l.adopting {
		l.seal.Unlock()
		return ErrHistoryAdopting
	}
	if err := l.matchSnapshotLocked(verification.snapshotRevision); err != nil {
		l.seal.Unlock()
		return err
	}
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		l.seal.Unlock()
		return err
	}
	if l.released {
		l.seal.Unlock()
		return fmt.Errorf("chronos: a released stone cannot be adopted")
	}
	l.adopting = true
	l.seal.Unlock()
	completed := false
	defer func() {
		l.seal.Lock()
		defer l.seal.Unlock()
		l.adopting = false
		if completed {
			l.liveHistory = true
		}
	}()
	if err = adopt(); err != nil {
		return err
	}
	completed = true
	return nil
}

// AionReferee is the smallest view of summoned authority CHRONOS needs. The
// interface lives here so the stone does not import GENESIS; a SummonedRealm
// satisfies it structurally while keeping its declarations private.
type AionReferee interface {
	ContentHash() spec.Hash
	AttestAddresses(read, wrote []string) error
}

// NewAionLedger consecrates an in-memory ledger bound to one summoned aion.
// NewLedger remains available as documented storage only; a Kernel always uses
// this constructor.
func NewAionLedger(referee AionReferee) *Ledger {
	ledger := NewLedger()
	ledger.referee = referee
	if referee != nil {
		ledger.aionHash = referee.ContentHash()
	}
	return ledger
}

// boundDeedChecksAgainst holds a live inscription to the aion the stone is bound
// to: it must name the scripture the host's referee attests, and it may
// reach only addresses that referee attests. Restoration does not ask
// here. A journal is bytes; verification replay is what judges whether
// those bytes are this aion. A storage-only stone is bound to no referee
// and asks nothing here.
func boundDeedChecksAgainst(deed AionDecree, referee AionReferee, aionHash spec.Hash) error {
	if referee == nil {
		return nil
	}
	if deed.Event.AionContentHash != aionHash {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the deed %s names scripture %s where the aion bears %s",
				deed.Event.EventID, deed.Event.AionContentHash, aionHash))
	}
	if err := referee.AttestAddresses(deed.Read, deed.Wrote); err != nil {
		return origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("the deed %s reaches beyond its aion", deed.Event.EventID)).Wrap(err)
	}
	return nil
}

// Receipt returns the stone's proof about one carved deed.
//
// Every unmet condition refuses and none is skipped silently: the named
// deed must stand on the stone, and the stone must be verified (born live
// in this process, or a successful verification replay). Attestation that
// consumes a receipt is endorsing a world's history; a raised journal
// that has not been replayed cannot issue that proof.
func (l *Ledger) Receipt(event spec.EventID) (spec.InscriptionReceipt, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return spec.InscriptionReceipt{}, err
	}

	place, carved := l.deedIndex[event]
	if !carved {
		return spec.InscriptionReceipt{}, fmt.Errorf("chronos: no verse bears the deed %s", event)
	}
	deed := l.deeds[place]
	if seal := l.recentDeedSealLocked(place + 1); seal != "" {
		return receiptWithDeedHash(deed, seal)
	}
	return receiptForDeed(deed)
}

// VerifyReceipt proves that a receipt still describes exactly what this stone
// bears, rather than merely being a well-formed receipt a caller assembled.
func (l *Ledger) VerifyReceipt(receipt spec.InscriptionReceipt) error {
	if err := receipt.Sanctify(); err != nil {
		return fmt.Errorf("chronos: %w", err)
	}
	authoritative, err := l.Receipt(receipt.EventID)
	if err != nil {
		return err
	}
	// Sanctify checks the offered receipt; the stone's receipt satisfies the
	// same invariants by construction. Identical values need no re-encoding;
	// other representations keep the canonical comparison.
	if reflect.DeepEqual(authoritative, receipt) {
		return nil
	}
	left, err := spec.CanonicalBytes(authoritative)
	if err != nil {
		return fmt.Errorf("chronos: rendering authoritative receipt: %w", err)
	}
	right, err := spec.CanonicalBytes(receipt)
	if err != nil {
		return fmt.Errorf("chronos: rendering offered receipt: %w", err)
	}
	if string(left) != string(right) {
		return fmt.Errorf("chronos: receipt for %s does not match the carved deed", receipt.EventID)
	}
	return nil
}

func receiptForDeed(deed AionDecree) (spec.InscriptionReceipt, error) {
	deedHash, err := spec.CanonicalDigest(deed)
	if err != nil {
		return spec.InscriptionReceipt{}, fmt.Errorf("chronos: sealing deed %s: %w", deed.Event.EventID, err)
	}
	return receiptWithDeedHash(deed, deedHash)
}

func receiptWithDeedHash(deed AionDecree, deedHash spec.Hash) (spec.InscriptionReceipt, error) {
	return spec.SealInscriptionReceipt(spec.InscriptionReceipt{
		EventID:        deed.Event.EventID,
		LedgerPosition: deed.Event.LedgerPosition,
		RunID:          deed.Event.RunID,
		ContentHash:    deed.Event.AionContentHash,
		WorldTime:      deed.Event.WorldTime,
		Wrote:          append([]string(nil), deed.Wrote...),
		DeedHash:       deedHash,
	})
}

// MountReferee replaces the stone's attestation authority. The referee is
// the host's own authority, not a value the journal stored; a world cannot
// supply one. The kernel mounts its own referee after the state opens, so
// a live inscription can attest admission-created bodies against the store.
func (l *Ledger) MountReferee(referee AionReferee) {
	l.seal.Lock()
	defer l.seal.Unlock()
	l.referee = referee
	l.refereeRevision++
	if referee != nil {
		l.aionHash = referee.ContentHash()
	}
}
