package cistern

import (
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	rules "github.com/origin-realm/origin/worldpack/cistern"
)

// State is the independently readable world state after a moment.
type State = rules.State

// PrayerFor returns the complete host-authored Prayer expected for one fixture
// choice. It is used only to audit committed history independently of a model.
func PrayerFor(moment spec.WorldMoment, choiceID string) (spec.Prayer, error) {
	return rules.PrayerFor(moment, choiceID)
}

// Outcome and the exact prayer-to-outcome correspondence moved to the product
// resident tree as nous/resident.Outcome and nous/resident.OutcomeFor. This
// alias and the forwarding function keep the example's original public API, so
// the cistern command, this module's trials and the frozen sensory candidate
// continue to compile and to observe the same matching strength.
type Outcome = resident.Outcome

// OutcomeFor requires one resident-will cause carrying the complete expected
// Prayer and one linked granted or denied deed carrying that same Prayer.
func OutcomeFor(history []chronos.AionDecree, expected spec.Prayer) (Outcome, error) {
	return resident.OutcomeFor(history, expected)
}

// AuthoredStep is a literal external expectation, independent of execution.
type AuthoredStep struct {
	Moment  spec.WorldMoment `json:"moment"`
	Choice  string           `json:"choice"`
	State   State            `json:"state"`
	Outcome Outcome          `json:"outcome"`
}

// AuthoredTrial pins the nondegenerate six-moment fixture.
func AuthoredTrial() []AuthoredStep {
	return []AuthoredStep{
		{Moment: 0, Choice: "fill", State: State{Level: 7, Capacity: 10, Target: 6, Fills: 1, Drains: 0, Waits: 0}, Outcome: Outcome{Type: "granted"}},
		{Moment: 1, Choice: "drain", State: State{Level: 5, Capacity: 10, Target: 6, Fills: 1, Drains: 1, Waits: 0}, Outcome: Outcome{Type: "granted"}},
		{Moment: 2, Choice: "wait", State: State{Level: 5, Capacity: 10, Target: 6, Fills: 1, Drains: 1, Waits: 1}, Outcome: Outcome{Type: "granted"}},
		{Moment: 3, Choice: "fill", State: State{Level: 8, Capacity: 10, Target: 6, Fills: 2, Drains: 1, Waits: 1}, Outcome: Outcome{Type: "granted"}},
		{Moment: 4, Choice: "overfill", State: State{Level: 8, Capacity: 10, Target: 6, Fills: 2, Drains: 1, Waits: 1}, Outcome: Outcome{Type: "denied", Reason: string(genesis.DenialInvariantViolation)}},
		{Moment: 5, Choice: "drain", State: State{Level: 6, Capacity: 10, Target: 6, Fills: 2, Drains: 2, Waits: 1}, Outcome: Outcome{Type: "granted"}},
	}
}

// RequestFor returns one complete host-authored decision request. The runtime,
// moment, scripture, and authorized Percept are captured by resident.New.
func RequestFor(moment spec.WorldMoment) resident.Request {
	requestID, prayerID := rules.RequestIDs(moment)
	remaining := uint64(0)
	if moment < spec.WorldMoment(MomentBudget) {
		remaining = uint64(MomentBudget) - uint64(moment)
	}
	budget := fmt.Sprintf("%d actions remain in the %d-action budget, including this action.", remaining, MomentBudget)
	if remaining == 1 {
		budget = fmt.Sprintf("1 action remains in the %d-action budget, including this action.", MomentBudget)
	} else if remaining == 0 {
		budget = fmt.Sprintf("No actions remain in the %d-action budget; this request is outside the authored budget.", MomentBudget)
	}
	choices := rules.Choices()
	offered := make([]resident.Choice, len(choices))
	for i, choice := range choices {
		offered[i] = resident.Choice{
			ID: choice.ID, Description: choice.Description, VerbID: choice.VerbID,
			Targets: choice.Targets, Payload: choice.Payload,
		}
	}
	return resident.Request{
		RequestID: requestID, PrayerID: prayerID,
		SelfID: KeeperSelf, IncarnationID: KeeperIncarnation, MindEpochID: KeeperMind,
		Instruction: fmt.Sprintf("Choose one cistern action. %s Reach level %d without exceeding capacity %d. Once level %d is reached, maintain it through the final action. A denied action still consumes this world moment.",
			budget, Target, Capacity, Target),
		Choices: offered,
	}
}

// Facts reads authoritative state instead of trusting a provider's answer.
func Facts(runtime *kernel.Runtime) (State, error) {
	if runtime == nil {
		return State{}, fmt.Errorf("cistern: runtime is nil")
	}
	values := []struct {
		path string
		to   *int64
	}{
		{LevelPath, new(int64)}, {CapacityPath, new(int64)}, {TargetPath, new(int64)},
		{FillsPath, new(int64)}, {DrainsPath, new(int64)}, {WaitsPath, new(int64)},
	}
	for _, value := range values {
		fact, err := runtime.Behold(value.path)
		if err != nil {
			return State{}, err
		}
		number, err := rules.Whole(fact.Value)
		if err != nil {
			return State{}, fmt.Errorf("cistern: %s: %w", value.path, err)
		}
		*value.to = number
	}
	return State{
		Level: *values[0].to, Capacity: *values[1].to, Target: *values[2].to,
		Fills: *values[3].to, Drains: *values[4].to, Waits: *values[5].to,
	}, nil
}

// OutcomeFor's implementation now lives in nous/resident/outcome.go, where the
// exact-correspondence attack set runs without a world fixture. Only the
// forwarding function above remains in this module.
