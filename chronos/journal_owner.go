package chronos

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/proto/spec"
)

// ErrJournalOwned means journal ownership could not be acquired due to a
// conflicting lock. Check ErrJournalLockTimeout first to distinguish a
// conflict that outlasted the wait from a known incompatible owner.
var ErrJournalOwned = errors.New("chronos: journal is already owned")

// ErrJournalLockTimeout means Linux still saw a conflicting lock after one
// second, without identifying a live owner. It also matches ErrJournalOwned.
var ErrJournalLockTimeout error = journalLockTimeout{}

type journalLockTimeout struct{}

func (journalLockTimeout) Error() string {
	return "chronos: journal lock unavailable after waiting one second"
}
func (journalLockTimeout) Is(target error) bool {
	return target == ErrJournalOwned
}

// ErrJournalOwnershipUnsupported refuses an unavailable ownership backend.
var ErrJournalOwnershipUnsupported = errors.New("chronos: journal ownership is unsupported")

// ErrJournalChanged refuses a file whose observed extent changed during reading.
var ErrJournalChanged = errors.New("chronos: owned journal changed during reading")

// ErrJournalNeedsRepair is a read-only diagnosis, never permission to truncate.
var ErrJournalNeedsRepair = errors.New("chronos: journal has an unclosed tail requiring recovery")

// ErrJournalReadLimit refuses an invalid or exceeded bounded recall limit.
var ErrJournalReadLimit = errors.New("chronos: journal read limit")

// ownedJournal keeps the actual file, not a pathname lease. Native ownership
// ends only at File.Close; no explicit unlock opens a still-writable interval.
// Ledger.seal serializes seek/write, Sync and Close on this private resource.
type ownedJournal struct {
	*os.File
	beforeClose func()
}

func (f *ownedJournal) Close() error {
	if f.beforeClose != nil {
		f.beforeClose()
		runtime.SetFinalizer(f, nil)
	}
	return f.File.Close()
}

// WritableJournalPath is the location of the currently owned journal, if any.
// It does not give the caller a journal handle or permission to write a verse.
func (l *Ledger) WritableJournalPath() string {
	l.seal.RLock()
	defer l.seal.RUnlock()

	writer := l.journal
	if fault, ok := writer.(*faultJournal); ok {
		writer = fault.journal
	}
	if file, ok := writer.(*ownedJournal); ok {
		return file.Name()
	}
	return ""
}

func (f *ownedJournal) Write(p []byte) (int, error) {
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return 0, err
	}
	return f.File.Write(p)
}

func statJournal(file *os.File) (os.FileInfo, error) {
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: journal must be a regular file", ErrJournalOwnershipUnsupported)
	}
	return info, err
}

// closeJournalFailure preserves the cause and any failure to close ownership.
func closeJournalFailure(file *ownedJournal, err error) error {
	return errors.Join(err, file.Close())
}

// openPersistentJournal acquires ownership before any content is read, and
// answers an acquisition failure in the internal lament that every
// create-capable persistent entry point has always used. A failure of
// classification itself — a defaced record, an unclosed tail — keeps the shape
// the classifier gave it, and none is wrapped twice.
func openPersistentJournal(path string, create, freshOnly bool) (*Ledger, error) {
	file, created, err := acquireJournal(path, create, true)
	if err != nil {
		return nil, origin.NewLament(origin.LamentInternal,
			fmt.Sprintf("the stone at %s cannot be opened for inscription", path)).Wrap(err)
	}
	return finishPersistentJournal(file, created, freshOnly)
}

