package realm

// This file is the only place a resolved world becomes a running one.
//
// A fresh run is exactly that: a new carrier, a new journal, one genesis. The
// carrier is reserved by creating it, never by inspecting it, so two processes
// racing for the same directory cannot both believe they took it. Its receipt
// is written and closed before the journal is opened, so a run that fails to
// record what it is cannot leave a journal that looks like a beginning.
//
// The receipt is provenance, not authority. It names the resolution that
// produced the world, the exact scripture bytes, the measured executable and
// the run; a later process that wants to claim this carrier for the same
// resolved world must produce the same receipt, or it refuses to make the
// claim. Nothing here migrates a world, adopts an existing stone, resets a
// history or resumes one: a changed Realm, a changed run or a second overlay
// application is a new world with a new carrier.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// FreshRunFormat names the canonical launch receipt written into one carrier.
const FreshRunFormat = "origin-realm-fresh-run/1"

// The carrier's three names. They are fixed rather than configurable: a
// carrier whose receipt could be spelled elsewhere is a carrier nobody else
// can check.
const (
	// CarrierRealmFile holds the exact resolved scripture that was admitted.
	CarrierRealmFile = "realm.json"
	// CarrierReceiptFile holds the canonical launch receipt.
	CarrierReceiptFile = "receipt.json"
	// CarrierJournalFile holds the stone this run writes.
	CarrierJournalFile = "history.jsonl"
)

// LimitExecutableBytes is the streamed ceiling for measuring one executable
// image. The image is hashed as it is read, never held whole, and an image past
// the ceiling is refused rather than silently truncated.
const LimitExecutableBytes = 256 << 20

// The seams below are the only places this file can be made to fail on purpose.
// Each one is private, each one defaults to the production call, and no caller
// outside this package can reach them. They exist because a retention,
// boundary or measurement promise that cannot be shown to fail cannot be shown
// to hold either.
var (
	// carrierWrite writes one carrier file exclusively and completely.
	carrierWrite = writeCarrierFile
	// carrierOpen opens one carrier file for the completion primitive below.
	carrierOpen = func(path string) (carrierFile, error) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	}
	// executableOpen opens the image this process is running from for
	// measurement by the primitive in measureImage.
	executableOpen = func(path string) (io.ReadCloser, error) { return os.Open(path) }
	// releaseStone lets go of one acquired stone.
	releaseStone = func(stone *chronos.Ledger) error { return stone.Release() }
	// openRuntime composes the live runtime over the reserved stone.
	openRuntime = func(
		hosted *kernel.HostedRealm,
		run spec.RunID,
		resident spec.SelfID,
		stone *chronos.Ledger,
	) (*kernel.Runtime, error) {
		return hosted.NewRuntimeOnStone(run, resident, stone)
	}
	// executablePath names the file this process is running from.
	executablePath = os.Executable
	// limitExecutableBytes holds LimitExecutableBytes unless a test lowers it.
	limitExecutableBytes = LimitExecutableBytes
)

// carrierFile is the write/press/close triple one carrier file is put through.
// It exists so the completion primitive below can be handed a stand-in whose
// write, press and close each fail on demand and so production and trial run
// one body rather than two.
type carrierFile interface {
	Write(p []byte) (int, error)
	Sync() error
	Close() error
}

// writeCarrierFile writes one carrier file exclusively and completely. Every
// step is attempted and every failure is reported: a caller that hears only the
// first of a failed write, a failed press and a failed close would be told the
// carrier is in a better state than it is.
func writeCarrierFile(path string, data []byte) error {
	file, err := carrierOpen(path)
	if err != nil {
		return err
	}
	return completeCarrierFile(file, data)
}

