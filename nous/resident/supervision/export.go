package supervision

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The five fixed carrier names, in the order every capture and every published
// manifest uses. The list is the same one InspectEvidence reads: a sixth name is
// not evidence this cut knows how to interpret, so it is neither read nor
// copied.
var evidenceCarriers = []string{"operations.jsonl", "world.jsonl", "calls.jsonl", "services.jsonl", "services.head"}

// The two carriers whose presence decides whether a directory is a resident
// domain at all. The remaining three are optional service carriers, and a
// missing partner is recorded as an absence rather than synthesized.
var evidenceRequired = []string{"operations.jsonl", "world.jsonl"}

const (
	// evidenceManifestFormat names the operational evidence document. It is not
	// a world, journal, authority or installation format.
	evidenceManifestFormat = "origin-resident-evidence/1"
	// evidenceManifestClaim is the constant claim every manifest carries: the
	// bundle is raw carrier evidence and confers no replay or resume right.
	evidenceManifestClaim = "raw carrier evidence; no replay or resume authority"

	evidenceCarriersDirectory = "carriers"
	evidenceManifestName      = "manifest.json"
	evidencePendingName       = ".pending-manifest.json"
)

// EvidenceExport is the committed result of one evidence publication. The
// returned value owns every byte it names and returns no carrier payload: the
// published directory is the deliverable.
type EvidenceExport struct {
	Destination            string `json:"destination"`
	ExportedFiles          int    `json:"exported_files"`
	PayloadBytes           int64  `json:"payload_bytes"`
	ManifestSHA256         string `json:"manifest_sha256"`
	PendingCleanupComplete bool   `json:"pending_cleanup_complete"`
	PendingCleanupWarning  string `json:"pending_cleanup_warning,omitempty"`
}

// carrierCapture is one fixed carrier's captured fact: the name, whether the
// source held it, and the owned bytes and digest of that exact capture.
type carrierCapture struct {
	identity os.FileInfo // from the actual open handle; not a path or a published field
	name     string
	present  bool
	bytes    []byte
	digest   string
}

// evidenceManifest is the published operational evidence document. Its field
// order is the document's order and is part of the format: presence facts and
// the literal byte counts and digests of one completed quiescent interval.
type evidenceManifest struct {
	Format   string            `json:"format"`
	Claim    string            `json:"claim"`
	Coverage []string          `json:"coverage"`
	Carriers []evidenceCarrier `json:"carriers"`
}

