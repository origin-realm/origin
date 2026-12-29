package kernel

import (
	"errors"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// ReadHistoryDeedWithError returns an owned deed by event ID, or the reason
// history could not serve it. It reads the runtime's mounted ledger, which
// can contain deeds from multiple runs.
func (r *Runtime) ReadHistoryDeedWithError(event spec.EventID) (chronos.AionDecree, error) {
	return readHistoryDeed(r, func(stone *chronos.Ledger) (chronos.AionDecree, error) {
		return stone.RecallDeed(event)
	})
}

// ReadHistoryDeedPercept reads one owned percept with the same history gates
// as ReadHistoryDeedWithError. It does not interpret the recipient's delivery.
func (r *Runtime) ReadHistoryDeedPercept(event spec.EventID, self spec.SelfID) (chronos.DeedPercept, error) {
	return readHistoryDeed(r, func(stone *chronos.Ledger) (chronos.DeedPercept, error) {
		return stone.RecallDeedPercept(event, self)
	})
}

func readHistoryDeed[T any](r *Runtime, read func(*chronos.Ledger) (T, error)) (T, error) {
	var zero T
	if r == nil {
		return zero, errors.New("kernel: a void runtime keeps no history deed")
	}
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return zero, err
	}
	return read(r.kernel.stone)
}
