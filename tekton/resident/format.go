package resident

import (
	"fmt"
	"io"

	"github.com/origin-realm/origin/nous/resident/supervision"
)

// Format writes the bounded metadata projection; private cognition is JSON-only
// and must be requested through the explicit trusted-operator access contract.
func Format(writer io.Writer, view supervision.Inspection) error {
	if _, err := fmt.Fprintf(writer, "Run: %s\nDisposition: %s\nCustody: %s\nWorld prefix: %d records, verified=%t\nOperational revision: %d, consistent=%t\nRecorded phases complete: %t; configured limit complete: %t\n", view.RunID, view.Disposition, view.Custody, view.StoredWorldPrefix.Count, view.WorldPrefixVerified, view.Revision, view.OperationsConsistent, view.RecordedPhasesDone, view.ConfiguredLimitDone); err != nil {
		return err
	}
	if view.RecoveryAdvice != "" {
		if _, err := fmt.Fprintln(writer, view.RecoveryAdvice); err != nil {
			return err
		}
	}
	if view.Services == nil {
		if _, err := fmt.Fprintln(writer, "Services: unavailable"); err != nil {
			return err
		}
	} else {
		services := view.Services
		if _, err := fmt.Fprintf(writer, "Services: present, version=%d, revoked=%t, reason=%q, provider charged=%d, advisory charged=%d, pending=%d\n", services.Version, services.Revoked, services.Reason, services.ProviderCharged, services.AdvisoryCharged, services.Pending); err != nil {
			return err
		}
	}
	if view.Work != nil {
		if _, err := fmt.Fprintf(writer, "Work authority: version=%d, enabled at revision=%d, current grant complete=%t\n", view.Work.Version, view.Work.EnabledAtRevision, view.Work.CurrentGrantDone); err != nil {
			return err
		}
		for _, grant := range view.Work.Grants {
			if _, err := fmt.Fprintf(writer, "Grant %s: %s, digest=%s, accepted revision=%d, service revision=%d, bound=%d, complete=%d, remaining=%d, provider reserved=%d entered=%d, advisory reserved=%d entered=%d\n", grant.GrantID, grant.Disposition, grant.GrantDigest, grant.AcceptedOperationalRevision, grant.AcceptedServiceRevision, grant.BoundPhases, grant.CompletedPhases, grant.RemainingPhases, grant.ProviderReservation, grant.ProviderEntered, grant.AdvisoryReservation, grant.AdvisoryEntered); err != nil {
				return err
			}
		}
	}
	for _, file := range view.Files {
		if _, err := fmt.Fprintf(writer, "File %s: %s, %d bytes, valid prefix %d, SHA256 %s\n", file.Path, file.Integrity, file.Bytes, file.ValidPrefixBytes, file.SHA256); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(writer, "Provider evidence:", view.ProviderEvidence); err != nil {
		return err
	}
	for _, phase := range view.Phases {
		if _, err := fmt.Fprintf(writer, "Phase %s: %s, completion=%t, correspondence=%t, hold=%s\n", phase.PhaseID, phase.Status, phase.Completion, phase.Correspondence, phase.Hold); err != nil {
			return err
		}
		for _, attempt := range phase.Offered {
			if _, err := fmt.Fprintf(writer, "  %s / %s: %s, proposal=%t, provider=%s, outcome=%s %s\n", attempt.RequestID, attempt.SelfID, attempt.Disposition, attempt.ProposalSaved, attempt.ProviderEvidence, attempt.OutcomeType, attempt.OutcomeEventID); err != nil {
				return err
			}
		}
	}
	for _, unknown := range view.Unknowns {
		if _, err := fmt.Fprintln(writer, "Unknown:", unknown); err != nil {
			return err
		}
	}
	for _, issue := range view.Issues {
		if _, err := fmt.Fprintf(writer, "Issue: %s / %s\n", issue.Component, issue.Code); err != nil {
			return err
		}
	}
	return nil
}