// completeCarrierFile completes one already-opened carrier file: exactly one
// write, one press and one close, with every failure they return joined into
// one refusal. A short write is a failure of its own, and the press and the
// close are attempted whether or not the write succeeded, because a carrier
// file that is left half-written and unclosed is the state a caller most needs
// to hear about.
func completeCarrierFile(file carrierFile, data []byte) error {
	written, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	var failures []error
	if writeErr != nil {
		failures = append(failures, fmt.Errorf("write: %w", writeErr))
	} else if written != len(data) {
		failures = append(failures, fmt.Errorf("short write: %d of %d bytes", written, len(data)))
	}
	if syncErr != nil {
		failures = append(failures, fmt.Errorf("press: %w", syncErr))
	}
	if closeErr != nil {
		failures = append(failures, fmt.Errorf("close: %w", closeErr))
	}
	return errors.Join(failures...)
}

// FreshRequest names one fresh carrier to take. It carries no parent, reset,
// migration, existing-stone or alternate-journal field, because none of those
// is part of beginning a new world.
type FreshRequest struct {
	// Directory is the absent directory this run will own.
	Directory string
	// Run is the run identity this world will be written under.
	Run spec.RunID
	// Resident is the declared resident this runtime speaks for.
	Resident spec.SelfID
	// ExpectedExecutable is the caller's independent SHA-256 commitment to the
	// running executable. It is a pin, not an attestation: it says the bytes
	// this process is running are the bytes the caller expected, which is a
	// trusted-process statement and not a claim about hostile mapped images.
	ExpectedExecutable spec.Hash
}

// FreshRun is one live run whose carrier this process reserved. The Runtime is
// the ordinary live handle; Close releases the stone exactly once and answers
// the same result however often it is asked.
type FreshRun struct {
	run            spec.RunID
	resident       spec.SelfID
	directory      string
	executable     spec.Hash
	rootPackage    spec.Hash
	realmSeal      spec.Hash
	resolutionSeal spec.Hash
	launchSeal     spec.Hash
	launchReceipt  []byte
	scripture      []byte

	runtime *kernel.Runtime
	stone   *chronos.Ledger

	seal     sync.Mutex
	closed   bool
	closeErr error
}

// Runtime returns the live runtime for ordinary operation.
func (fresh *FreshRun) Runtime() *kernel.Runtime { return fresh.runtime }

// Run names the run this fresh carrier began.
func (fresh *FreshRun) Run() spec.RunID { return fresh.run }

// Resident names the resident this fresh run speaks for.
func (fresh *FreshRun) Resident() spec.SelfID { return fresh.resident }

// Directory names the carried directory this run owns.
func (fresh *FreshRun) Directory() string { return fresh.directory }

// ExecutableSHA256 names the measured executable this carrier was begun under.
func (fresh *FreshRun) ExecutableSHA256() spec.Hash { return fresh.executable }

// RootPackage names the leaf package identity this carrier is bound to.
func (fresh *FreshRun) RootPackage() spec.Hash { return fresh.rootPackage }

// RealmSeal names the content seal this carrier's world bears.
func (fresh *FreshRun) RealmSeal() spec.Hash { return fresh.realmSeal }

// ReceiptSeal names the SHA-256 of the canonical launch receipt actually
// written to this carrier. It is the launch receipt's own digest, which is not
// the resolution receipt's: a caller that means "what this carrier records"
// reads this one, and a caller that means "what this world was built by" reads
// ResolutionReceiptSeal.
func (fresh *FreshRun) ReceiptSeal() spec.Hash { return fresh.launchSeal }

// ResolutionReceiptSeal names the SHA-256 of the canonical resolution receipt
// this carrier's world was resolved by. It is a separate identity from the
// launch receipt's and is kept separate here.
func (fresh *FreshRun) ResolutionReceiptSeal() spec.Hash { return fresh.resolutionSeal }

// LaunchReceipt returns an owned copy of the canonical launch receipt bytes
// that lie on the carrier.
func (fresh *FreshRun) LaunchReceipt() []byte {
	return append([]byte(nil), fresh.launchReceipt...)
}

