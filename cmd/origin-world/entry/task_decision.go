package entry

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/worldpack/pack"
)

// LocalTaskDecision selects one CLI-only operation at a task-v1 head.
type LocalTaskDecision struct {
	At     int
	Digest string
	Direct *LocalTaskChoice
	Offer  func(ResidentSuggestionQuestion, []byte) error
	Adopt  func(ResidentSuggestionQuestion) (LocalTaskAdoption, error)
}

// LocalTaskChoice is a local operator's own action. It is not an adoption
// and cannot supply a work-volume reference or a pre-encoded native input.
type LocalTaskChoice struct {
	Action string
	Data   []byte

	readPeerReply func() (string, []byte, error)
}

// NativeInput validates a direct choice and keeps its exact native data bytes.
func (choice LocalTaskChoice) NativeInput(actions []string) ([]byte, error) {
	pairLive := choice.readPeerReply != nil
	if pairLive {
		action, data, err := choice.readPeerReply()
		if err != nil {
			return nil, err
		}
		choice.Action, choice.Data = action, data
	}
	if !slices.Contains(actions, choice.Action) {
		return nil, bad("task-v1 choice must select an offered action")
	}
	if pairLive && choice.Data == nil {
		return json.Marshal(taskAction{Action: choice.Action})
	}
	return residentTaskDataInput(choice.Action, choice.Data)
}

// PinLocalTaskBook selects a physical local book without opening a writer.
// The returned guard reuses the local decision seat and book-identity checks.
func PinLocalTaskBook(root, world, history string) (string, func() error, error) {
	if !filepath.IsAbs(root) || !valid(world) || !valid(history) {
		return "", nil, bad("task-v1 requires an absolute book root and valid names")
	}
	dir := filepath.Join(root, world, history)
	if err := cleanPath(root, world, history); err != nil {
		return "", nil, err
	}
	if err := localSeatUnconnected(dir); err != nil {
		return "", nil, err
	}
	original, err := localBookIdentity(dir)
	if err != nil {
		return "", nil, err
	}
	return dir, func() error {
		if err := localSameBook(dir, original); err != nil {
			return err
		}
		return localSeatUnconnected(dir)
	}, nil
}

// LocalTaskAdoption carries an ordinary suggestion and, only for a verified
// work volume, the reference to seal with that action.
type LocalTaskAdoption struct {
	Suggestion LocalSuggestion
	Source     *ResidentSuggestionReference
	data       *reviewedResidentData // Only the reviewed work-volume reader may supply it.
}

type reviewedResidentData struct {
	input  []byte
	source ResidentSuggestionReference
}

// LocalActionReceipt is returned only after finding this invocation's ordinary
// step in the verified original journal.
type LocalActionReceipt struct {
	World    string `json:"world"`
	History  string `json:"history"`
	Step     int    `json:"step"`
	Position int    `json:"position"`
	Digest   string `json:"digest"`
	Law      string `json:"law"`
	Action   string `json:"action"`
}

// DecideTaskLocal is for the explicitly selected CLI task adapter only.
// Neither Engine.Do nor any package declaration uses it.
func (e Engine) DecideTaskLocal(ctx context.Context, world, history string, task LocalTaskDecision, exchange func([]byte) ([]byte, error)) (LocalActionReceipt, error) {
	var receipt LocalActionReceipt
	if e.LocalTaskRuleID == "" || world != e.LocalTaskRuleID || task.At < 0 {
		return receipt, bad("task-v1 requires an explicit world and --at")
	}
	if task.Digest != "" && bridge.Digest(task.Digest).Validate() != nil {
		return receipt, bad("--digest must be the full lowercase digest")
	}
	switch {
	case task.Direct != nil:
		if exchange != nil || task.Offer != nil || task.Adopt != nil {
			return receipt, bad("choose exactly one task-v1 decision mode")
		}
		if task.Digest == "" {
			return receipt, bad("task-v1 requires the full lowercase head digest")
		}
	case task.Offer != nil || task.Adopt != nil:
		if exchange != nil || task.Offer != nil && task.Adopt != nil {
			return receipt, bad("choose exactly one task-v1 decision mode")
		}
	case exchange == nil || task.Digest == "":
		return receipt, bad("task-v1 requires the full lowercase head digest")
	}
	if err := e.decideLocal(ctx, world, history, &task.At, exchange, &task, &receipt, nil); err != nil {
		return LocalActionReceipt{}, err
	}
	return receipt, nil
}

