package main

// This file is the whole verification: choose the aion, raise the stone
// read-only, hand both to the pieces that already know how to replay, and
// render the answer. Nothing here re-judges a comparison, repairs a journal,
// or invents a golden value.
//
// The read-only inspection supplies the detached history and the physical
// byte count and hash from its input. Verification uses that detached history.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

type verifyOptions struct {
	terminal  *terminalExpectation
	prefix    *prefixExpectation
	retainCut bool
}

// verify raises the ledger at ledgerPath read-only, re-executes its history
// against a fresh runtime summoned from the aion in aionDir, and publishes the
// answer as one JSON record on report.
//
// Replay divergence and an expectation mismatch both publish a report,
// with exit codes 3 and 4 respectively.
func verify(aionDir, ledgerPath, runID, resident string, options verifyOptions, report io.Writer) (int, error) {
	summoned, entry, err := summonRegistered(aionDir)
	if err != nil {
		return 1, err
	}
	if runID == "" {
		runID = string(entry.run)
	}
	if resident == "" {
		resident = string(entry.resident)
	}

	raised, supplied, err := chronos.InspectJournalWithEvidence(ledgerPath)
	if err != nil {
		// Keep the input-open diagnostic across the journal ownership backends.
		if pathErr, ok := err.(*os.PathError); ok &&
			(pathErr.Op == "open" || pathErr.Op == "own journal") &&
			(errors.Is(pathErr, os.ErrNotExist) || errors.Is(pathErr, os.ErrPermission)) {
			cause := &os.PathError{Op: "open", Path: pathErr.Path, Err: pathErr.Err}
			return 1, fmt.Errorf("the evidence cannot be read: %w", cause)
		}
		return 1, err
	}

	// The replay runtime must be fresh. A replay run against the runtime that
	// made the history would compare a world against itself, which is the most
	// comfortable possible failure; NewRuntime summons a new one every time.
	fresh, err := kernel.NewRuntime(summoned, spec.RunID(runID), spec.SelfID(resident), entry.bindings(summoned))
	if err != nil {
		return 1, err
	}
	verification, err := raised.Verify(fresh, summoned.GenesisCheckpoint())
	if err != nil {
		return 1, err
	}

	record := verificationReport{
		Aion: summoned.Realm().Identity.AionID, ContentHash: summoned.ContentHash(),
		Ledger: ledgerPath, Run: spec.RunID(runID), Resident: spec.SelfID(resident),
		Evidence: evidenceReport{Bytes: supplied.Bytes, SHA256: supplied.SHA256, Completeness: completenessUnknown},
		Deeds:    verification.Deeds, Checkpoints: verification.Checkpoints, Draws: verification.Draws,
		DiscardedBytes: raised.Discarded(), RecoveredFragments: raised.Recovered(),
		Verified: verification.Verified(),
	}
	if divergence := verification.Divergence; divergence != nil {
		record.Divergence = &divergenceReport{
			Position: divergence.Position, Event: divergence.Event, Aspect: divergence.Aspect,
			Detail: divergence.Detail, Carved: divergence.Carved, Recomputed: divergence.Recomputed,
		}
	}
	if options.terminal != nil && record.Verified {
		record.TerminalExpectation, err = options.terminal.compare(raised, verification.Deeds)
		if err != nil {
			return 1, err
		}
	}
	if record.Verified && (options.retainCut || options.prefix != nil) {
		if err := record.retainCut(raised, options.prefix); err != nil {
			return 1, err
		}
	}
	if err := writeJSON(report, record); err != nil {
		return 1, err
	}
	if divergence := verification.Divergence; divergence != nil {
		return 3, divergence
	}
	if terminal := record.TerminalExpectation; terminal != nil {
		switch terminal.Status {
		case terminalCountMismatch:
			return 4, errors.New("the replayed deed count differs from the expected terminal")
		case terminalHistoryMismatch:
			return 4, errors.New("the replayed history seal differs from the expected terminal")
		}
	}
	if prefix := record.PrefixExpectation; prefix != nil {
		switch prefix.Status {
		case prefixTooShort:
			return 4, errors.New("the replayed history has fewer deeds than the expected prefix")
		case prefixHistoryMismatch:
			return 4, errors.New("the replayed history seal differs from the expected prefix")
		}
	}
	return 0, nil
}

