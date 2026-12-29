package chronos

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

type verifiedUnansweredTail struct {
	stone    *Ledger
	revision uint64
	cause    AionDecree
}

type tailRecovery struct {
	proof      *verifiedUnansweredTail
	file       *ownedJournal
	extent     os.FileInfo
	lastOffset int64
	prefixRoot spec.Hash
}

// HasWritableAnchoredJournal distinguishes the strictly opened native writer
// from legacy, detached and memory-only ledgers. It says nothing about replay.
func (l *Ledger) HasWritableAnchoredJournal() bool {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.anchoredFile != nil
}

// HasTailRecoveryWriter distinguishes the two explicit intact writer openers
// from readers, limited copies, and openers that may have repaired bytes.
// It does not establish that the journal has a recoverable native prefix.
func (l *Ledger) HasTailRecoveryWriter() bool {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.anchoredFile != nil || l.intactFile != nil
}

// RecoverVerifiedTail finishes a single final unanswered request whose entire
// retained snapshot already compared equal in Verify. An ordinary verification
// still refuses such a snapshot; only the owner of a restored native writer
// can call this door. Adjudicate is the host's live law on private replay
// state. It must not write to the owned journal or re-enter its writer.
func (l *Ledger) RecoverVerifiedTail(
	verification *Verification,
	adjudicate func(AionDecree) (AionDecree, AionReferee, error),
) (*Verification, error) {
	if verification == nil || verification.unansweredTail == nil || adjudicate == nil {
		return nil, ErrUnverifiedHistory
	}
	proof := verification.unansweredTail
	cause, recovery, err := l.beginTailRecovery(proof)
	if err != nil {
		return nil, err
	}
	defer func() {
		l.seal.Lock()
		l.adopting = false
		l.seal.Unlock()
	}()

	decision, referee, err := adjudicate(cause)
	if err != nil {
		return nil, err
	}
	if (decision.Event.Type != "granted" && decision.Event.Type != "denied") ||
		decision.Cause != cause.Event.EventID || decision.Event.WorldTime != cause.Event.WorldTime ||
		decision.Event.Origin != cause.Event.Origin || decision.Entropy != nil || decision.Checkpoint == nil {
		return nil, errors.New("chronos: tail recovery requires the one native decision answering its verified request")
	}
	if _, err := l.inscribeDeedWithReceipt(decision, referee, false, nil, recovery); err != nil {
		return nil, err
	}
	// The compared prefix was reserved for this one adjudication. The native
	// writer has now durably extended it, so the rebuilt runtime may adopt it.
	revision := proof.revision + 1
	if err := l.markHistoryVerified(revision); err != nil {
		return nil, err
	}
	return &Verification{
		stone: l, snapshotRevision: revision, ContentHash: cause.Event.AionContentHash,
		Deeds: verification.Deeds + 1, Checkpoints: verification.Checkpoints + 1, Draws: verification.Draws,
	}, nil
}

func (l *Ledger) beginTailRecovery(proof *verifiedUnansweredTail) (AionDecree, *tailRecovery, error) {
	l.seal.Lock()
	defer l.seal.Unlock()
	if l.adopting {
		return AionDecree{}, nil, ErrHistoryAdopting
	}
	if proof.stone != l {
		return AionDecree{}, nil, ErrUnverifiedHistory
	}
	if err := l.matchSnapshotLocked(proof.revision); err != nil {
		return AionDecree{}, nil, err
	}
	file := l.anchoredFile
	if file == nil {
		file = l.intactFile
	}
	if l.released || file == nil || l.liveHistory {
		return AionDecree{}, nil, errors.New("chronos: tail recovery requires the exclusive restored native writer")
	}
	cause := l.deeds[len(l.deeds)-1]
	if cause.Event.EventID != proof.cause.Event.EventID || !strings.HasPrefix(cause.Event.Type, "prayer.") ||
		cause.Event.AionContentHash != l.aionHash {
		return AionDecree{}, nil, errors.New("chronos: tail recovery requires the verified final request under the mounted scripture")
	}
	extent, err := file.Stat()
	if err != nil {
		return AionDecree{}, nil, err
	}
	recovery := &tailRecovery{proof: proof, file: file, extent: extent}
	if l.prefix != nil {
		if extent.Size() != l.prefix.end {
			return AionDecree{}, nil, ErrJournalChanged
		}
		recovery.lastOffset = l.prefix.lastOffset
		recovery.prefixRoot = spec.Hash(fmt.Sprintf("sha256:%x", l.prefix.roots[len(l.prefix.roots)-1]))
	} else if err := l.certifyIntactNativePrefix(recovery); err != nil {
		return AionDecree{}, nil, err
	}
	if err := l.checkRecoveryTailEncoding(recovery); err != nil {
		return AionDecree{}, nil, err
	}
	// Reserve this snapshot before executing the law at all, not merely
	// before append. Other callers sharing the same ledger cannot rejudge it.
	l.adopting = true
	return echoOfAionDecree(cause), recovery, nil
}

