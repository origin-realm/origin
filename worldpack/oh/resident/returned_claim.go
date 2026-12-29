package resident

import (
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
)

// ReturnedClaim identifies the admitted Waste record for the holder's current
// return of an unsubmitted claim. The row identifies the task; the snapshot
// supplies both its live state and the holder at the time of the return.
func ReturnedClaim(s oh.Snapshot, row oh.Row, by oh.Actor) (oh.Ref, bool) {
	current, ok := s.RowAt(len(s.Log), row.Task)
	if !ok || s.IntakeClosed() || current.Status != oh.Blocked || current.ClaimRef != "" || current.Ticket != "" {
		return "", false
	}
	var last oh.Record
	for _, record := range s.Log {
		if record.Rejection != "" || record.Entry.Task != row.Task {
			continue
		}
		// A later return cannot make a previously filed task a first filing.
		if record.Entry.Submission != nil {
			return "", false
		}
		last = record
	}
	waste := last.Entry.Waste
	if waste == nil || waste.Claim == "" || last.Ref == "" {
		return "", false
	}
	before, ok := s.RowAt(last.Step-1, row.Task)
	if !ok || before.Claim == nil || before.ClaimRef != waste.Claim ||
		!sameReturnedClaimActor(before.Claim.By, by) || !sameReturnedClaimActor(waste.By, by) {
		return "", false
	}
	return last.Ref, true
}

func sameReturnedClaimActor(a, b oh.Actor) bool {
	normalize := func(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
	return normalize(a.Name) == normalize(b.Name) && normalize(a.Family) == normalize(b.Family)
}
