package aether

// This file is the destination shore of the passage: a sealed envelope is
// presented at an aion's next moment as a boundary prayer, and the decision
// the boundary carved is carried back. The aion decides; the passage only
// delivers the question and the answer.

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// SubmitAdmission presents one sealed envelope at a destination aion's next
// moment as a boundary prayer and answers the decision the boundary carved.
// A recorded request carves nothing and recovers its decision, so a retried
// submission is idempotent by the kernel's own memory.
func SubmitAdmission(
	destination *kernel.Runtime,
	requestID string,
	ark spec.Ark,
) (spec.AdmissionDecision, []chronos.AionDecree, error) {
	if destination == nil {
		return spec.AdmissionDecision{}, nil, errors.New("aether: admission refuses a missing destination")
	}
	moment, err := destination.NextMoment()
	if err != nil {
		return spec.AdmissionDecision{}, nil, fmt.Errorf("aether: the destination refuses admission: %w", err)
	}
	payload, err := json.Marshal(map[string]any{"request_id": requestID, "ark": ark})
	if err != nil {
		return spec.AdmissionDecision{}, nil, fmt.Errorf("aether: the envelope cannot be carried: %w", err)
	}
	prayer := spec.Prayer{
		IntentID: spec.PrayerID("boundary." + requestID), RunID: destination.Run(),
		Origin: spec.OriginBoundary, VerbID: "admission",
		Targets: []string{}, Payload: payload, RequestedAt: moment,
		CausalParents: []spec.EventID{},
	}
	deeds, err := destination.ProcessMoment(moment, []spec.Prayer{prayer})
	if err != nil {
		return spec.AdmissionDecision{}, nil, fmt.Errorf("aether: the admission could not be submitted: %w", err)
	}
	for _, deed := range deeds {
		if deed.Event.Type != "granted" && deed.Event.Type != "denied" {
			continue
		}
		var carved struct {
			RequestID string                 `json:"request_id"`
			Decision  spec.AdmissionDecision `json:"decision"`
		}
		if json.Unmarshal(deed.Event.Payload, &carved) == nil && carved.RequestID == requestID {
			return carved.Decision, deeds, nil
		}
	}
	// A retried request carves no second adjudication; the recorded
	// decision stands, and the passage answers it again.
	if recorded, present := destination.RecordedAdmission(requestID); present {
		return recorded, deeds, nil
	}
	return spec.AdmissionDecision{}, deeds, errors.New("aether: the admission carved no decision")
}