// Scripture returns an owned copy of the exact resolved scripture written to
// the carrier and admitted by the Host.
func (fresh *FreshRun) Scripture() []byte {
	return append([]byte(nil), fresh.scripture...)
}

// Close releases the stone exactly once and answers the same result however
// often it is asked. A second Close is not a second attempt and not silence: it
// repeats the first answer, so a caller cannot lose a release failure by asking
// again, and the stone is still let go only once.
func (fresh *FreshRun) Close() error {
	if fresh == nil {
		return nil
	}
	fresh.seal.Lock()
	defer fresh.seal.Unlock()
	if fresh.closed {
		return fresh.closeErr
	}
	fresh.closed = true
	if fresh.stone != nil {
		fresh.closeErr = releaseStone(fresh.stone)
	}
	return fresh.closeErr
}

// BeginFresh reserves an absent carrier, writes its receipt, opens the absent
// journal and carves exactly one genesis. Every failure before Begin leaves no
// journal; every failure after the stone was acquired releases it once, keeps
// the original failure, and leaves whatever bytes were already committed.
func (resolved *ResolvedPackage) BeginFresh(request FreshRequest) (*FreshRun, error) {
	if resolved == nil || resolved.hosted == nil {
		return nil, fmt.Errorf("%w: no resolved package was supplied", ErrInput)
	}
	if request.Directory == "" {
		return nil, fmt.Errorf("%w: a fresh run needs a carrier directory", ErrInput)
	}
	if request.Run == "" {
		return nil, fmt.Errorf("%w: a fresh run needs a run identity", ErrInput)
	}
	if request.Resident == "" {
		return nil, fmt.Errorf("%w: a fresh run needs a resident identity", ErrInput)
	}
	// The world must declare this resident before anything is created: an
	// identity the resolved world never declared is refused here, where it can
	// still leave no carrier behind.
	if err := resolved.requireDeclaredResident(request.Resident); err != nil {
		return nil, err
	}
	expected, err := sanitizeHash("expected executable", string(request.ExpectedExecutable))
	if err != nil {
		return nil, err
	}
	measured, err := measureExecutable()
	if err != nil {
		return nil, fmt.Errorf("%w: the running executable cannot be measured: %w", ErrInput, err)
	}
	if measured != expected {
		return nil, fmt.Errorf("%w: the running executable is %s where the caller pinned %s",
			ErrIdentity, measured, expected)
	}

	directory := filepath.Clean(request.Directory)
	parent := filepath.Dir(directory)
	info, statErr := os.Stat(parent)
	if statErr != nil {
		return nil, fmt.Errorf("%w: the carrier's parent %s cannot be read: %w", ErrInput, parent, statErr)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: the carrier's parent %s is not a directory", ErrInput, parent)
	}
	if mkdirErr := os.Mkdir(directory, 0o700); mkdirErr != nil {
		if errors.Is(mkdirErr, fs.ErrExist) {
			return nil, fmt.Errorf("%w: %s already lies there", ErrExistingCarrier, directory)
		}
		return nil, fmt.Errorf("%w: the carrier directory %s cannot be reserved: %w", ErrInput, directory, mkdirErr)
	}

	receiptTree, err := resolved.launchReceipt(request.Run, request.Resident, measured)
	if err != nil {
		return nil, err
	}
	receipt, err := canonicalJSON(receiptTree)
	if err != nil {
		return nil, err
	}
	if len(receipt) > limitStatementBytes {
		return nil, fmt.Errorf("%w: the launch receipt would be %d bytes", ErrLimit, len(receipt))
	}
	launchSeal := spec.DigestOf(receipt)
	scripture := resolved.Scripture()
	if err := carrierWrite(filepath.Join(directory, CarrierRealmFile), scripture); err != nil {
		return nil, fmt.Errorf("realm: the carrier's %s was not written: %w", CarrierRealmFile, err)
	}
	if err := carrierWrite(filepath.Join(directory, CarrierReceiptFile), receipt); err != nil {
		return nil, fmt.Errorf("realm: the carrier's %s was not written: %w", CarrierReceiptFile, err)
	}

	referee := resolved.hosted.Realm()
	if referee == nil {
		return nil, fmt.Errorf("%w: the resolved world cannot referee a stone", ErrInput)
	}
	stone, err := chronos.OpenPersistentAionLedger(filepath.Join(directory, CarrierJournalFile), referee)
	if err != nil {
		return nil, fmt.Errorf("realm: the carrier's journal cannot be opened: %w", err)
	}
	runtime, err := openRuntime(resolved.hosted, request.Run, request.Resident, stone)
	if err != nil {
		return nil, releaseAfter(fmt.Errorf("realm: the fresh runtime cannot be composed: %w", err), stone)
	}
	if _, err := runtime.Begin(); err != nil {
		return nil, releaseAfter(fmt.Errorf("realm: the fresh run's genesis was refused: %w", err), stone)
	}
	return &FreshRun{
		run:            request.Run,
		resident:       request.Resident,
		directory:      directory,
		executable:     measured,
		rootPackage:    resolved.rootPackage,
		realmSeal:      resolved.realmSeal,
		resolutionSeal: resolved.receiptSeal,
		launchSeal:     launchSeal,
		launchReceipt:  receipt,
		scripture:      scripture,
		runtime:        runtime,
		stone:          stone,
	}, nil
}

