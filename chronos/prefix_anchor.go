package chronos

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"path/filepath"

	"github.com/origin-realm/origin/proto/spec"
)

// PrefixAnchor identifies an exact physical journal cut and its endpoint's
// canonical event payload. Position is the native one-based ledger position.
type PrefixAnchor struct {
	PrefixRoot    spec.Hash           `json:"prefix_root"`
	Position      spec.LedgerPosition `json:"position"`
	PayloadDigest spec.Hash           `json:"payload_digest"`
}

type prefixIndex struct {
	hash       hash.Hash
	roots      [][sha256.Size]byte
	lastOffset int64
	end        int64
}

func newPrefixIndex() *prefixIndex {
	return &prefixIndex{hash: sha256.New()}
}

func (p *prefixIndex) add(verse []byte) {
	p.lastOffset = p.end
	p.end += int64(len(verse))
	p.hash.Write(verse)
	var root [sha256.Size]byte
	p.hash.Sum(root[:0])
	p.roots = append(p.roots, root)
}

// OpenAnchoredAionJournal opens an intact, exclusively owned native journal.
// Create requires a new file. Restore never truncates a torn tail. Prefix roots
// fold the actual newline-terminated records once under the owned descriptor.
func OpenAnchoredAionJournal(path string, referee AionReferee, create bool) (_ *Ledger, err error) {
	if referee == nil {
		return nil, errors.New("chronos: anchored journal requires a referee")
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	file, created, err := acquireJournal(path, create, true)
	if err != nil {
		return nil, err
	}
	// Restoration may invoke a component decoder even on a legacy verse
	// this opener will ultimately refuse. Until binding takes ownership,
	// every exit (including a panic) must release the descriptor.
	retained := false
	defer func() {
		if !retained {
			err = closeJournalFailure(file, err)
		}
	}()
	var ledger *Ledger
	if create {
		if !created {
			return nil, errors.New("chronos: anchored creation refuses an existing journal")
		}
		info, err := file.Stat()
		if err != nil || info.Size() != 0 {
			return nil, errors.Join(err, errors.New("chronos: new anchored journal is not empty"))
		}
		ledger = NewLedger()
		ledger.prefix = newPrefixIndex()
	} else {
		ledger, err = readOwnedJournal(path, file, nil, journalReadOptions{indexed: true})
		if err != nil {
			return nil, err
		}
	}
	ledger.journal = file
	ledger.anchoredFile = file
	retained = true
	return bindPersistentReferee(ledger, referee)
}

// InspectAnchoredJournal returns detached storage and its exact physical
// anchors. Call Verify to establish native authority before using the anchors.
func InspectAnchoredJournal(path string) (*Ledger, error) {
	return inspectJournal(path, journalReadOptions{indexed: true})
}

// InspectAnchoredJournalBytes decodes one nonempty, complete native journal
// already captured by the caller. The byte slice fixes the readable extent;
// the caller must not modify it during inspection. No file is opened or
// repaired, and the returned storage is detached and unverified.
func InspectAnchoredJournalBytes(raw []byte) (*Ledger, error) {
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, fmt.Errorf("%w: expected a complete nonempty native journal", ErrJournalNeedsRepair)
	}
	decoded, err := decodeJournal("detached journal", bytes.NewReader(raw), nil, true)
	if err != nil {
		return nil, err
	}
	decoded.ledger.released = true
	return decoded.ledger, nil
}

// IsDetachedJournal reports storage custody only, not trust. Inspections
// have physical anchors but cannot be adopted or appended to. A live
// in-memory ledger without a file does not qualify.
func (l *Ledger) IsDetachedJournal() bool {
	if l == nil {
		return false
	}
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.released && l.prefix != nil && l.journal == nil && !l.liveHistory && !l.restoredUnderReferee
}

// PrefixAnchor returns an anchor only through an accepted native history, and
// excludes a just-attempted write when its journal result is ambiguous.
func (l *Ledger) PrefixAnchor(position spec.LedgerPosition) (PrefixAnchor, error) {
	l.seal.RLock()
	defer l.seal.RUnlock()
	if err := l.requireVerifiedHistoryLocked(); err != nil {
		return PrefixAnchor{}, err
	}
	if l.prefix == nil || position == 0 || uint64(position) > uint64(len(l.prefix.roots)) {
		return PrefixAnchor{}, fmt.Errorf("chronos: no anchored journal position %d", position)
	}
	return PrefixAnchor{
		PrefixRoot:    spec.Hash(fmt.Sprintf("sha256:%x", l.prefix.roots[position-1])),
		Position:      position,
		PayloadDigest: l.deeds[position-1].Event.PayloadHash,
	}, nil
}
