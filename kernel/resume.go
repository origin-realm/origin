package kernel

import (
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// ResumeRuntime raises a live runtime from a stone that already bears deeds.
// Verification replay rebuilds state against a fresh in-memory ledger; the
// surviving journal is then remounted so the next ordered phase appends to
// history instead of assuming what the previous process held in RAM.
// An empty stone is refused: that is a first beginning, not a resume.
// A verified prefix with demonstrably unfinished drivers or a required terminal
// tail is also refused. This admission check neither completes interrupted work
// nor proves completion of submitted work that was never recorded.
func ResumeRuntime(
	realm *genesis.SummonedRealm,
	run spec.RunID,
	resident spec.SelfID,
	bindings RuntimeBindings,
	stone *chronos.Ledger,
) (*Runtime, error) {
	return resumeRuntime(realm, run, resident, bindings, stone, false)
}

func resumeRuntime(
	realm *genesis.SummonedRealm,
	run spec.RunID,
	resident spec.SelfID,
	bindings RuntimeBindings,
	stone *chronos.Ledger,
	recoverTail bool,
) (*Runtime, error) {
	if realm == nil {
		return nil, errors.New("kernel: resume refuses a missing realm")
	}
	if stone == nil {
		return nil, errors.New("kernel: resume refuses a missing stone")
	}
	if stone.DeedCount() == 0 {
		return nil, errors.New("kernel: resume refuses an empty stone")
	}
	fresh, err := NewRuntime(realm, run, resident, bindings)
	if err != nil {
		return nil, err
	}
	verification, err := stone.Verify(fresh, realm.GenesisCheckpoint())
	if err != nil {
		return nil, fmt.Errorf("kernel: resume verification refused: %w", err)
	}
	if !verification.Verified() {
		if !recoverTail || verification.Divergence.Aspect != chronos.AspectCause || !stone.HasTailRecoveryWriter() {
			return nil, fmt.Errorf("kernel: resume history diverged: %w", verification.Divergence)
		}
		verification, err = fresh.recoverUnansweredTail(stone, verification)
		if err != nil {
			return nil, fmt.Errorf("kernel: resume tail recovery refused: %w", err)
		}
	} else {
		if err := fresh.requireResumeMomentAdmission(); err != nil {
			return nil, err
		}
		if recoverTail && stone.HasWritableAnchoredJournal() {
			// A complete verse might have reached disk before the previous
			// writer could sync it. Fence it before admitting a new writer.
			if err := stone.Sync(); err != nil {
				return nil, fmt.Errorf("kernel: resume journal durability: %w", err)
			}
		}
	}
	if err := adoptPersistentStone(fresh, stone, verification); err != nil {
		return nil, err
	}
	return fresh, nil
}

// requireResumeMomentAdmission inspects only the private verified replay, before
// it acquires the surviving journal. A recorded stop is a complete stopped run,
// even when the stop prevented later declared drivers from executing.
func (r *Runtime) requireResumeMomentAdmission() error {
	if r.failed != nil || r.kernel.runSealed() {
		return nil
	}
	var earliest spec.WorldMoment
	var incomplete *replayDriverBatch
	for moment, batch := range r.replayDrivers {
		if batch.cursor != len(batch.order) && (incomplete == nil || moment < earliest) {
			earliest, incomplete = moment, batch
		}
	}
	if incomplete != nil {
		return fmt.Errorf("kernel: resume refuses incomplete moment %d: %d declared driver prayers remain unrecorded",
			earliest, len(incomplete.order)-incomplete.cursor)
	}
	head, present := r.kernel.stone.HeadDeed()
	if !present || head.Event.Type == "administration.genesis" {
		return nil
	}
	// Probe the last started moment without committing. On either refusal the
	// rebuilt runtime is discarded; no terminal or error is synthesized on disk.
	if err := r.stageTerminal(head.Event.WorldTime); err != nil {
		return fmt.Errorf("kernel: resume refuses incomplete moment %d: terminal evaluation failed: %w", head.Event.WorldTime, err)
	}
	if r.pending != nil {
		return fmt.Errorf("kernel: resume refuses incomplete moment %d: required terminal remains unrecorded", head.Event.WorldTime)
	}
	return nil
}

func adoptPersistentStone(live *Runtime, raised *chronos.Ledger, verification *chronos.Verification) error {
	live.seal.Lock()
	defer live.seal.Unlock()
	if !live.replay {
		return errors.New("kernel: resume remounts only a verified replay")
	}
	if live.kernel.genesis.EventID == "" {
		return errors.New("kernel: resume remounts only a consecrated kernel")
	}
	return raised.AdoptVerified(verification, func() error {
		if err := raised.VerifyReceipt(live.kernel.genesis); err != nil {
			return fmt.Errorf("kernel: surviving stone refused the rebuilt genesis receipt: %w", err)
		}
		// RemountReceipts does not re-prove later receipts. Verification replay
		// already rebuilt every fact; this join is how the next inscription
		// appends to the journal that survived the process.
		if err := live.kernel.state.RemountReceipts(raised); err != nil {
			return err
		}
		// The remount must not keep the transient replay ledger alive
		// through its derived history index.
		live.kernel.historyMu.Lock()
		live.kernel.stone = raised
		live.kernel.history = historyIndex{}
		live.kernel.historyMu.Unlock()
		live.preparedMemory = nil
		live.kernel.stone.MountReferee(kernelReferee{realm: live.realm, state: live.kernel.state})
		live.replay = false
		return nil
	})
}
