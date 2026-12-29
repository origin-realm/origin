package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

var errLeaveTaskPeerDecision = errors.New("leave paired task decision")

// DecideTaskPeerLocal is only for the CLI's explicitly loaded task-v1 pair.
// It takes one answer in process, while the native decision holds no writer
// lock, and returns an ordinary, verified action receipt (or zero on leave).
func (e Engine) DecideTaskPeerLocal(ctx context.Context, world, history string, at int, digest string, exchange func([]byte) ([]byte, error)) (LocalActionReceipt, error) {
	if exchange == nil || !strings.HasPrefix(world, "pair-") || e.LocalTaskRuleID != world {
		return LocalActionReceipt{}, bad("paired decision requires the explicitly loaded task-v1 pair")
	}
	choice := &LocalTaskChoice{}
	choice.readPeerReply = func() (string, []byte, error) {
		public, err := e.taskPeerQuestion(ctx, world, history, at, digest)
		if err != nil {
			return "", nil, err
		}
		prompt, err := json.Marshal(public)
		if err != nil {
			return "", nil, err
		}
		if len(prompt) > localQuestionLimit {
			return "", nil, bad("local decision question exceeds the size limit")
		}
		answer, err := exchange(prompt)
		if err != nil {
			return "", nil, err
		}
		action, data, err := decodeTaskPeerReply(answer, public.Question)
		choice.Action = action // The native readback names this exact action in its receipt.
		return action, data, err
	}
	receipt, err := e.DecideTaskLocal(ctx, world, history, LocalTaskDecision{At: at, Digest: digest, Direct: choice}, nil)
	if errors.Is(err, errLeaveTaskPeerDecision) {
		return LocalActionReceipt{}, nil
	}
	return receipt, err
}

type localTaskPeerQuestion struct {
	Question       string          `json:"question"`
	World          string          `json:"world"`
	History        string          `json:"history"`
	At             int             `json:"at"`
	Digest         string          `json:"digest"`
	Position       int             `json:"position"`
	Law            string          `json:"law"`
	View           json.RawMessage `json:"view"`
	Actions        []string        `json:"actions"`
	PeerLaw        string          `json:"peer_law"`
	PeerView       json.RawMessage `json:"peer_view"`
	PeerViewStatus string          `json:"peer_view_status"`
	PeerJudgment   json.RawMessage `json:"peer_judgment,omitempty"`
}

// The native decision has already pinned the original book before asking
// for the reply. Read only its own verified public projection at that same
// head. Never forward the show row, including its event list or payloads.
func (e Engine) taskPeerQuestion(ctx context.Context, world, history string, at int, digest string) (localTaskPeerQuestion, error) {
	var q localTaskPeerQuestion
	err := e.Do(ctx, "show", Request{World: world, History: history}, func(row Row) error {
		if row["world"] != world || row["history"] != history || row["verified"] != true ||
			row["step"] != at || row["head"] != at || row["digest"] != digest {
			return staleLocalHead
		}
		state, stateOK := row["state"].(map[string]any)
		position, posOK := row["position"].(int)
		law, lawOK := state["law"].(string)
		view, viewOK := state["view"].(json.RawMessage)
		actions, actionsOK := state["actions"].([]string)
		peerLaw, peerLawOK := state["peer_law"].(string)
		peerView, peerViewOK := state["peer_view"].(json.RawMessage)
		if !stateOK || !posOK || !lawOK || !viewOK || !actionsOK || !peerLawOK || !peerViewOK ||
			law == peerLaw || object(peerView) != nil {
			return bad("invalid task-v1 pair public projection")
		}
		q = localTaskPeerQuestion{
			World: world, History: history, At: at, Digest: digest, Position: position,
			Law: law, View: view, Actions: actions, PeerLaw: peerLaw, PeerView: peerView,
			PeerViewStatus: "initial",
		}
		if at == 0 {
			return nil
		}

		judgment, err := json.Marshal(state["peer_judgment"])
		if err != nil {
			return err
		}
		var result struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(judgment, &result); err != nil {
			return err
		}
		switch result.Status {
		case "not-triggered":
			q.PeerViewStatus = "not-triggered"
		case "joint", "peer-reported-no-work":
			q.PeerViewStatus = "current-reply"
			q.PeerJudgment = judgment
		default:
			return bad("invalid task-v1 pair judgment")
		}
		return nil
	})
	if err == nil {
		q.Question = nonce()
	}
	return q, err
}

func decodeTaskPeerReply(raw []byte, question string) (string, []byte, error) {
	if len(raw) > LocalReplyLimit || !utf8.Valid(raw) || bytes.ContainsAny(raw, "\r\n") || object(raw) != nil {
		return "", nil, bad("A local two-method response must be a single-line, size-limited UTF-8 JSON object with no duplicate fields")
	}
	var fields map[string]json.RawMessage
	var replyTo, action string
	if json.Unmarshal(raw, &fields) != nil ||
		json.Unmarshal(fields["question"], &replyTo) != nil || replyTo != question {
		return "", nil, bad("A local two-method response must refer to this question; prewritten or old responses are not accepted")
	}
	if len(fields) == 2 && bytes.Equal(fields["leave"], []byte("true")) {
		return "", nil, errLeaveTaskPeerDecision
	}
	data := fields["data"]
	if len(fields) != 2 && (len(fields) != 3 || data == nil) ||
		json.Unmarshal(fields["action"], &action) != nil || action == "" {
		return "", nil, bad("A local two-method response accepts only question, action, and an optional data object, or question with leave:true")
	}
	// The native task input gate checks allowed actions and validates the
	// original data bytes (including nested duplicates and the final limit).
	return action, data, nil
}
