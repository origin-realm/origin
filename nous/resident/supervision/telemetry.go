package supervision

import (
	"time"

	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/diagnostics"
)

// SetDiagnostics attaches a caller-owned bounded Hub. Publication invokes no
// subscriber code; closing/disabling the Hub never fails an authoritative action.
// The caller owns Hub lifetime. Nil detaches future publication.
func (host *Host) SetDiagnostics(hub *diagnostics.Hub) error {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if err := host.check(); err != nil {
		return err
	}
	host.telemetry.Store(hub)
	if host.disk != nil {
		host.disk.telemetry = hub
	}
	return nil
}

func (host *Host) measuredAttempt(operation diagnostics.Operation, phase string, record resident.Record, started time.Time, failed bool) {
	hub := host.telemetry.Load()
	if hub == nil {
		return
	}
	outcome := diagnostics.OutcomeCompleted
	if failed {
		outcome = diagnostics.OutcomeFailed
	}
	_, _ = hub.Publish(diagnostics.Event{Kind: diagnostics.OperationFinished, Operation: operation, Outcome: outcome, Duration: time.Since(started), Identity: diagnostics.Identity{RunID: diagnostics.RunID(record.RunID), PhaseID: diagnostics.PhaseID(phase), RequestID: diagnostics.RequestID(record.Request.RequestID), SelfID: diagnostics.SelfID(record.Request.SelfID), PrayerID: diagnostics.PrayerID(record.Request.PrayerID), AttemptRevision: record.Revision}})
}

func (host *Host) measured(operation diagnostics.Operation, started time.Time, failed bool) {
	hub := host.telemetry.Load()
	if hub == nil {
		return
	}
	identity := diagnostics.Identity{RunID: diagnostics.RunID(host.state.RunID)}
	if len(host.state.Phases) > 0 {
		identity.PhaseID = diagnostics.PhaseID(host.state.Phases[len(host.state.Phases)-1].Plan.PhaseID)
	}
	outcome := diagnostics.OutcomeCompleted
	if failed {
		outcome = diagnostics.OutcomeFailed
	}
	_, _ = hub.Publish(diagnostics.Event{Kind: diagnostics.OperationFinished, Operation: operation, Outcome: outcome, Identity: identity, Duration: time.Since(started)})
}

func (store *fileStore) measured(operation diagnostics.Operation, started time.Time, bytes uint64) {
	if store.telemetry == nil {
		return
	}
	_, _ = store.telemetry.Publish(diagnostics.Event{Kind: diagnostics.OperationFinished, Operation: operation, Outcome: diagnostics.OutcomeCompleted, Identity: diagnostics.Identity{RunID: diagnostics.RunID(store.state.RunID)}, Duration: time.Since(started), Bytes: bytes})
}
