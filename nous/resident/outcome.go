package resident

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// Outcome is the authoritative deed answering one PrayerID.
//
// It is the lean correspondence the catchment and cistern examples rely on: it
// names what the world answered and why, and deliberately carries no event
// identity. Callers that need the cause and outcome event IDs use the richer
// supervision.Outcome, which is a separate type in a separate package.
type Outcome struct {
	Type   string `json:"type"`
	Reason string `json:"reason,omitempty"`
}

// OutcomeFor requires one resident-will cause carrying the complete expected
// Prayer and one linked granted or denied deed carrying that same Prayer. Both
// events must bear the Prayer's run and requested moment. Submission RequestID
// is not present in this history and is not inferred.
//
// The correspondence is exact: a matching cause and a matching linked outcome
// must each be unique, and the Prayer is compared by its canonical bytes rather
// than by a subset of its fields. The refusals keep their original inherited
// wording, including the "cistern:" prefix, so that callers matching on those
// strings and recorded evidence both stay valid.
func OutcomeFor(history []chronos.AionDecree, expected spec.Prayer) (Outcome, error) {
	want, err := spec.CanonicalBytes(expected)
	if err != nil {
		return Outcome{}, fmt.Errorf("cistern: seal expected prayer: %w", err)
	}
	causes := make([]spec.EventID, 0, 1)
	for _, deed := range history {
		if deed.Event.Type != "prayer.resident-will" ||
			deed.Event.RunID != expected.RunID || deed.Event.WorldTime != expected.RequestedAt {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil || !samePrayer(payload.Prayer, want) {
			continue
		}
		causes = append(causes, deed.Event.EventID)
	}
	if len(causes) != 1 {
		return Outcome{}, fmt.Errorf("cistern: expected prayer %q has %d exact resident-will causes", expected.IntentID, len(causes))
	}
	var found []Outcome
	for _, deed := range history {
		if (deed.Event.Type != "granted" && deed.Event.Type != "denied") ||
			deed.Event.RunID != expected.RunID || deed.Event.WorldTime != expected.RequestedAt ||
			deed.Cause != causes[0] {
			continue
		}
		var payload struct {
			Prayer spec.Prayer `json:"prayer"`
			Reason string      `json:"reason"`
		}
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil || !samePrayer(payload.Prayer, want) {
			continue
		}
		found = append(found, Outcome{Type: deed.Event.Type, Reason: payload.Reason})
	}
	if len(found) != 1 {
		return Outcome{}, fmt.Errorf("cistern: expected prayer %q has %d exact linked outcomes", expected.IntentID, len(found))
	}
	return found[0], nil
}

func samePrayer(prayer spec.Prayer, want []byte) bool {
	got, err := spec.CanonicalBytes(prayer)
	return err == nil && bytes.Equal(got, want)
}