// requireDeclaredResident proves the resident a run would speak for holds a
// declared standing in the owned resolved world. Nothing is created before
// this answers, so a world never asks this question after reserving a carrier.
func (resolved *ResolvedPackage) requireDeclaredResident(resident spec.SelfID) error {
	view := resolved.hosted.Realm()
	if view == nil {
		return fmt.Errorf("%w: the resolved world is not readable", ErrInput)
	}
	for _, declared := range view.Realm().Genesis.Residents {
		if declared.SelfID == resident {
			return nil
		}
	}
	return fmt.Errorf("%w: resident %q has no declared standing in the resolved world", ErrIdentity, resident)
}

// CarrierExpectation names what a caller already believes about an existing
// carrier before it is checked: the package and world identities, the run, the
// resident and the executable.
type CarrierExpectation struct {
	RootPackage spec.Hash
	Realm       spec.Hash
	Run         spec.RunID
	Resident    spec.SelfID
	Executable  spec.Hash
}

// ValidateCarrier reads an existing carrier and proves it belongs to this
// exact resolution before any journal is opened. It writes nothing and creates
// nothing: a missing, tampered or mismatched receipt refuses the provenance
// claim rather than repairing it.
func (resolved *ResolvedPackage) ValidateCarrier(directory string, want CarrierExpectation) error {
	if resolved == nil || resolved.hosted == nil {
		return fmt.Errorf("%w: no resolved package was supplied", ErrInput)
	}
	if directory == "" {
		return fmt.Errorf("%w: validating a carrier needs its directory", ErrInput)
	}
	expected, err := sanitizeHash("expected executable", string(want.Executable))
	if err != nil {
		return err
	}
	expectedRoot, err := sanitizeHash("expected root package", string(want.RootPackage))
	if err != nil {
		return err
	}
	expectedRealm, err := sanitizeHash("expected final realm", string(want.Realm))
	if err != nil {
		return err
	}
	if expectedRoot != resolved.rootPackage {
		return fmt.Errorf("%w: the carrier is bound to package %s where the caller expects %s",
			ErrIdentity, resolved.rootPackage, expectedRoot)
	}
	if expectedRealm != resolved.realmSeal {
		return fmt.Errorf("%w: the carrier is bound to Realm %s where the caller expects %s",
			ErrIdentity, resolved.realmSeal, expectedRealm)
	}
	if want.Run == "" || want.Resident == "" {
		return fmt.Errorf("%w: validating a carrier needs its run and resident", ErrInput)
	}
	if err := resolved.requireDeclaredResident(want.Resident); err != nil {
		return err
	}

	receiptRaw, err := readCarrierFile(filepath.Join(directory, CarrierReceiptFile), limitStatementBytes, "launch receipt")
	if err != nil {
		return err
	}
	tree, err := decodeBoundedJSON(receiptRaw, limitStatementBytes, "launch receipt")
	if err != nil {
		return err
	}
	object, err := requireObject(tree, "launch receipt")
	if err != nil {
		return err
	}
	if err := requireExactKeys(object, "launch receipt", "format", "resolution", "resolution_sha256",
		"resident", "run", "scripture_sha256", "executable_sha256"); err != nil {
		return err
	}
	format, err := requireString(object, "launch receipt", "format")
	if err != nil {
		return err
	}
	if format != FreshRunFormat {
		return fmt.Errorf("%w: launch receipt format %q is not %q", ErrIdentity, format, FreshRunFormat)
	}
	declaredRun, err := requireString(object, "launch receipt", "run")
	if err != nil {
		return err
	}
	if declaredRun != string(want.Run) {
		return fmt.Errorf("%w: the carrier records run %q where the caller expects %q",
			ErrIdentity, declaredRun, want.Run)
	}
	declaredResident, err := requireString(object, "launch receipt", "resident")
	if err != nil {
		return err
	}
	if declaredResident != string(want.Resident) {
		return fmt.Errorf("%w: the carrier records resident %q where the caller expects %q",
			ErrIdentity, declaredResident, want.Resident)
	}
	declaredExecutable, err := requireString(object, "launch receipt", "executable_sha256")
	if err != nil {
		return err
	}
	if declaredExecutable != string(expected) {
		return fmt.Errorf("%w: the carrier records executable %s where the caller pins %s",
			ErrIdentity, declaredExecutable, expected)
	}
	// The pin and the recorded digest are both strings until the file this
	// process is actually running from is measured. A different consumer under
	// the original pin therefore cannot claim the carrier: the measurement,
	// not the caller's copy of it, is what binds the carrier to an executable.
	measured, err := measureExecutable()
	if err != nil {
		return fmt.Errorf("%w: the running executable cannot be measured: %w", ErrIdentity, err)
	}
	if declaredExecutable != string(measured) {
		return fmt.Errorf("%w: the running executable is %s where the carrier records %s",
			ErrIdentity, measured, declaredExecutable)
	}

	// The embedded resolution receipt must be this resolution's own receipt,
	// byte for byte, after canonical rendering.
	resolutionValue, err := requireMember(object, "launch receipt", "resolution")
	if err != nil {
		return err
	}
	resolutionCanonical, err := canonicalJSON(resolutionValue)
	if err != nil {
		return err
	}
	if !bytesEqual(resolutionCanonical, resolved.receipt) {
		return fmt.Errorf("%w: the carrier's resolution receipt is not this resolution's receipt", ErrIdentity)
	}
	declaredResolutionSHA, err := requireString(object, "launch receipt", "resolution_sha256")
	if err != nil {
		return err
	}
	if declaredResolutionSHA != string(resolved.receiptSeal) {
		return fmt.Errorf("%w: the carrier records resolution receipt %s where this resolution seals %s",
			ErrIdentity, declaredResolutionSHA, resolved.receiptSeal)
	}

	// The realm on the carrier must be the exact scripture this resolution
	// admitted.
	scriptureRaw, err := readCarrierFile(filepath.Join(directory, CarrierRealmFile), limitRealmBytes, "carrier scripture")
	if err != nil {
		return err
	}
	if !bytesEqual(scriptureRaw, resolved.scripture) {
		return fmt.Errorf("%w: the carrier's %s is not the scripture this resolution admitted",
			ErrIdentity, CarrierRealmFile)
	}
	declaredScriptureSHA, err := requireString(object, "launch receipt", "scripture_sha256")
	if err != nil {
		return err
	}
	if declaredScriptureSHA != string(spec.DigestOf(scriptureRaw)) {
		return fmt.Errorf("%w: the carrier's %s does not match its recorded scripture digest",
			ErrIdentity, CarrierRealmFile)
	}
	return nil
}

