package kernel

import (
	"errors"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// ManagedReceiptRead is detached native evidence for an existing managed run.
// It exposes no writer token, journal descriptor or mutation methods.
type ManagedReceiptRead struct {
	snapshot *ManagedRun
}

// InspectManagedReceipts verifies the native run and moment records exactly
// as InspectManagedRun does, retaining every verified ACK for receipt lookup.
// No history is created, repaired or appended.
func InspectManagedReceipts(config ManagedRunConfig) (*ManagedReceiptRead, error) {
	snapshot, err := restoreManagedRun(config, false)
	if err != nil {
		return nil, err
	}
	return &ManagedReceiptRead{snapshot: snapshot}, nil
}

func (read *ManagedReceiptRead) State() ManagedMomentState {
	return read.snapshot.State()
}

// VerifiedHistory provides pages and anchors from this exact detached native
// replay. The runtime that proved it remains private to the read view.
func (read *ManagedReceiptRead) VerifiedHistory() (*VerifiedJournalHistory, error) {
	if read == nil || read.snapshot == nil {
		return nil, ErrManagedMomentHeld
	}
	snapshot := read.snapshot
	proof := snapshot.verification
	if !snapshot.stone.IsDetachedJournal() || proof == nil || !proof.Verified() || proof.Deeds != snapshot.stone.DeedCount() {
		return nil, ErrManagedMomentHeld
	}
	return &VerifiedJournalHistory{replay: snapshot.runtime, stone: snapshot.stone}, nil
}

// VerifyAnchor compares all three fields with the replay-verified journal
// bytes, including for an anchor before the current native head.
func (read *ManagedReceiptRead) VerifyAnchor(anchor chronos.PrefixAnchor) error {
	actual, err := read.snapshot.stone.PrefixAnchor(anchor.Position)
	if err != nil {
		return err
	}
	if actual != anchor {
		return errors.New("kernel: anchor binds different native journal evidence")
	}
	return nil
}

// VerifiedMomentCut returns a detached cut only if the matching durable ACK
// survived replay and its physical journal anchor is still verifiable.
func (read *ManagedReceiptRead) VerifiedMomentCut(id spec.Hash) (ManagedMomentCut, error) {
	cut, ok := read.snapshot.settled[id]
	if !ok {
		return ManagedMomentCut{}, ErrManagedMomentHeld
	}
	if err := read.VerifyAnchor(cut.Anchor); err != nil {
		return ManagedMomentCut{}, errors.Join(ErrManagedMomentHeld, err)
	}
	return cloneManagedCut(cut), nil
}
