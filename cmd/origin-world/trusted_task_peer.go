package main

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/pack"
)

const taskPeerABI = "task-peer/public-view-reply-v2"
const taskPeerUsage = "Local paired rules: list/run/show/verify/stop --trusted-rule A.star --trusted-peer B.star. Use list to get the new world ID. With run, use --expected-root to specify the verified digest for the full history. B provides observe and uses reply_to in its public view to echo the current data.ref, with decision explicitly set to accept, no-work, or reject."

type taskPeerHost struct {
	primary taskHost
	peer    taskHost
}

type taskPeerState struct {
	Primary  json.RawMessage   `json:"primary"`
	Peer     json.RawMessage   `json:"peer"`
	Judgment *taskPeerJudgment `json:"judgment,omitempty"`
}

type taskPeerJudgment struct {
	Status   string               `json:"status"`
	Laws     []string             `json:"judged_laws"`
	Object   *taskPeerObservation `json:"object,omitempty"`
	Ref      string               `json:"ref,omitempty"`
	Decision string               `json:"decision,omitempty"`
}

type taskPeerObservation struct {
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

func runTaskPeerCLI(ctx context.Context, root, ruleFile, peerFile, expectedRoot string, cmd entry.Command, seen selectedFlags, fields map[string]json.RawMessage, emit entry.Emit) error {
	if ruleFile == "" || peerFile == "" || !worldLocalSelections(seen, fields).only("trusted-rule", "trusted-peer", "expected-root") {
		return entry.Invalid("Use --trusted-peer with --trusted-rule to select two local task-v1 rules. Do not combine them with other local modes")
	}
	if seen["expected-root"] && (cmd.Name != "run" || expectedRoot == "") {
		return entry.Invalid("--expected-root is only for run with paired rules and requires the full verified ledger root")
	}
	if seen["where"] || seen["level"] || seen["keys"] {
		return entry.Invalid("Use show or verify to read all public changes for paired rules. The where, level, and keys filters are not accepted")
	}
	request, err := decodeWorldCLIRequest(cmd, fields)
	if err != nil {
		return err
	}
	host, err := loadTaskPeerHost(ruleFile, peerFile)
	if err != nil {
		return err
	}
	e := host.bind(root)
	switch {
	case cmd.Name == "show":
		return e.ShowWithNativePosition(ctx, request, emit)
	case seen["expected-root"]:
		return e.RunWithExpectedRoot(ctx, request, expectedRoot, emit)
	default:
		return e.Do(ctx, cmd.Name, request, emit)
	}
}

func loadTaskPeerHost(ruleFile, peerFile string) (taskPeerHost, error) {
	primary, err := readTaskPeerLaw(ruleFile)
	if err != nil {
		return taskPeerHost{}, fmt.Errorf("load --trusted-rule: %w", err)
	}
	peer, err := readTaskPeerLaw(peerFile)
	if err != nil {
		return taskPeerHost{}, fmt.Errorf("load --trusted-peer: %w", err)
	}
	if primary.id == peer.id {
		return taskPeerHost{}, entry.Invalid("--trusted-rule and --trusted-peer cannot use the same rule version")
	}
	return taskPeerHost{primary: newTaskHost(primary), peer: newTaskHost(peer)}, nil
}

func (h taskPeerHost) bind(root string) entry.Engine {
	world := h.world()
	return entry.Engine{
		Root: root, LocalTaskRuleID: world.ID,
		Worlds: []func() pack.World{func() pack.World { return world }},
	}
}

func readTaskPeerLaw(path string) (taskLaw, error) {
	source, err := readTrustedSource(path)
	if err != nil {
		return taskLaw{}, err
	}
	return compileTask(source)
}

func (h taskPeerHost) world() pack.World {
	w := h.primary.world()
	ids := taskPeerABI + "\x00" + h.primary.laws[0].id + "\x00" + h.peer.laws[0].id
	digest := sha256.Sum256([]byte(ids))
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:])
	w.ID = "pair-" + strings.ToLower(encoded)
	w.Name = "Local paired rules · task-v1"
	w.Controls = []pack.Control{{Key: "action", Name: "action", Type: "string"}, {Key: "data", Name: "data", Type: "string"}}
	w.EventFields = []string{"peer_judgment", "peer_view"}
	w.Initial = h.initial
	w.Advance = h.advance
	// Door admission is syntax only. Both laws decide under the native writer.
	w.Accepts = func(_ int, _, input []byte) error {
		_, err := taskRequest(input, "action")
		return err
	}
	w.Change = func(_ int, _, _ []byte) ([]byte, error) {
		return nil, fmt.Errorf("the task-peer root does not support forks")
	}
	w.View = h.view
	w.Finished = func(raw []byte) (bool, error) {
		var state taskPeerState
		if err := json.Unmarshal(raw, &state); err != nil {
			return false, err
		}
		return h.primary.finished(state.Primary)
	}
	return w
}

func (h taskPeerHost) initial() ([]byte, error) {
	primary, err := h.primary.world().Initial()
	if err != nil {
		return nil, err
	}
	peer, err := h.peer.world().Initial()
	if err != nil {
		return nil, fmt.Errorf("peer law %s initialization: %w", h.peer.laws[0].id, err)
	}
	return json.Marshal(taskPeerState{Primary: primary, Peer: peer})
}