// launchReceipt renders the canonical launch receipt for this resolution.
func (resolved *ResolvedPackage) launchReceipt(
	run spec.RunID,
	resident spec.SelfID,
	executable spec.Hash,
) (map[string]any, error) {
	resolution, err := decodeBoundedJSON(resolved.receipt, limitStatementBytes, "resolution receipt")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"format":            FreshRunFormat,
		"resolution":        resolution,
		"resolution_sha256": string(resolved.receiptSeal),
		"scripture_sha256":  string(spec.DigestOf(resolved.scripture)),
		"executable_sha256": string(executable),
		"run":               string(run),
		"resident":          string(resident),
	}, nil
}

// readCarrierFile reads one carrier file under a bound, refusing a directory or
// an over-sized buffer rather than streaming it into memory.
func readCarrierFile(path string, limit int, what string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: the carrier's %s cannot be read: %w", ErrIdentity, path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: the carrier's %s is not a regular file", ErrIdentity, path)
	}
	if info.Size() > int64(limit) {
		return nil, fmt.Errorf("%w: the carrier's %s is %d bytes, over the %d-byte ceiling",
			ErrLimit, path, info.Size(), limit)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: the carrier's %s cannot be read: %w", ErrIdentity, path, err)
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("%w: the carrier's %s grew past the %d-byte ceiling while being read",
			ErrLimit, what, limit)
	}
	return raw, nil
}