// Classification consumes an already owned file; a successful CREATE_NEW
// before Linux flock is not evidence that the file is still empty.
func finishPersistentJournal(file *ownedJournal, created, freshOnly bool) (_ *Ledger, err error) {
	retained := false
	defer func() {
		if !retained {
			err = closeJournalFailure(file, err)
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	var ledger *Ledger
	if freshOnly || (created && info.Size() == 0) {
		ledger = NewLedger()
		if info.Size() != 0 {
			ledger.unloaded = file
			ledger.verified, ledger.liveHistory = false, false
		}
	} else {
		ledger, err = recallOwnedJournal(file.Name(), file, nil, true, 0)
		if err != nil {
			return nil, err
		}
	}
	ledger.journal = file
	retained = true
	return ledger, nil
}

// loadBeforeAppendLocked returns with the seal held, even during unwinding.
// Restore into a separate ledger: a failed read must publish no partial index.
// Neither the loader nor its waiters hold the seal during application code.
// Recheck on wake: release may have won, or a failed load may need a retry.
func (l *Ledger) loadBeforeAppendLocked() error {
	for l.loading != nil {
		done := l.loading
		l.seal.Unlock()
		<-done
		l.seal.Lock()
	}
	file := l.unloaded
	if file == nil || l.released {
		return nil
	}
	l.loading = make(chan struct{})
	var restored *Ledger
	var err error
	func() {
		l.seal.Unlock()
		defer func() {
			l.seal.Lock()
			if l.loading != nil {
				close(l.loading)
				l.loading = nil
			}
			if recover() != nil {
				err = errors.New("component decoder panicked; check the registered component types before retrying")
			}
		}()
		restored, err = recallOwnedJournal(file.Name(), file, nil, false, 0)
	}()
	if err != nil {
		return fmt.Errorf("chronos: cannot append to existing journal; Release and use OpenPersistentLedger for tail recovery or InspectJournal to locate a damaged verse: %w", err)
	}
	if l.released {
		return errors.New("chronos: journal released during restoration; use OpenPersistentLedger")
	}
	l.decrees, l.index = restored.decrees, restored.index
	l.lineage, l.wills = restored.lineage, restored.wills
	l.deeds, l.deedIndex = restored.deeds, restored.deedIndex
	l.deedTypes, l.perceptIndex = restored.deedTypes, restored.perceptIndex
	l.historyRevision = restored.historyRevision
	l.unloaded = nil
	return nil
}

func bindPersistentReferee(ledger *Ledger, referee AionReferee) (_ *Ledger, err error) {
	bound := false
	defer func() {
		if !bound {
			err = errors.Join(err, ledger.Release())
		}
	}()
	ledger.MountReferee(referee)
	bound = true
	return ledger, nil
}

// JournalEvidence identifies the physical bytes parsed by a journal inspection.
type JournalEvidence struct {
	Bytes  int64
	SHA256 spec.Hash
}

// InspectJournal reads a quiescent journal without writing, syncing, repairing
// or creating it. A live writer causes ErrJournalOwned. A recoverable unclosed
// tail causes ErrJournalNeedsRepair, with the original bytes left intact.
// The returned detached storage Ledger is released, unverified and cannot write.
// Use an already-owned Ledger directly for observations during its writer life.
func InspectJournal(path string) (*Ledger, error) {
	return inspectJournal(path, journalReadOptions{})
}

// InspectJournalWithEvidence returns the detached history and the byte count
// and SHA-256 from the same read-only descriptor. Both results require a
// successful inspection and close. Verify judges the replay separately.
func InspectJournalWithEvidence(path string) (*Ledger, JournalEvidence, error) {
	var evidence JournalEvidence
	ledger, err := inspectJournal(path, journalReadOptions{evidence: &evidence})
	if err != nil {
		return nil, JournalEvidence{}, err
	}
	return ledger, evidence, nil
}

func inspectJournal(path string, options journalReadOptions) (ledger *Ledger, err error) {
	file, _, err := acquireJournal(path, false, false)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			ledger = nil
			err = errors.Join(err, closeErr)
		}
	}()
	ledger, err = readOwnedJournal(path, file, nil, options)
	if err != nil {
		return nil, err
	}
	ledger.released = true
	return ledger, nil
}

// WithJournalReadOwnership holds shared read ownership of a regular journal
// across fn. It refuses a live writer, and a writer cannot acquire this journal
// until fn returns. The callback receives no handle and must avoid writable
// operations on this journal. This call never creates or edits the journal.
func WithJournalReadOwnership(path string, fn func() error) (err error) {
	if fn == nil {
		return errors.New("chronos: journal read ownership requires a callback")
	}
	file, _, err := acquireJournal(path, false, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	return fn()
}

// HasWritableJournal reports whether a native inscription could touch a file.
func (l *Ledger) HasWritableJournal() bool {
	l.seal.RLock()
	defer l.seal.RUnlock()
	return l.journal != nil
}

// RecallIntactAionJournal opens an existing journal for further inscriptions.
// It classifies the file under the same writer ownership held until Release.
// A recoverable torn tail returns ErrJournalNeedsRepair with all bytes intact.
// As with RecallAionJournal, the restored history needs verification.
func RecallIntactAionJournal(path string, referee AionReferee) (*Ledger, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	return recallAionJournal(path, referee, false, 0)
}

// RecallIntactAionJournalWithLimit is RecallIntactAionJournal with an
// inclusive, positive limit on physical bytes read, including line endings.
// It reads the captured extent of the owned file and refuses a larger one
// with ErrJournalReadLimit. Success retains writer ownership until Release.
// Failed recall releases ownership without repairing the journal.
func RecallIntactAionJournalWithLimit(path string, referee AionReferee, maxBytes int64) (*Ledger, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("%w: maximum bytes must be positive", ErrJournalReadLimit)
	}
	return recallAionJournal(path, referee, false, maxBytes)
}