func (h taskPeerHost) advance(step int, raw, input []byte) ([]byte, error) {
	var state taskPeerState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	before, _, err := h.primary.saved(state.Primary)
	if err != nil {
		return nil, err
	}
	primary, err := h.primary.advance(step, state.Primary, input)
	if err != nil {
		return nil, fmt.Errorf("primary law %s: %w", before.Law, err)
	}
	after, _, err := h.primary.saved(primary)
	if err != nil {
		return nil, err
	}
	unchanged, err := spec.CanonicalEqual(before.View, after.View)
	if err != nil {
		return nil, err
	}
	state.Primary = primary
	state.Judgment = &taskPeerJudgment{Status: "not-triggered", Laws: []string{after.Law}}
	if unchanged {
		return json.Marshal(state)
	}

	// The caller supplies only A's ordinary input. B gets this host-built
	// object from A's actual two public projections, never A's private state.
	object := taskPeerObservation{Before: before.View, After: after.View}
	peerLaw := h.peer.laws[0].id
	basis, err := spec.CanonicalBytes([]any{taskPeerABI, after.Law, peerLaw, step, object.Before, object.After})
	if err != nil {
		return nil, fmt.Errorf("peer law %s was not called at step %d: could not bind the public change: %w", peerLaw, step, err)
	}
	ref := fmt.Sprintf("peer-reply-v2:%x", sha256.Sum256(basis))
	peerInput, err := h.peerInput(state.Peer, ref, object)
	if err != nil {
		return nil, fmt.Errorf("peer law %s was not called at step %d: %w", peerLaw, step, err)
	}
	peer, err := h.peer.advance(step, state.Peer, peerInput)
	if err != nil {
		// The original advance path can fail before the script runs, or the
		// rule can return an execution/legacy error. Neither is a reply.
		return nil, fmt.Errorf("peer law %s: observe produced no usable result at step %d: %w", peerLaw, step, err)
	}
	peerAfter, _, err := h.peer.saved(peer)
	if err != nil {
		return nil, err
	}
	var reply map[string]any
	if err := json.Unmarshal(peerAfter.View, &reply); err != nil {
		return nil, err
	}
	replyTo, _ := reply["reply_to"].(string)
	decision, _ := reply["decision"].(string)
	if replyTo != ref {
		return nil, fmt.Errorf("peer law %s did not give a valid reply at step %d: public view must echo the current ref as reply_to", peerLaw, step)
	}
	var status string
	switch decision {
	case "accept":
		status = "joint"
	case "no-work":
		status = "peer-reported-no-work"
	case "reject":
		return nil, fmt.Errorf("peer law %s explicitly rejected step %d (reply_to %s)", peerLaw, step, ref)
	default:
		return nil, fmt.Errorf("peer law %s did not give a valid reply at step %d: public view must set decision to accept, no-work, or reject", peerLaw, step)
	}
	state.Peer = peer
	state.Judgment = &taskPeerJudgment{
		Status: status, Laws: []string{after.Law, peerAfter.Law}, Object: &object, Ref: ref, Decision: decision,
	}
	return json.Marshal(state)
}

// peerInput checks the host's ordinary action and request gates without
// running B. The actual invocation still goes through taskHost.advance.
func (h taskPeerHost) peerInput(previous []byte, ref string, object taskPeerObservation) ([]byte, error) {
	peer, _, err := h.peer.saved(previous)
	if err != nil {
		return nil, err
	}
	if peer.Done {
		return nil, fmt.Errorf("task is already done")
	}
	if !slices.Contains(peer.Actions, "observe") {
		return nil, fmt.Errorf("observe is not offered")
	}
	notice, err := json.Marshal(map[string]any{"ref": ref, "before": object.Before, "after": object.After})
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(map[string]string{"action": "observe", "data": string(notice)})
	if err != nil {
		return nil, err
	}
	if _, err := taskRequest(input, "action"); err != nil {
		return nil, fmt.Errorf("host request could not be delivered: %w", err)
	}
	return input, nil
}

func (h taskPeerHost) view(raw []byte) (map[string]any, error) {
	var state taskPeerState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, err
	}
	primary, _, err := h.primary.saved(state.Primary)
	if err != nil {
		return nil, err
	}
	peer, _, err := h.peer.saved(state.Peer)
	if err != nil {
		return nil, err
	}
	view := map[string]any{
		"law": primary.Law, "view": primary.View, "actions": primary.Actions, "done": primary.Done,
		"peer_law": peer.Law, "peer_view": peer.View, "peer_abi": taskPeerABI,
	}
	if state.Judgment != nil {
		view["peer_judgment"] = state.Judgment
	}
	return view, nil
}

func plainTaskPeerView(row entry.Row, state map[string]any) string {
	line := fmt.Sprintf("%s/%s step %d (ledger entry %d). A %s: %s; B %s: %s.",
		row["world"], row["history"], row["step"], row["position"],
		state["law"], compact(state["view"]), state["peer_law"], compact(state["peer_view"]))
	if judgment, ok := state["peer_judgment"].(*taskPeerJudgment); ok {
		line += "\n" + map[string]string{
			"not-triggered":         "Only A was evaluated: the public content did not change, so B was not triggered.",
			"joint":                 "B explicitly replied accept to A's public change at this step.",
			"peer-reported-no-work": "B explicitly replied no-work to A's public change at this step.",
		}[judgment.Status]
		if judgment.Object != nil {
			line += fmt.Sprintf(" Public change: %s → %s. Reply reference: %s.", compact(judgment.Object.Before), compact(judgment.Object.After), judgment.Ref)
		}
	}
	if anchor, ok := row["position_digest"].(entry.Row); ok {
		line += fmt.Sprintf("\nOriginal root at this step: %s", anchor["digest"])
	}
	if digest, ok := row["digest"].(string); ok {
		line += "\nVerified full history root: " + digest
	}
	return line
}
