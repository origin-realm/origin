package kernel

import (
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// ReadAcknowledgedHistoryPage lets a trusted managed host project the same
// bounded history as a detached verifier. An open or ambiguous moment is not
// public evidence, even if some of its native deeds have reached the file.
func (r *ManagedRun) ReadAcknowledgedHistoryPage(request HistoryPageRequest) (HistoryPage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed || r.state.Open != nil {
		return HistoryPage{}, ErrManagedMomentHeld
	}
	return r.runtime.ReadHistoryPage(request)
}

// AcknowledgedPrefixAnchor returns the physical cursor for a settled position.
func (r *ManagedRun) AcknowledgedPrefixAnchor(position spec.LedgerPosition) (chronos.PrefixAnchor, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed || r.state.Open != nil || position > r.state.Head.Position {
		return chronos.PrefixAnchor{}, ErrManagedMomentHeld
	}
	return r.stone.PrefixAnchor(position)
}