// The intact opener historically also accepts legacy records and more than
// one encoding of a deed. Keep that behavior on ordinary reopen. Only a tail
// repair must first compare every physical record to the native encoder, on
// the already-owned descriptor and against the exact replayed snapshot.
func (l *Ledger) certifyIntactNativePrefix(recovery *tailRecovery) error {
	if len(l.decrees) != 0 {
		return errors.New("chronos: the tail recovery prefix contains legacy records")
	}
	size := recovery.extent.Size()
	reader := bufio.NewReaderSize(io.NewSectionReader(recovery.file, 0, size), VERSE_BUFFER_BYTES)
	digest := sha256.New()
	var actual []byte
	var offset int64
	for i := range l.deeds {
		encoded, err := marshalAionRecord(&l.deeds[i])
		if err != nil {
			return err
		}
		expected := append(encoded, '\n')
		if cap(actual) < len(expected) {
			actual = make([]byte, len(expected))
		}
		actual = actual[:len(expected)]
		if _, err := io.ReadFull(reader, actual); err != nil {
			return fmt.Errorf("chronos: reading the native recovery prefix at record %d: %w", i+1, err)
		}
		if !bytes.Equal(actual, expected) {
			return fmt.Errorf("chronos: recovery prefix record %d differs from native writer encoding", i+1)
		}
		recovery.lastOffset = offset
		offset += int64(len(expected))
		digest.Write(actual)
	}
	if offset != size {
		return errors.New("chronos: extra bytes after the native recovery prefix")
	}
	recovery.prefixRoot = spec.Hash(fmt.Sprintf("sha256:%x", digest.Sum(nil)))
	return nil
}

// checkRecoveryTailEncoding runs under the ledger seal and compares only the
// exact physical final verse. Semantic replay already judged every prior deed.
func (l *Ledger) checkRecoveryTailEncoding(recovery *tailRecovery) error {
	file := recovery.file
	info, err := file.Stat()
	if err != nil {
		return err
	}
	named, err := os.Stat(file.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(info, named) || info.Size() != recovery.extent.Size() || !info.ModTime().Equal(recovery.extent.ModTime()) {
		return ErrJournalChanged
	}
	recomputed := recovery.proof.cause
	position := l.deeds[len(l.deeds)-1].Event.LedgerPosition
	recomputed.Event.LedgerPosition = position
	if recomputed.Checkpoint != nil {
		checkpoint := *recomputed.Checkpoint
		checkpoint.LedgerPosition = position
		recomputed.Checkpoint = &checkpoint
	}
	encoded, err := marshalAionRecord(&recomputed)
	if err != nil {
		return err
	}
	expected := append(encoded, '\n')
	if int64(len(expected)) != info.Size()-recovery.lastOffset {
		return errors.New("chronos: final request differs from native writer encoding")
	}
	raw := make([]byte, len(expected))
	if _, err := file.ReadAt(raw, recovery.lastOffset); err != nil {
		return err
	}
	if !bytes.Equal(raw, expected) {
		return errors.New("chronos: final request differs from native writer encoding")
	}
	return nil
}

// A tail-recovery-intent is not an adjudication. It identifies a completed
// recovery only when this journal's physical prefix and next native verse
// match the two hashes. This ordering leaves honest evidence whether recovery
// stops before the native append or after its bytes reach disk.
type tailRecoveryIntent struct {
	Kind           string              `json:"kind"`
	Journal        string              `json:"journal"`
	Run            spec.RunID          `json:"run_id"`
	Scripture      spec.Hash           `json:"aion_content_hash"`
	Request        spec.EventID        `json:"request"`
	Position       spec.LedgerPosition `json:"request_position"`
	RequestPrefix  spec.Hash           `json:"request_prefix_root"`
	Decision       spec.EventID        `json:"decision"`
	DecisionSHA256 spec.Hash           `json:"decision_verse_sha256"`
}

// recordTailRecoveryIntent runs under the seal, only after the normal native
// writer has accepted the exact decision for serialization and before it
// touches the journal. A matching receipt from an earlier attempt is reused.
func (l *Ledger) recordTailRecoveryIntent(recovery *tailRecovery, decision AionDecree, verse []byte) error {
	if err := l.checkRecoveryTailEncoding(recovery); err != nil {
		return err
	}
	position := decision.Event.LedgerPosition - 1
	name := recovery.file.Name()
	root := strings.TrimPrefix(string(recovery.prefixRoot), "sha256:")
	intent := tailRecoveryIntent{
		Kind: "tail-recovery-intent", Journal: filepath.Base(name), Run: decision.Event.RunID,
		Scripture: decision.Event.AionContentHash, Request: decision.Cause, Position: position,
		RequestPrefix: recovery.prefixRoot, Decision: decision.Event.EventID,
		DecisionSHA256: spec.DigestOf(verse),
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	journalName := strings.TrimPrefix(string(spec.DigestOf([]byte(intent.Journal))), "sha256:")
	path := filepath.Join(filepath.Dir(name), ".origin-reopen-"+journalName+"-"+root+".json")
	if err := retainRecoveryIntent(path, append(raw, '\n')); err != nil {
		return fmt.Errorf("chronos: recording tail-recovery intent: %w", err)
	}
	return nil
}

func retainRecoveryIntent(path string, record []byte) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Size() != int64(len(record)) {
			return errors.New("existing tail-recovery intent does not match")
		}
		previous, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(previous, record) {
			return errors.New("existing tail-recovery intent does not match")
		}
		return syncRecoveryDirectory(filepath.Dir(path))
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".origin-reopen-pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(record); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return err
	}
	return syncRecoveryDirectory(dir)
}

func syncRecoveryDirectory(path string) error {
	// Linux can separately fence the renamed directory entry. Windows has
	// already flushed the file and does not provide directory Sync via os.File.
	if runtime.GOOS != "linux" {
		return nil
	}
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