// summonRegistered resolves the aion named by aionDir through this binary's
// registry and summons it under the registered host.
//
// The registry is keyed by the aion's declared identity, so the lookup reads
// the scripture's own name for itself — a peek, not a second gate. The
// summoning below remains the only admission: a scripture whose seal does not
// match its content, or that this build cannot honour, is refused there.
func summonRegistered(aionDir string) (*genesis.SummonedRealm, implementation, error) {
	scripture, err := os.ReadFile(filepath.Join(aionDir, "aion.json"))
	if err != nil {
		return nil, implementation{}, fmt.Errorf("the scripture cannot be read: %w", err)
	}
	declared, err := spec.DecodeRealm(scripture)
	if err != nil {
		return nil, implementation{}, fmt.Errorf("the aion cannot be read: %w", err)
	}
	entry, registered := registry[declared.Identity.AionID]
	if !registered {
		return nil, implementation{}, fmt.Errorf(
			"no implementation for aion %q is registered in this binary; it carries %s",
			declared.Identity.AionID, registeredList())
	}
	host, err := entry.host()
	if err != nil {
		return nil, implementation{}, fmt.Errorf("the host registry for %s is invalid: %w", entry.name, err)
	}
	summoned, err := genesis.SummonRealm(scripture, host)
	if err != nil {
		return nil, implementation{}, fmt.Errorf("the aion refused to be summoned: %w", err)
	}
	return summoned, entry, nil
}

// verificationReport records the inspection, the replay's own verdict and
// counts, and any requested comparison or cut from a successful replay.
type verificationReport struct {
	// Aion and ContentHash name the scripture the replay ran under; Ledger,
	// Run, and Resident name the evidence and the standing it was carved in.
	Aion        spec.RealmID `json:"aion"`
	ContentHash spec.Hash    `json:"content_hash"`
	Ledger      string       `json:"ledger"`
	Run         spec.RunID   `json:"run"`
	Resident    spec.SelfID  `json:"resident"`

	// Deeds, Checkpoints, and Draws are what the replay compared and found
	// equal before it stopped — all of the stone's history when Verified.
	Deeds       int `json:"deeds"`
	Checkpoints int `json:"checkpoints"`
	Draws       int `json:"draws"`

	// Evidence names the bytes this record answers for.
	Evidence evidenceReport `json:"evidence"`

	// DiscardedBytes and RecoveredFragments are retained from the record's
	// earlier shape and are always zero: a raise that would have set bytes
	// aside is refused outright, so no record is ever published for a stone
	// whose tail was struck or skipped. They stay so a reader of an old record
	// and a new one compares like with like, and so this one still says the
	// verifier set nothing aside.
	DiscardedBytes     int64 `json:"discarded_bytes"`
	RecoveredFragments int   `json:"recovered_fragments"`

	// Verified is the replay's own verdict. Divergence is present exactly when
	// it is false, and names the first place the two histories parted.
	Verified   bool              `json:"verified"`
	Divergence *divergenceReport `json:"divergence,omitempty"`

	TerminalExpectation *terminalComparison `json:"terminal_expectation,omitempty"`
	PrefixExpectation   *prefixComparison   `json:"prefix_expectation,omitempty"`
	RetainedCut         string              `json:"retained_cut,omitempty"`
}

// evidenceReport names the stone this record answers for: how many bytes it
// held, their hash, and how much of the history that hash proves.
type evidenceReport struct {
	// Bytes and SHA256 identify the physical input parsed during inspection.
	Bytes  int64     `json:"bytes"`
	SHA256 spec.Hash `json:"sha256"`

	// Completeness is the honest answer to the question Bytes and SHA256
	// invite. It is always completenessUnknown.
	Completeness string `json:"completeness"`
}

// completenessUnknown is the only completeness this command can report, and
// saying so is the point of the field.
//
// A history that re-executes identically is consistent with its own scripture:
// every deed the stone holds is the deed the world computes. Nothing in the
// file says the stone holds every deed the world ever carved. A stone cut
// cleanly at a verse boundary replays without a single divergence and is
// indistinguishable, from the file alone, from a run that simply stopped
// there. The optional terminal comparison checks a caller's expectation.
// Its authority and the completeness of the original history depend on the
// provenance of that expectation.
const completenessUnknown = "unknown without a trusted expected endpoint"

// divergenceReport renders the first disagreement a replay found: where, in
// which deed, in what aspect, and what the two sides held.
type divergenceReport struct {
	Position   spec.LedgerPosition `json:"position"`
	Event      spec.EventID        `json:"event"`
	Aspect     string              `json:"aspect"`
	Detail     string              `json:"detail"`
	Carved     string              `json:"carved"`
	Recomputed string              `json:"recomputed"`
}

// writeJSON writes one record and answers whether the sink took it whole.
// Fprintln answers the count it wrote and no error for a short write, so the
// count is compared against the record here rather than trusted.
func writeJSON(destination io.Writer, record verificationReport) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	line := string(raw)
	written, err := fmt.Fprintln(destination, line)
	if err != nil {
		return fmt.Errorf("write report: %d of %d bytes taken: %w", written, len(line)+1, err)
	}
	if expected := len(line) + 1; written != expected {
		return fmt.Errorf("write report: %w: %d of %d bytes taken", io.ErrShortWrite, written, expected)
	}
	return nil
}