type taskAction struct {
	Action string `json:"action"`
}

type taskSeatView struct {
	View    json.RawMessage `json:"view"`
	Actions []string        `json:"actions"`
	Done    bool            `json:"done"`
}

func taskLocalQuestion(w pack.World, previous []byte, history string, at int, digest string) (localQuestion, ResidentSuggestionQuestion, error) {
	var q ResidentSuggestionQuestion
	if w.View == nil || w.Finished == nil {
		return localQuestion{}, q, noLocalDecision
	}
	state, err := w.View(previous)
	if err != nil {
		return localQuestion{}, q, err
	}
	law, lawOK := state["law"].(string)
	view, viewOK := state["view"].(json.RawMessage)
	actions, actionsOK := state["actions"].([]string)
	done, doneOK := state["done"].(bool)
	if !lawOK || !valid(law) || !viewOK || object(view) != nil || !actionsOK || !doneOK {
		return localQuestion{}, q, bad("invalid task-v1 public projection")
	}
	if done || len(actions) == 0 {
		return localQuestion{}, q, noLocalDecision
	}
	for _, action := range actions {
		wire, err := json.Marshal(taskAction{Action: action})
		if err != nil || action == "" || len(wire) > LocalReplyLimit {
			return localQuestion{}, q, bad("an offered task action exceeds the one-line reply budget")
		}
	}
	q = ResidentSuggestionQuestion{World: w.ID, History: history, At: at, Digest: digest, Law: law, View: view, Actions: actions}
	public := taskSeatView{View: view, Actions: actions, Done: false}
	return localQuestion{public, func(reply []byte) ([]byte, error) {
		var fields map[string]json.RawMessage
		var action string
		if json.Unmarshal(reply, &fields) != nil || len(fields) != 1 ||
			json.Unmarshal(fields["action"], &action) != nil || !slices.Contains(actions, action) {
			return nil, bad("task-v1 reply must choose exactly one offered action")
		}
		return json.Marshal(taskAction{Action: action})
	}}, q, nil
}

func sendTaskOffer(offer ResidentSuggestionQuestion, send func(ResidentSuggestionQuestion, []byte) error) error {
	raw, err := json.Marshal(offer)
	if err != nil {
		return err
	}
	if len(raw) > localQuestionLimit {
		return errors.New("local decision question exceeds the size limit")
	}
	return send(offer, raw)
}

// DecodeLocalSuggestion accepts exactly the six public fields of a naked
// suggestion; it does not verify or imply a work-volume provenance.
func DecodeLocalSuggestion(raw []byte) (LocalSuggestion, error) {
	var s LocalSuggestion
	if len(raw) > LocalReplyLimit || !utf8.Valid(raw) {
		return s, bad("task-v1 suggestion must be a bounded UTF-8 JSON object")
	}
	if err := object(raw); err != nil {
		return s, err
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 6 {
		return s, bad("task-v1 suggestion needs exactly six fields")
	}
	for _, key := range []string{"world", "history", "at", "digest", "law", "action"} {
		if fields[key] == nil {
			return s, bad("task-v1 suggestion needs exactly six fields")
		}
	}
	var at *int
	if json.Unmarshal(fields["at"], &at) != nil || at == nil || json.Unmarshal(raw, &s) != nil ||
		s.At < 0 || !valid(s.World) || !valid(s.History) || !valid(s.Law) ||
		bridge.Digest(s.Digest).Validate() != nil || s.Action == "" {
		return LocalSuggestion{}, bad("invalid task-v1 suggestion")
	}
	return s, nil
}
