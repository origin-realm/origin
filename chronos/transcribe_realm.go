package chronos

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// Older v3 journals used "room" and "room_content_hash" for structural
// keys. Rename only those keys, not text in payloads, percepts, addresses,
// or content seals.
func (r *JournalConversion) translateRealm(fields recordFields, n int) ([]byte, string, error) {
	for _, key := range []string{"will", "decree"} {
		if value := fields[key]; value != nil && string(value) != "null" {
			return nil, "realm/v3", errors.New("Realm record also carries legacy data")
		}
	}
	key, format := "aion", "realm/v3"
	if fields["room"] != nil {
		if fields["aion"] != nil {
			return nil, format, errors.New("both room and aion are present")
		}
		key, format = "room", "room/v3"
	}
	var record, event recordFields
	if err := json.Unmarshal(fields[key], &record); err != nil {
		return nil, format, err
	}
	if err := json.Unmarshal(record["event"], &event); err != nil {
		return nil, format, err
	}
	if key == "room" {
		if event["room_content_hash"] == nil || event["aion_content_hash"] != nil || event["prev_state_hash"] != nil {
			return nil, format, errors.New("expected only the historical room_content_hash binding")
		}
		event["aion_content_hash"] = event["room_content_hash"]
		delete(event, "room_content_hash")
		record["event"], _ = json.Marshal(event)
		delete(fields, "room")
	}
	// An inline audit belongs to the consuming deed and has no independent
	// earlier ledger position. Do not invent a position or claim that a
	// projection that omits the draw is replayable.
	entropy := record["entropy"]
	if len(entropy) > 0 && entropy[0] == '[' {
		format += "-inline"
		if event["prev_state_hash"] != nil {
			return nil, format, errors.New("inline draw in a later state-bound record")
		}
		var e spec.Decree
		if err := decodeJournalJSON(record["event"], &e); err != nil {
			return nil, format, err
		}
		var lots []struct {
			spec.Lot
			Event    spec.EventID        `json:"event_id"`
			Consumer spec.EventID        `json:"consumed_by"`
			Position spec.LedgerPosition `json:"ledger_position"`
			Time     spec.WorldMoment    `json:"world_time"`
		}
		if err := decodeJournalJSON(entropy, &lots); err != nil {
			return nil, format, err
		}
		if len(lots) == 0 {
			return nil, format, errors.New("the inline writer omitted empty draws")
		}
		for i, lot := range lots {
			if err := lot.Sanctify(); err != nil {
				return nil, format, fmt.Errorf("entropy[%d]: %w", i, err)
			}
			if lot.Request.RunID != e.RunID || lot.Event != e.EventID || lot.Consumer != e.EventID || lot.Position != e.LedgerPosition || lot.Time != e.WorldTime {
				return nil, format, fmt.Errorf("entropy[%d] contradicts its consuming deed", i)
			}
			r.Notes = append(r.Notes, ConversionNote{Line: n, Field: fmt.Sprintf("%s.entropy[%d]", key, i), Reason: "inline draw has no preceding audit event; retain the original, do not resume this projection"})
		}
		delete(record, "entropy")
	} else if key == "room" && entropy != nil {
		return nil, format, errors.New("room records predate separate entropy events")
	} else if key == "aion" {
		return nil, format, nil
	}
	fields["aion"], _ = json.Marshal(record)
	data, err := json.Marshal(fields)
	return data, format, err
}