// measureExecutable hashes the running executable's bytes as they lie on disk,
// streaming rather than reading the whole image into memory.
func measureExecutable() (spec.Hash, error) {
	path, err := executablePath()
	if err != nil {
		return "", err
	}
	image, err := executableOpen(path)
	if err != nil {
		return "", err
	}
	return measureImage(image)
}

// measureImage measures one image: it hashes at most one byte past the streamed
// ceiling, closes the reader exactly once, and reports every independent
// failure it found - an unreadable stream, an image over the ceiling, and a
// reader that would not close. No digest is answered when any of them occurred,
// and no cause is dropped in favour of another: a caller must hear that the
// stream failed to read and that it failed to close, not whichever happened to
// be checked first.
func measureImage(image io.ReadCloser) (spec.Hash, error) {
	hasher := sha256.New()
	// One byte past the ceiling is read on purpose: a stream that stopped at
	// the ceiling could not tell an image of exactly the ceiling from a larger
	// one, and the larger one must refuse.
	written, readErr := io.Copy(hasher, io.LimitReader(image, int64(limitExecutableBytes)+1))
	closeErr := image.Close()
	var failures []error
	if readErr != nil {
		failures = append(failures, fmt.Errorf("read: %w", readErr))
	}
	if written > int64(limitExecutableBytes) {
		failures = append(failures, fmt.Errorf("%w: the running executable is over the %d-byte stream ceiling",
			ErrLimit, limitExecutableBytes))
	}
	if closeErr != nil {
		failures = append(failures, fmt.Errorf("close: %w", closeErr))
	}
	if len(failures) > 0 {
		return "", errors.Join(failures...)
	}
	return spec.Hash("sha256:" + hex.EncodeToString(hasher.Sum(nil))), nil
}

// releaseAfter lets go of a stone that was acquired for a run that did not
// begin. The original failure is retained even when the release also fails.
func releaseAfter(cause error, stone *chronos.Ledger) error {
	if stone == nil {
		return cause
	}
	if err := releaseStone(stone); err != nil {
		return errors.Join(cause, fmt.Errorf("realm: the acquired stone was not released cleanly: %w", err))
	}
	return cause
}
