package kernel

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// Descend opens a descendant run of this one, from the aion's declared
// genesis checkpoint. The parent's ledger is immutable and is never passed
// down; the child is a fresh authority whose genesis names its parentage.
// The loop disposition's caller uses this seam: parent run, reset event,
// and checkpoint are the child's whole inheritance.
func (r *Runtime) Descend(childRun spec.RunID, resetEvent spec.EventID, resident spec.SelfID) (*Runtime, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if _, err := r.validateDescent(childRun, resetEvent); err != nil {
		return nil, err
	}
	child, err := NewRuntime(r.realm, childRun, resident, r.bindings)
	if err != nil {
		return nil, err
	}
	child.lineage = &runtimeLineage{parentRun: r.run, resetBy: resetEvent}
	return child, nil
}

// DescendOnStone opens the descendant over the same stone the parent
// writes on — a persistent ledger the child's deeds etch alongside the
// parent's. The heal path walks here: the battle that heals forward must
// leave its whole body on one stone, not half in memory.
//
// A separate stone must bear the same verified prefix through the exact
// parent reset. A shared stone can keep extending past that earlier cut.
func (r *Runtime) DescendOnStone(childRun spec.RunID, resetEvent spec.EventID, resident spec.SelfID, stone *chronos.Ledger) (*Runtime, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.descendOnStoneLocked(childRun, resetEvent, resident, stone)
}

func (r *Runtime) descendOnStoneLocked(childRun spec.RunID, resetEvent spec.EventID, resident spec.SelfID, stone *chronos.Ledger) (*Runtime, error) {
	position, err := r.validateDescent(childRun, resetEvent)
	if err != nil {
		return nil, err
	}
	if stone == nil {
		return nil, fmt.Errorf("kernel: descendant refuses a missing stone")
	}
	if err := r.kernel.stone.MatchVerifiedDeedPrefix(stone, position); err != nil {
		return nil, fmt.Errorf("kernel: descendant target does not retain the exact parent reset prefix: %w", err)
	}
	child, err := NewRuntimeOnStone(r.realm, childRun, resident, r.bindings, stone)
	if err != nil {
		return nil, err
	}
	child.lineage = &runtimeLineage{parentRun: r.run, resetBy: resetEvent}
	return child, nil
}

// DescendForward opens the descendant on this run's own stone. The heal
// that continues a battle leaves the child's deeds beside the parent's.
func (r *Runtime) DescendForward(childRun spec.RunID, resetEvent spec.EventID, resident spec.SelfID) (*Runtime, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.descendOnStoneLocked(childRun, resetEvent, resident, r.kernel.stone)
}

// validateDescent refuses an unnamed or self run identity, and a reset
// event the parent's stone never recorded — a descendant may not claim a
// lineage the world never recorded, or any name could be stamped into a
// genesis as its parentage. The recorded event must also be an error: a
// descendant is a heal, and only a voiced failure founds one.
//
// Every unmet condition refuses and none is skipped silently:
//   - the child run is named and is not the parent
//   - the reset event is named
//   - the parent's stone is verified (a runtime fact: live-born in this
//     process, or a successful verification replay — never a field the
//     journal can set). This is checked before the event is sought, so
//     a forged error is refused as an unverified parent, not as missing
//   - the named reset is a carved error of this parent run
func (r *Runtime) validateDescent(childRun spec.RunID, resetEvent spec.EventID) (spec.LedgerPosition, error) {
	if childRun == "" || childRun == r.run {
		return 0, fmt.Errorf("kernel: descendant refuses an empty or self run identity")
	}
	if resetEvent == "" {
		return 0, fmt.Errorf("kernel: descendant refuses an unnamed reset event")
	}
	if err := r.kernel.stone.RequireVerifiedHistory(); err != nil {
		return 0, fmt.Errorf("kernel: descendant refuses an unverified parent: %w", err)
	}
	deed, err := r.kernel.stone.RecallDeed(resetEvent)
	if err != nil {
		return 0, fmt.Errorf("kernel: descendant refuses a reset event the parent's stone never recorded: %w", err)
	}
	if deed.Event.Type != "error" {
		return 0, fmt.Errorf("kernel: descendant refuses a reset event that was not an error")
	}
	if deed.Event.RunID != r.run {
		return 0, fmt.Errorf("kernel: descendant refuses a reset event from another run")
	}
	return deed.Event.LedgerPosition, nil
}
