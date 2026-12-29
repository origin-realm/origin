// Package bellquay puts the authored public keeper shift on the shared timeline.
package bellquay

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/perspective"
	"github.com/origin-realm/origin/cmd/origin-world/packs/internal/sample"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/bellquay"
	"github.com/origin-realm/origin/worldpack/pack"
)

//go:embed world.json
var declaration []byte

var opening = []string{"ren-claim-low", "mira-claim-low", "ren-fulfil-low", "mira-rest"}

type state struct {
	Choices []string     `json:"choices"`
	Pending string       `json:"pending,omitempty"`
	Notice  rules.Notice `json:"notice"`
}

func New() pack.World {
	return sample.Declare(declaration, pack.World{
		ID: "bellquay", Initial: initial, Advance: advance, Change: change, View: view,
		EventFields: []string{"choice", "outcome", "low_holder", "low_status", "high_holder", "high_status"},
	})
}

func initial() ([]byte, error) { return fromChoices(nil) }

func fromChoices(choices []string) ([]byte, error) {
	notice, err := rules.Preview(choices)
	if err != nil {
		return nil, err
	}
	return json.Marshal(state{Choices: choices, Notice: notice})
}

func advance(step int, previous, raw []byte) ([]byte, error) {
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	if step != len(s.Choices)+1 || step > len(opening) {
		return nil, fmt.Errorf("bellquay: invalid step %d", step)
	}
	choice, err := sample.Choice(raw, "choice")
	if err != nil {
		return nil, err
	}
	if choice == "" {
		choice = s.Pending
	}
	if choice == "" {
		choice = opening[step-1]
	}
	return fromChoices(append(slices.Clone(s.Choices), choice))
}

func change(at int, previous, raw []byte) ([]byte, error) {
	choice, err := sample.Choice(raw, "choice")
	if err != nil {
		return nil, err
	}
	if choice == "" {
		return previous, nil
	}
	if at >= len(opening) || !rules.ValidChoice(choice) {
		return nil, fmt.Errorf("bellquay: cannot choose %q after step %d", choice, at)
	}
	var s state
	if err := json.Unmarshal(previous, &s); err != nil {
		return nil, err
	}
	s.Pending = choice
	return json.Marshal(s)
}

func view(raw []byte) (map[string]any, error) {
	var s state
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	values := map[string]any{
		"ren_attendance": s.Notice.Attendance["ren"], "mira_attendance": s.Notice.Attendance["mira"],
		"choice": "", "outcome": "", "register": s.Notice,
	}
	for _, duty := range s.Notice.Duties {
		bell := "low"
		if duty.ID == "high-bell" {
			bell = "high"
		}
		holder := ""
		if duty.Holder != nil {
			holder = *duty.Holder
		}
		values[bell+"_holder"] = holder
		values[bell+"_status"] = duty.Status
		values[bell+"_due"] = duty.Due + 1
	}
	if n := len(s.Choices); n > 0 {
		values["choice"] = s.Choices[n-1]
	}
	if n := len(s.Notice.Actions); n > 0 {
		values["outcome"] = s.Notice.Actions[n-1].Result
	}
	values["perspective"] = noticePerspective(s)
	if scene := bellScene(s); scene.Line != "" {
		values["atlas_scene"] = scene
	}
	return values, nil
}

func noticePerspective(s state) perspective.Frame {
	at := len(s.Choices)
	actors := []perspective.Actor{
		{ID: "ren", Label: "Ren", Scope: perspective.Public},
		{ID: "mira", Label: "Mira", Scope: perspective.Public},
	}
	for i := range actors {
		keeper := &actors[i]
		keeper.Seen = []perspective.Observation{}
		if attendance, recorded := s.Notice.Attendance[keeper.ID]; recorded {
			keeper.Seen = append(keeper.Seen, perspective.Observation{Label: `Attendance`, Value: attendance, Unit: "turn"})
		}
		for _, duty := range s.Notice.Duties {
			label := `Low bell registration`
			if duty.ID == "high-bell" {
				label = `High bell registration`
			}
			value := duty.Status
			if duty.Holder != nil {
				value += " · " + *duty.Holder
			}
			keeper.Seen = append(keeper.Seen, perspective.Observation{Label: label, Value: value})
		}
		if n := len(s.Notice.Actions); at > 0 && n > 0 {
			last := s.Notice.Actions[n-1]
			if last.Actor == keeper.ID && last.Moment == spec.WorldMoment(at-1) {
				keeper.Active = true
				keeper.Action = &perspective.Action{Label: string(last.Verb), Result: last.Result, At: at}
			}
		}
	}
	return perspective.Frame{At: at, Actors: actors}
}
