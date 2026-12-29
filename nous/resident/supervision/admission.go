package supervision

import (
	"encoding/json"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// A terminal release is not a missing admission. Compare the owned copy at
// its original acquisition, without reopening the lease in the subject store.
func leaseAtAdmission(lease spec.IncarnationLease, terminal chronos.AionDecree) (spec.IncarnationLease, error) {
	var payload struct {
		Released spec.LeaseID `json:"released_lease_id"`
	}
	event := terminal.Event
	if lease.State != spec.LeaseReleased || lease.Sanctify() != nil ||
		lease.ReleasedBy == nil || *lease.ReleasedBy != event.EventID ||
		lease.ReleasedAt == nil || *lease.ReleasedAt != event.LedgerPosition ||
		event.LedgerPosition <= lease.AcquiredAt || event.Type != "terminal" ||
		json.Unmarshal(event.Payload, &payload) != nil || payload.Released != lease.LeaseID {
		return spec.IncarnationLease{}, ErrConflict
	}
	lease.State, lease.ReleasedBy, lease.ReleasedAt = spec.LeaseActive, nil, nil
	return lease, nil
}

func admissionCorrespondence(decision spec.AdmissionDecision, incarnation spec.Incarnation, lease spec.IncarnationLease, config Config, mode spec.MemoryAdmissionMode, aion spec.RealmID, position spec.LedgerPosition) error {
	if !decision.Accepted || decision.Reason != "" || decision.RequestID != config.AdmissionID || decision.AdmissionEventID == "" || decision.DestinationIncarnation == nil || decision.Lease == nil || decision.MindEpochID == nil || *decision.MindEpochID == "" {
		return ErrConflict
	}
	if mode == spec.MemoryReject || (mode != spec.MemorySeal && mode != spec.MemoryAdmit) || decision.ImportedMemorySealed != (mode == spec.MemorySeal) {
		return ErrMemoryPolicy
	}
	if mode == spec.MemoryAdmit && *decision.MindEpochID != config.Ark.MemoryLineage.MindEpochID {
		return ErrMemoryPolicy
	}
	if incarnation.Sanctify() != nil || lease.Sanctify() != nil || position == 0 || lease.AcquiredAt != position || incarnation.CreatedBy != decision.AdmissionEventID || lease.AcquiredBy != decision.AdmissionEventID || incarnation.MindEpochID != *decision.MindEpochID || incarnation.SelfID != config.Ark.SelfID || incarnation.AionID != aion || lease.ContinuityRoot != config.Ark.ContinuityRoot || lease.IncarnationID != incarnation.IncarnationID || lease.State != spec.LeaseActive {
		return ErrConflict
	}
	// Current returned/inscribed decisions contain prospective birth fields.
	// Only absence or the exact committed stamp is allowed here. The original
	// decision remains unchanged and is separately matched to its entire deed.
	if stamp := decision.DestinationIncarnation.CreatedBy; stamp != "" && stamp != incarnation.CreatedBy {
		return ErrConflict
	}
	if stamp := decision.Lease.AcquiredBy; stamp != "" && stamp != lease.AcquiredBy {
		return ErrConflict
	}
	if stamp := decision.Lease.AcquiredAt; stamp != 0 && stamp != position {
		return ErrConflict
	}
	incarnation.CreatedBy = decision.DestinationIncarnation.CreatedBy
	lease.AcquiredBy = decision.Lease.AcquiredBy
	lease.AcquiredAt = decision.Lease.AcquiredAt
	if !equalValue(incarnation, *decision.DestinationIncarnation) || !equalValue(lease, *decision.Lease) {
		return ErrConflict
	}
	return nil
}
