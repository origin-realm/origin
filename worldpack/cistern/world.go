// Package cistern defines the rules shared by the built-in cistern and the
// hosted author example.
package cistern

import (
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	AionRun           spec.RunID         = "run-model-resident-cistern"
	KeeperSelf        spec.SelfID        = "self.cistern.keeper"
	KeeperIncarnation spec.IncarnationID = "incarnation.cistern.keeper"
	KeeperMind        spec.MindEpochID   = "mind.cistern.keeper"

	AdjustImplementation = "cistern/adjust-v1"

	VerbFill     spec.VerbID = "fill"
	VerbDrain    spec.VerbID = "drain"
	VerbWait     spec.VerbID = "wait"
	VerbOverfill spec.VerbID = "overfill"

	SubjectLevelPath = "subject.level"

	InitialLevel int64            = 4
	Capacity     int64            = 10
	Target       int64            = 6
	MomentBudget                  = 6
	ClockEnd     spec.WorldMoment = MomentBudget - 1
)

// State is the independently readable world state after a moment.
type State struct {
	Level    int64 `json:"level"`
	Capacity int64 `json:"capacity"`
	Target   int64 `json:"target"`
	Fills    int64 `json:"fills"`
	Drains   int64 `json:"drains"`
	Waits    int64 `json:"waits"`
}

// ChoiceOrder is the uninterrupted deterministic fixture. Its literal result
// is level 6 with five granted actions and one denied overfill.
func ChoiceOrder() []string {
	return []string{"fill", "drain", "wait", "fill", "overfill", "drain"}
}

// Choice is one action offered to the cistern keeper.
type Choice struct {
	ID          string
	Description string
	VerbID      spec.VerbID
	Targets     []string
	Payload     json.RawMessage
}

// Choices returns the offered actions in their authored order.
func Choices() []Choice {
	return []Choice{
		{ID: "fill", Description: "Add 3 units.", VerbID: VerbFill, Payload: json.RawMessage(`{"amount":3}`)},
		{ID: "drain", Description: "Remove 2 units.", VerbID: VerbDrain, Payload: json.RawMessage(`{"amount":2}`)},
		{ID: "wait", Description: "Leave the level unchanged.", VerbID: VerbWait, Payload: json.RawMessage(`{}`)},
		{ID: "overfill", Description: "Try to add 5 units; the kernel denies a result above capacity.", VerbID: VerbOverfill, Payload: json.RawMessage(`{"amount":5}`)},
	}
}

// RequestIDs returns the stable request and prayer identities for a moment.
func RequestIDs(moment spec.WorldMoment) (string, spec.PrayerID) {
	identity := fmt.Sprintf("cistern-%03d", moment)
	return identity, spec.PrayerID("prayer-" + identity)
}

// PrayerFor returns the complete authored Prayer for an offered choice.
func PrayerFor(moment spec.WorldMoment, choiceID string) (spec.Prayer, error) {
	_, prayerID := RequestIDs(moment)
	for _, choice := range Choices() {
		if choice.ID != choiceID {
			continue
		}
		self := KeeperSelf
		incarnation := KeeperIncarnation
		epoch := KeeperMind
		prayer := spec.Prayer{
			IntentID: prayerID, RunID: AionRun, Origin: spec.OriginResidentWill,
			SelfID: &self, IncarnationID: &incarnation, MindEpochID: &epoch,
			VerbID: choice.VerbID, Targets: append([]string(nil), choice.Targets...),
			Payload: choice.Payload, RequestedAt: moment,
		}
		if err := prayer.Sanctify(); err != nil {
			return spec.Prayer{}, err
		}
		return prayer, nil
	}
	return spec.Prayer{}, fmt.Errorf("cistern: choice %q is not offered", choiceID)
}
