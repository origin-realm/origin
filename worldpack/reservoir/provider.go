package reservoir

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
	"sync"
)

// Provider is a deterministic offline cognition fixture. It reads the complete
// delivered petition; no runtime, ledger, store or authority handle is present.
type Provider struct {
	mutex          sync.Mutex
	Calls          int
	UsedCorrection []string
	Petitions      []string
}

func (*Provider) Name() string                  { return "offline-reservoir" }
func (*Provider) Awaken(context.Context) error  { return nil }
func (*Provider) Silence(context.Context) error { return nil }
func (provider *Provider) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	provider.mutex.Lock()
	defer provider.mutex.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	provider.Calls++
	provider.Petitions = append(provider.Petitions, petition.Dialogue[1].Content)
	var document struct {
		Instruction string       `json:"instruction"`
		Percept     spec.Percept `json:"percept"`
	}
	if err := json.Unmarshal([]byte(petition.Dialogue[1].Content), &document); err != nil {
		return nil, err
	}
	var instruction struct {
		Memory []struct {
			RecordID   string          `json:"record_id"`
			Supersedes string          `json:"supersedes"`
			Content    json.RawMessage `json:"content"`
		} `json:"memory"`
	}
	if err := json.Unmarshal([]byte(document.Instruction), &instruction); err != nil {
		return nil, err
	}
	answer := "wait"
	switch document.Percept.WorldTime {
	case 0:
		answer = "fill"
	case 1:
		found := false
		for _, memory := range instruction.Memory {
			if memory.Supersedes != "" {
				level, err := ObservationLevel(memory.Content)
				if err != nil {
					return nil, err
				}
				found = true
				provider.UsedCorrection = append(provider.UsedCorrection, memory.RecordID)
				if level > 5 {
					answer = "drain"
				} else if level < 5 {
					answer = "fill"
				}
			}
		}
		if !found {
			return nil, errors.New("resident lifecycle: second decision needs a legal corrected level")
		}
	case 2:
		answer = "overfill"
	}
	return &oracle.Revelation{Content: answer}, nil
}
func (provider *Provider) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	revelation, err := provider.Commune(ctx, petition)
	if err != nil {
		return nil, err
	}
	channel := make(chan oracle.Fragment, 1)
	channel <- oracle.Fragment{Content: revelation.Content, Done: true}
	close(channel)
	return channel, nil
}

func ObservationLevel(raw json.RawMessage) (int64, error) {
	var observation map[string]json.RawMessage
	if err := json.Unmarshal(raw, &observation); err != nil {
		return 0, err
	}
	var level int64
	if value, present := observation["level"]; present {
		if err := json.Unmarshal(value, &level); err != nil {
			return 0, err
		}
		return level, nil
	}
	return 0, errors.New("resident lifecycle: observation has no level")
}