type evidenceCarrier struct {
	Path    string `json:"path"`
	Present bool   `json:"present"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
}

// ExportEvidence publishes the five fixed carriers of one quiescent resident
// domain into a fresh evidence directory, byte for byte.
//
// It acquires the existing custody sentinel, captures every carrier into an
// owned buffer, rechecks every fact while that custody is still held, releases
// the sentinel and only then writes the destination from the owned buffers — the
// source is never read again, so a source that advances afterwards cannot change
// what was published. Measured bytes are exactly the bytes at the end of a
// completed quiescent interval; this is not a backup, not immutable storage,
// not a resumable snapshot and not a statement about what the source does next.
//
// No provider, phase, world constructor, replay or run is reachable from here,
// and the existing sentinel is never treated as stale by a clock or a PID.
func ExportEvidence(ctx context.Context, directory, destination string, access OperatorAccess) (EvidenceExport, error) {
	return exportEvidence(ctx, directory, destination, access, exportSeams{})
}

// exportSeams carries this call's seams. Production passes the zero value: every
// nil field is the operating-system effect the export ships. The export's own
// trials pass narrow per-call replacements, so they exercise this orchestration
// rather than a helper standing beside it. Nothing is held in package state, so
// two exports in one process cannot affect each other.
type exportSeams struct {
	// beforeComparison runs under the acquired custody, after every carrier has
	// been captured and before the comparison that guards publication: it is the
	// source-change boundary.
	beforeComparison func() error
	// check replaces the sentinel check the capture runs before its release; the
	// default is the acquired sentinel's own Check.
	check func(activation *fileActivation) error
	// release replaces the sentinel release; the default is the acquired
	// sentinel's own Close.
	release func(activation *fileActivation) error
	// writeLeaf replaces the exclusive-create, full-write and close of one output
	// leaf and answers only what that leaf reached; the caller classifies it.
	writeLeaf func(path string, raw []byte) error
	// unlinkPending replaces the single pending unlink that follows the final
	// link, and answers only what that unlink reached.
	unlinkPending func(destination string) error
}

// exportEvidence is the whole door. It is private so the seams stay per-call and
// invisible to callers of ExportEvidence.
func exportEvidence(ctx context.Context, directory, destination string, access OperatorAccess, seams exportSeams) (result EvidenceExport, err error) {
	if ctx == nil || !access.TrustedOperator || !access.IncludePrivate {
		return result, fmt.Errorf("%w: evidence export requires the explicit trusted-operator private attestation", ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	source, target, err := validateEvidencePaths(directory, destination)
	if err != nil {
		return result, err
	}
	if err := requireEvidenceDomain(source); err != nil {
		return result, err
	}
	captured, err := captureEvidence(ctx, source, seams)
	if err != nil {
		return result, err
	}
	writeLeaf, unlinkPending := seams.writeLeaf, seams.unlinkPending
	if writeLeaf == nil {
		writeLeaf = writeEvidenceFile
	}
	if unlinkPending == nil {
		unlinkPending = removePending
	}
	digest, err := publishEvidence(ctx, captured, source, target, writeLeaf)
	if err != nil {
		return result, err
	}
	// Publication is complete: the linked manifest binds all five presence facts
	// and every present byte. Cleanup is housekeeping after the fact, so its
	// failure is reported in the result and cannot reverse the publication or
	// trigger a retry against this destination.
	result = EvidenceExport{Destination: target, ManifestSHA256: digest, PendingCleanupComplete: true}
	for _, carrier := range captured {
		if carrier.present {
			result.ExportedFiles++
			result.PayloadBytes += int64(len(carrier.bytes))
		}
	}
	if err := unlinkPending(target); err != nil {
		result.PendingCleanupComplete = false
		result.PendingCleanupWarning = err.Error()
	}
	return result, nil
}

// validateEvidencePaths resolves the source and destination before any custody
// or carrier read. The source must already exist as an ordinary directory, the
// destination must be absent under an existing ordinary parent, neither path may
// contain the other and no existing component of either may be a link. The
// source is never created, and a refused destination is never touched.
//
// The component and overlap checks are a local trusted-operator guard. They are
// not a defence against a hostile filesystem writer replacing paths between
// checks, and this cut makes no such claim.
func validateEvidencePaths(directory, destination string) (source, target string, err error) {
	if directory == "" || destination == "" {
		return "", "", fmt.Errorf("%w: a source directory and a destination directory are both required", ErrInvalid)
	}
	source, err = filepath.Abs(directory)
	if err != nil {
		return "", "", err
	}
	target, err = filepath.Abs(destination)
	if err != nil {
		return "", "", err
	}
	if containedIn(source, target) || containedIn(target, source) {
		return "", "", fmt.Errorf("%w: evidence destination %q overlaps its source %q", ErrConflict, target, source)
	}
	info, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("%w: evidence source %q does not exist", ErrNotFound, source)
	}
	if err != nil {
		return "", "", err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%w: evidence source %q is not an ordinary directory", ErrConflict, source)
	}
	if err := requirePlainComponents(source); err != nil {
		return "", "", err
	}
	parent := filepath.Dir(target)
	if err := requirePlainComponents(parent); err != nil {
		return "", "", err
	}
	if parentInfo, err := os.Lstat(parent); err != nil || !parentInfo.IsDir() {
		return "", "", fmt.Errorf("%w: evidence destination parent %q is not an existing ordinary directory", ErrConflict, parent)
	}
	if _, err := os.Lstat(target); err == nil {
		return "", "", fmt.Errorf("%w: evidence destination %q already exists", ErrConflict, target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	return source, target, nil
}

// requirePlainComponents refuses every existing component of a path that is not
// an ordinary directory. A symbolic link, junction or other reparse alias would
// let the same bytes answer to a second name, so the export refuses any it can
// see before it takes custody.
func requirePlainComponents(directory string) error {
	for current := directory; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
			return fmt.Errorf("%w: path component %q is not an ordinary directory", ErrConflict, current)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if filepath.Dir(current) == current {
			return nil
		}
	}
}

// containedIn answers whether inner is outer itself or lies below it. The
// comparison is textual — case-insensitive on Windows — and runs before any
// identity check that a link could mask.
func containedIn(outer, inner string) bool {
	relative, err := filepath.Rel(outer, inner)
	if err != nil {
		return false
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)))
}

// requireEvidenceDomain refuses, before custody, a directory that holds neither
// of the two carriers every resident domain must have. With both absent there is
// no resident evidence to export, and the directory is left exactly as it was
// found: no sentinel is created in it.
func requireEvidenceDomain(source string) error {
	for _, name := range evidenceRequired {
		if _, err := os.Lstat(filepath.Join(source, name)); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: carrier %q: %w", ErrConflict, name, err)
		}
	}
	return fmt.Errorf("%w: neither operations.jsonl nor world.jsonl is present in %q", ErrNotFound, source)
}

// captureEvidence reads every fixed carrier into an owned buffer under one
// acquired custody, rechecks every fact before releasing it, and answers the
// capture only when the interval held still. Any read, size, type, link, drift,
// check or release error refuses, and the caller then creates no destination.
//
// beforeComparison, when supplied, runs inside the custody between the capture
// reads and the comparison; the export's own trials use it to move the source at
// exactly that boundary. The check and release seams replace the acquired
// sentinel's own two steps for the same purpose.
func captureEvidence(ctx context.Context, source string, seams exportSeams) (captured []carrierCapture, err error) {
	activation, err := acquire(source)
	if err != nil {
		return nil, err
	}
	// The sentinel acquired here is the only one this call may remove. A
	// sentinel that changed identity under it is refused by Close, not cleaned.
	check, release := activation.Check, activation.Close
	if seams.check != nil {
		check = func() error { return seams.check(activation) }
	}
	if seams.release != nil {
		release = func() error { return seams.release(activation) }
	}
	defer func() { err = errors.Join(err, release()) }()
	for _, name := range evidenceCarriers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		capture, err := readCarrier(source, name)
		if err != nil {
			return nil, err
		}
		captured = append(captured, capture)
	}
	if err := requireResidentCarrier(captured); err != nil {
		return nil, err
	}
	if seams.beforeComparison != nil {
		if err := seams.beforeComparison(); err != nil {
			return nil, err
		}
	}
	defer func() {
		// The comparison runs while the sentinel is still held: a carrier that
		// changed, disappeared, appeared or acquired another link since its
		// capture is a conflict, not a later version to publish.
		err = errors.Join(err, recheckEvidence(ctx, source, captured, readCarrier), check())
	}()
	return captured, nil
}

// readCarrier answers one fixed carrier name in one directory. Absence is a
// recorded fact; only os.ErrNotExist means absent, and an existing empty carrier
// is present with the digest of zero bytes. A link, a directory, an unreadable
// leaf, a carrier over the bounded read limit and a carrier with any second
// directory entry refuse. The bytes are never decoded, so a torn, malformed or
// oversized-record tail is captured literally.
func readCarrier(directory, name string) (carrierCapture, error) {
	path := filepath.Join(directory, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return carrierCapture{name: name}, nil
	}
	if err != nil {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q: %w", ErrConflict, name, err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q is not an ordinary file", ErrConflict, name)
	}
	file, err := openCarrier(path)
	if errors.Is(err, os.ErrNotExist) {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q disappeared during capture", ErrConflict, name)
	}
	if err != nil {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q: %w", ErrConflict, name, err)
	}
	// The link count comes from the handle that also supplies the bytes, so the
	// carrier that was counted is the carrier that was captured. One directory
	// entry is the admitted shape; a second name anywhere on the filesystem
	// refuses, not only a second name inside the source directory.
	links, err := carrierLinkCount(file)
	if err != nil {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q: %w", ErrConflict, name, errors.Join(err, file.Close()))
	}
	if links != 1 {
		closeErr := file.Close()
		if closeErr != nil {
			return carrierCapture{}, fmt.Errorf("%w: carrier %q has %d directory entries; evidence carriers must be single-link regular files: %w", ErrConflict, name, links, closeErr)
		}
		return carrierCapture{}, fmt.Errorf("%w: carrier %q has %d directory entries; evidence carriers must be single-link regular files", ErrConflict, name, links)
	}
	// Keep the handle identity, not just the bytes. A replacement can have
	// the same name and contents. Re-check the path while this handle is
	// still open, including on the final comparison pass.
	held, statErr := file.Stat()
	if statErr != nil || !held.Mode().IsRegular() || !os.SameFile(info, held) {
		return carrierCapture{}, errors.Join(fmt.Errorf("%w: carrier %q changed while opening", ErrConflict, name), statErr, file.Close())
	}
	raw, readErr := readBoundedCarrier(file)
	current, pathErr := os.Lstat(path)
	stillNamed := pathErr == nil && os.SameFile(held, current)
	if err := errors.Join(readErr, pathErr, file.Close()); err != nil {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q: %w", ErrConflict, name, err)
	}
	if !stillNamed {
		return carrierCapture{}, fmt.Errorf("%w: carrier %q replaced during read", ErrConflict, name)
	}
	return carrierCapture{identity: held, name: name, present: true, bytes: raw, digest: evidenceDigest(raw)}, nil
}

// readBoundedCarrier reads one already-opened carrier under the same ceiling the
// existing entry reader uses, so the export admits no larger payload than the
// inspection does and holds no second reader.
func readBoundedCarrier(file *os.File) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(file, maximumJournalBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maximumJournalBytes {
		return nil, fmt.Errorf("%w: carrier exceeds %d bytes", ErrInvalid, maximumJournalBytes)
	}
	return raw, nil
}

// recheckEvidence compares every captured fact against the source as it stands
// now. Export holds the sentinel; unowned observation rechecks for a writer
// before opening the replaceable head. Neither accepts a new file at the same
// path, even if its contents happen to match.
func recheckEvidence(ctx context.Context, source string, captured []carrierCapture, read func(string, string) (carrierCapture, error)) error {
	for _, before := range captured {
		if err := ctx.Err(); err != nil {
			return err
		}
		after, err := read(source, before.name)
		if err != nil {
			return err
		}
		if after.present != before.present || (before.present && !os.SameFile(before.identity, after.identity)) || !bytes.Equal(after.bytes, before.bytes) {
			return fmt.Errorf("%w: carrier %q changed during capture", ErrConflict, before.name)
		}
	}
	return nil
}

// requireResidentCarrier refuses a capture that found neither of the two
// required carriers. It is the same refusal ExportEvidence makes before
// custody, repeated where the facts are authoritative.
func requireResidentCarrier(captured []carrierCapture) error {
	for _, carrier := range captured {
		for _, name := range evidenceRequired {
			if carrier.name == name && carrier.present {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: neither operations.jsonl nor world.jsonl is present", ErrNotFound)
}

// publishEvidence claims the destination and writes the owned capture into it.
// Only captured buffers are written and the source is never read again, so the
// published bytes describe the completed interval even when the source advanced
// while the output was written.
func publishEvidence(ctx context.Context, captured []carrierCapture, source, destination string, writeLeaf func(path string, raw []byte) error) (digest string, err error) {
	if err := claimDestination(destination, source); err != nil {
		return "", err
	}
	pending, err := writeBundle(ctx, captured, destination, writeLeaf)
	if err != nil {
		return "", err
	}
	if err := readBackBundle(captured, destination, pending); err != nil {
		return "", err
	}
	if err := linkManifest(destination); err != nil {
		return "", err
	}
	return evidenceDigest(pending), nil
}

// claimDestination takes the output with one exclusive mkdir and rechecks the
// claimed directory: an existing path is never adopted, repaired or replaced,
// and the fresh directory and the source are compared by identity in both
// directions, so a link inserted between validation and use cannot put the
// output inside the domain or the domain inside the output.
func claimDestination(destination, source string) error {
	if err := os.Mkdir(destination, 0700); err != nil {
		return fmt.Errorf("%w: evidence destination %q: %w", ErrConflict, destination, err)
	}
	claimed, err := os.Stat(destination)
	if err != nil {
		return err
	}
	if !os.SameFile(claimed, claimed) {
		return fmt.Errorf("%w: cannot establish filesystem identity for %q", ErrConflict, destination)
	}
	origin, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !os.SameFile(origin, origin) {
		return fmt.Errorf("%w: cannot establish filesystem identity for %q", ErrConflict, source)
	}
	if err := requireOutsideDirectory(claimed, source); err != nil {
		return err
	}
	return requireOutsideDirectory(origin, destination)
}

// requireOutsideDirectory refuses when candidate itself, or any existing
// component of its path, answers to the identity of the directory the caller has
// already claimed. Identity is compared after the components exist, so a link
// the path spelling does not show is still refused.
func requireOutsideDirectory(claimed os.FileInfo, candidate string) error {
	for path := candidate; ; path = filepath.Dir(path) {
		info, err := os.Stat(path)
		if err == nil && os.SameFile(claimed, info) {
			return fmt.Errorf("%w: %q and %q are the same directory or one contains the other", ErrConflict, candidate, path)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if filepath.Dir(path) == path {
			return nil
		}
	}
}

// writeBundle writes the owned capture and the pending manifest into the
// claimed directory through the given leaf writer. Every leaf is created
// exclusively, written whole and closed with its error checked; nothing is
// deleted on failure, so a refused export leaves the partial directory for
// inspection. The writer's own cause is preserved beside the classification.
func writeBundle(ctx context.Context, captured []carrierCapture, destination string, writeLeaf func(path string, raw []byte) error) (pending []byte, err error) {
	carriers := filepath.Join(destination, evidenceCarriersDirectory)
	if err := os.Mkdir(carriers, 0700); err != nil {
		return nil, fmt.Errorf("%w: %q: %w", ErrConflict, evidenceCarriersDirectory, err)
	}
	for _, carrier := range captured {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !carrier.present {
			continue
		}
		if err := writeLeaf(filepath.Join(carriers, carrier.name), carrier.bytes); err != nil {
			return nil, fmt.Errorf("%w: %q: %w", ErrConflict, carrier.name, err)
		}
	}
	manifest, err := evidenceManifestBytes(captured)
	if err != nil {
		return nil, err
	}
	if err := writeLeaf(filepath.Join(destination, evidencePendingName), manifest); err != nil {
		return nil, fmt.Errorf("%w: %q: %w", ErrConflict, evidencePendingName, err)
	}
	return manifest, nil
}

// writeEvidenceFile creates one output leaf exclusively and hands it to the
// shared finisher. An existing leaf is never replaced.
func writeEvidenceFile(path string, raw []byte) error {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return finishEvidenceLeaf(file, raw)
}

// evidenceLeaf is one opened output leaf: the two effects whose every cause the
// export must keep, and nothing else.
type evidenceLeaf interface {
	io.Writer
	io.Closer
}

// finishEvidenceLeaf writes one opened leaf whole and closes it, joining the
// write and the close so neither cause is lost. It is the single place the
// export turns a leaf's two effects into one error, so a real os.File and a
// controlled failing leaf are finished by the same production code. A write
// that takes fewer bytes than offered is a refusal even when it reports no
// error of its own.
func finishEvidenceLeaf(leaf evidenceLeaf, raw []byte) error {
	written, writeErr := leaf.Write(raw)
	if writeErr == nil && written != len(raw) {
		writeErr = io.ErrShortWrite
	}
	return errors.Join(writeErr, leaf.Close())
}

// evidenceManifestBytes renders the fixed evidence document from the captured
// literal bytes. Counts and digests are derived from the capture; nothing is
// inferred by parsing a carrier back, and presence is recorded, never invented.
func evidenceManifestBytes(captured []carrierCapture) ([]byte, error) {
	document := evidenceManifest{
		Format:   evidenceManifestFormat,
		Claim:    evidenceManifestClaim,
		Coverage: append([]string{}, evidenceCarriers...),
		Carriers: make([]evidenceCarrier, 0, len(captured)),
	}
	for _, carrier := range captured {
		entry := evidenceCarrier{Path: carrier.name, Bytes: len(carrier.bytes)}
		if carrier.present {
			entry.Present, entry.SHA256 = true, carrier.digest
		}
		document.Carriers = append(document.Carriers, entry)
	}
	raw, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// readBackBundle independently rereads the written bundle from the filesystem
// and requires the exact file set and every literal byte that was written. It is
// the export's only proof that the published directory is the capture, so it
// compares bytes instead of trusting the writes it just made. A damaged,
// shortened, added or missing leaf refuses before publication.
func readBackBundle(captured []carrierCapture, destination string, pending []byte) error {
	expected := map[string][]byte{}
	for _, carrier := range captured {
		if carrier.present {
			expected[carrier.name] = carrier.bytes
		}
	}
	entries, err := os.ReadDir(destination)
	if err != nil {
		return err
	}
	// Before publication the bundle holds exactly the carriers directory and the
	// pending manifest: no placeholder, no extra file, no absent-carrier stub.
	if len(entries) != 2 {
		return fmt.Errorf("%w: evidence destination %q holds %d entries before publication", ErrConflict, destination, len(entries))
	}
	found := map[string]bool{}
	for _, entry := range entries {
		found[entry.Name()] = true
	}
	if !found[evidenceCarriersDirectory] || !found[evidencePendingName] {
		return fmt.Errorf("%w: evidence destination %q is missing the carriers or the pending manifest", ErrConflict, destination)
	}
	published, err := os.ReadDir(filepath.Join(destination, evidenceCarriersDirectory))
	if err != nil {
		return err
	}
	if len(published) != len(expected) {
		return fmt.Errorf("%w: evidence destination holds %d carriers, capture holds %d", ErrConflict, len(published), len(expected))
	}
	for _, entry := range published {
		capturedBytes, ok := expected[entry.Name()]
		if !ok || !entry.Type().IsRegular() {
			return fmt.Errorf("%w: evidence destination holds an unexpected carrier %q", ErrConflict, entry.Name())
		}
		written, err := os.ReadFile(filepath.Join(destination, evidenceCarriersDirectory, entry.Name()))
		if err != nil {
			return err
		}
		if !bytes.Equal(written, capturedBytes) {
			return fmt.Errorf("%w: published carrier %q differs from the captured bytes", ErrConflict, entry.Name())
		}
	}
	readPending, err := os.ReadFile(filepath.Join(destination, evidencePendingName))
	if err != nil {
		return err
	}
	if !bytes.Equal(readPending, pending) {
		return fmt.Errorf("%w: published pending manifest differs from the rendered manifest", ErrConflict)
	}
	return nil
}

// linkManifest publishes the pending manifest under its final name with one
// no-clobber link. Publication binds all five presence facts and every present
// byte at once: a destination without this leaf is an incomplete bundle, and an
// existing leaf is never replaced.
func linkManifest(destination string) error {
	if err := os.Link(filepath.Join(destination, evidencePendingName), filepath.Join(destination, evidenceManifestName)); err != nil {
		return fmt.Errorf("%w: publishing the evidence manifest: %w", ErrConflict, err)
	}
	return nil
}

// removePending unlinks the owned pending metadata exactly once. The caller
// treats a failure as housekeeping: the final manifest is already linked, so
// nothing here rolls back, retries or deletes evidence.
func removePending(destination string) error {
	return os.Remove(filepath.Join(destination, evidencePendingName))
}

// evidenceDigest is the lowercase hexadecimal SHA-256 of the exact bytes, the
// same spelling the frozen compatibility manifest and FileEvidence use.
func evidenceDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
