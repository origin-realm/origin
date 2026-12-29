package sensory

import (
	"encoding/json"

	"github.com/origin-realm/origin/worldpack/pack"
)

func (SeatView) LocalComparisonReads() []pack.LocalComparisonRead {
	return []pack.LocalComparisonRead{
		{Field: "vigor-band", Prefer: []string{"max", "min"}},
		{Field: "signal-band", Prefer: []string{"max", "min"}},
		{Field: "outcome", Prefer: []string{"granted", "denied"}},
	}
}

func (view SeatView) LocalComparisonValue(field string, next json.RawMessage) (json.RawMessage, bool) {
	var card struct {
		Step        int `json:"step"`
		Observation struct {
			Vigor  *int64 `json:"vigor"`
			Signal *int64 `json:"signal"`
		} `json:"observation"`
		PreviousAction *struct {
			Outcome *string `json:"outcome"`
		} `json:"previous_action"`
	}
	if json.Unmarshal(next, &card) != nil || card.Step != view.Step+1 || card.PreviousAction == nil {
		return nil, false
	}
	var value any
	switch field {
	case "vigor-band":
		if card.Observation.Vigor == nil {
			return nil, false
		}
		value = *card.Observation.Vigor
	case "signal-band":
		if card.Observation.Signal == nil {
			return nil, false
		}
		value = *card.Observation.Signal
	case "outcome":
		if card.PreviousAction.Outcome == nil {
			return nil, false
		}
		value = *card.PreviousAction.Outcome
	default:
		return nil, false
	}
	raw, err := json.Marshal(value)
	return raw, err == nil
}
