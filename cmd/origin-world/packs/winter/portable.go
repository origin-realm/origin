// This adapter gives a trusted, bounded rule a choice among real winter outcomes.
// The native winter law stays responsible for all motion, losses and scoring.
package winter

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/internal/engine"
	"github.com/origin-realm/origin/worldpack/pack"
)

const portableABI = "winter-portable-v1"

var portableDirections = [...]string{"N", "NE", "E", "SE", "S", "SW", "W", "NW", "Z"}

// Portable compiles an explicitly selected source. Its identity commits to the
// exact bytes, evaluator ABI, adapter ABI and native winter route and cost pin.
func Portable(source []byte) (pack.World, error) {
	return PortableForID(source, "")
}

// PortableForID checks a supplied expectedID against the exact legacy
// identity before compiling the source. An empty ID preserves normal selection.
func PortableForID(source []byte, expectedID string) (pack.World, error) {
	game, err := loadGame()
	if err != nil {
		return pack.World{}, err
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\x00%s\x00%s\x00", portableABI, engine.ABI, game.pin)
	digest.Write(source)
	hash := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest.Sum(nil))

	id := "winter-" + strings.ToLower(hash)
	if expectedID != "" && expectedID != id {
		return pack.World{}, fmt.Errorf("explicit winter world %q does not match source identity %q", expectedID, id)
	}
	program, err := engine.Compile(source)
	if err != nil {
		return pack.World{}, fmt.Errorf("winter rule: %w", err)
	}

	host := portableHost{program}
	world := New()
	world.ID = id
	world.Name = "Out of Winter · Local Rules"
	world.Initial, world.Advance, world.Change = portableInitial, host.advance, portableChange
	world.View = portableView
	world.StepIntent, world.ReplacementOptions = nil, nil // The portable law may choose a different action.
	world.BorrowInput = nil
	// Keep New's bounded B6 guide projection. Author memo is rule input only.
	return world, nil
}

type portableHost struct {
	program *engine.Program
}

type portableState struct {
	State
	Memo json.RawMessage `json:"memo"`
}

func portableInitial() ([]byte, error) {
	raw, err := initial()
	if err != nil {
		return nil, err
	}
	return attachMemo(raw, json.RawMessage("{}"))
}

func attachMemo(raw, memo []byte) ([]byte, error) {
	var state State
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	return json.Marshal(portableState{State: state, Memo: memo})
}

func readPortableState(raw []byte) (portableState, error) {
	_, state, err := readState(raw)
	if err != nil {
		return portableState{}, err
	}
	var saved struct {
		Memo json.RawMessage `json:"memo"`
	}
	if err := json.Unmarshal(raw, &saved); err != nil {
		return portableState{}, err
	}
	if len(saved.Memo) == 0 || saved.Memo[0] != '{' {
		return portableState{}, fmt.Errorf("winter rule: saved state lacks object memo")
	}
	return portableState{State: state, Memo: saved.Memo}, nil
}

func portableView(raw []byte) (map[string]any, error) {
	saved, err := readPortableState(raw)
	if err != nil {
		return nil, err
	}
	// view also serves native worlds and would carry any extra raw fields.
	// Only the native physics state may reach the shared B6 projection.
	native, err := json.Marshal(saved.State)
	if err != nil {
		return nil, err
	}
	return view(native)
}

func portableChange(at int, previous, input []byte) ([]byte, error) {
	state, err := readPortableState(previous)
	if err != nil {
		return nil, err
	}
	changed, err := change(at, previous, input)
	if err != nil {
		return nil, err
	}
	return attachMemo(changed, state.Memo)
}

// These are public physics observations, not the serialized winter state.
type portableObservation struct {
	Step       int     `json:"step"`
	Day        int     `json:"day"`
	Row        int     `json:"row"`
	Col        int     `json:"col"`
	Loss       int     `json:"loss"`
	Alive      int     `json:"alive"`
	Distance   int     `json:"distance"`
	Score      int     `json:"score"`
	Direction  string  `json:"direction"`
	Wanted     *[2]int `json:"wanted"`
	Blocked    bool    `json:"blocked"`
	StepLoss   *int    `json:"step_loss"`
	StrandedAt int     `json:"stranded_at"`
}

func observePortable(state State) portableObservation {
	return portableObservation{
		Step: state.Step, Day: state.Day, Row: state.Row, Col: state.Col,
		Loss: state.Loss, Alive: state.Alive, Distance: state.Distance, Score: state.Score,
		Direction: state.Direction, Wanted: state.Wanted, Blocked: state.Blocked,
		StepLoss: state.StepLoss, StrandedAt: state.StrandedAt,
	}
}

type portableFrame struct {
	Step       int                                          `json:"step"`
	Memo       json.RawMessage                              `json:"memo"`
	Before     portableObservation                          `json:"before"`
	Requested  portableObservation                          `json:"requested"`
	Candidates [len(portableDirections)]portableObservation `json:"candidates"`
}

type portableTurn struct {
	frame    portableFrame
	outcomes [len(portableDirections)]State
}

func newPortableTurn(step int, previous []byte, prior portableState) (portableTurn, error) {
	turn := portableTurn{frame: portableFrame{Step: step, Memo: prior.Memo, Before: observePortable(prior.State)}}
	for i, direction := range portableDirections {
		input, _ := json.Marshal(struct {
			Direction string `json:"direction"`
		}{direction})
		raw, err := advance(step, previous, input)
		if err != nil {
			return portableTurn{}, err
		}
		if err := json.Unmarshal(raw, &turn.outcomes[i]); err != nil {
			return portableTurn{}, err
		}
		turn.frame.Candidates[i] = observePortable(turn.outcomes[i])
	}
	return turn, nil
}

func (host portableHost) choose(turn portableTurn, requested portableObservation) (portableState, error) {
	turn.frame.Requested = requested
	frame, err := json.Marshal(turn.frame)
	if err != nil {
		return portableState{}, err
	}
	raw, err := host.program.Apply(frame)
	if err != nil {
		return portableState{}, fmt.Errorf("winter rule at step %d: %w", turn.frame.Step, err)
	}
	var fields map[string]json.RawMessage
	var direction string
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 2 ||
		json.Unmarshal(fields["direction"], &direction) != nil ||
		len(fields["memo"]) == 0 || fields["memo"][0] != '{' {
		return portableState{}, fmt.Errorf("winter rule at step %d: expected exactly a named direction and object memo", turn.frame.Step)
	}
	for i, allowed := range portableDirections {
		if direction == allowed {
			return portableState{State: turn.outcomes[i], Memo: fields["memo"]}, nil
		}
	}
	return portableState{}, fmt.Errorf("winter rule at step %d: returned direction is not one of N, NE, E, SE, S, SW, W, NW, Z", turn.frame.Step)
}

func (host portableHost) advance(step int, previous, input []byte) ([]byte, error) {
	prior, err := readPortableState(previous)
	if err != nil {
		return nil, err
	}
	native, err := advance(step, previous, input)
	if err != nil {
		return nil, err
	}
	if prior.StrandedAt != 0 {
		// A terminal state can advance the clock, not revive the party.
		return attachMemo(native, prior.Memo)
	}
	var requested State
	if err := json.Unmarshal(native, &requested); err != nil {
		return nil, err
	}
	turn, err := newPortableTurn(step, previous, prior)
	if err != nil {
		return nil, err
	}
	selected, err := host.choose(turn, observePortable(requested))
	if err != nil {
		return nil, err
	}
	return json.Marshal(selected)
}
