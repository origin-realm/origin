package house

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	bridge "github.com/origin-realm/origin/bridge/v1"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

type choice struct {
	Task string `json:"task"`
}
type review struct {
	Approved Approval `json:"approved"`
	Reason   string   `json:"reason,omitempty"`
}

func (h *host) run(ctx context.Context) error {
	started := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		last, found := h.log.last("wake", "")
		done, _ := h.log.last("wake-closed", "")
		if !found || done.Wake == last.Wake {
			if h.finished() {
				return h.seal()
			}
			if started == h.wakes {
				return nil
			}
			next := h.nextWake(last.Wake + 1)
			if len(next.Picks) == 0 {
				if h.view.IntakeClosed() && slices.ContainsFunc(h.view.Rows(), func(row oh.Row) bool {
					return row.Status != oh.Passed && row.Status != oh.Pending
				}) {
					return exitStatus{5, fmt.Sprintf("acceptance ledger line %d closes new claims; unclaimed tasks cannot start, but another family may still review existing submissions", len(h.view.Log))}
				}
				return nil
			}
			if err := h.log.add(next); err != nil {
				return err
			}
			last = h.log.rows[len(h.log.rows)-1]
			started++
		}
		err := h.doWake(ctx, last)
		var rejected badRequestError
		if err != nil && !errors.As(err, &rejected) {
			return err
		}
		if closeErr := h.log.add(event{Kind: "wake-closed", Who: last.Who, Wake: last.Wake}); closeErr != nil || err != nil {
			return errors.Join(err, closeErr)
		}
	}
}

func (h *host) finished() bool {
	for _, r := range h.view.Rows() {
		if r.Status != oh.Passed {
			return false
		}
	}
	return true
}

func (h *host) seal() error {
	if _, ok := h.log.last("sealed", ""); ok {
		return nil
	}
	return h.log.add(event{Kind: "sealed", Reason: "acceptance volume digest " + h.view.Digest})
}

func (h *host) nextWake(n int) event {
	r := event{Kind: "wake", Who: h.nextResident(n, nil), Family: "anthropic", Wake: n, Model: h.model(), Deep: true, Replan: true, Handoff: true}
	if h.fake {
		r.Family = "fake-maker"
	}
	rows := h.rows()
	canClaim := h.researchCanClaim(0)
	canTake := func(t task) bool {
		return h.researchCanTake(t, rows)
	}
	if last, ok := h.lastBadRequest(n - 1); canClaim && ok && last.Entry == "" {
		if t, found := findTask(h.config.Tasks, last.Task); found && canTake(t) {
			r.Picks = []string{t.ID}
			if next := h.offerWake(r); len(next.Picks) > 0 {
				return next
			}
			r.Picks = nil
		}
	}
	for _, t := range h.config.Tasks {
		if h.fake && rows[t.ID].Status == oh.Pending && !h.waitingForReviewer(rows[t.ID]) {
			r.Task = t.ID // Review-only recovery; don't ask for another submission.
			if h.config.WaitByTopic {
				r.Who, r.Family = "fake-reviewer", "fake-independent"
			}
			r.Picks = []string{t.ID}
			return r
		}
	}
	if !canClaim {
		return r
	}
	for _, t := range h.config.Tasks {
		if canTake(t) {
			r.Picks = append(r.Picks, t.ID)
			if len(r.Picks) == 3 {
				break
			}
		}
	}
	return h.offerWake(r)
}

func (h *host) researchCanClaim(unfinishedPicks int) bool {
	claims := unfinishedPicks
	for _, e := range h.log.rows {
		if e.Kind == "packet-claim" {
			claims++
		}
	}
	return !h.view.IntakeClosed() && len(h.view.Log)+claims < closeAt
}

func (h *host) researchCanTake(t task, rows map[string]oh.Row) bool {
	row := rows[t.ID]
	return row.Status != oh.Passed && row.Status != oh.Pending && !h.refused(t.ID) &&
		!slices.ContainsFunc(t.Question.Needs, func(dep string) bool { return rows[dep].Status != oh.Passed })
}

const refusedReason = "the model returned a refusal; this task will not be assigned again"

type badRequestError struct{}

func (badRequestError) Error() string {
	return "service declined the request (HTTP 400)"
}

func isBadRequest(e event) bool {
	return e.Kind == "http-400" || e.Kind == "declined" && strings.HasPrefix(e.Reason, "service declined the request (HTTP 400)")
}

func (h *host) lastBadRequest(wake int) (event, bool) {
	for i := len(h.log.rows) - 1; i >= 0; i-- {
		e := h.log.rows[i]
		if e.Wake == wake && isBadRequest(e) {
			return e, true
		}
	}
	return event{}, false
}

// Model refusals and unfittable handoffs still seal immediately. Only a
// known HTTP 400 releases the reservation and allows one fresh work attempt.
func (h *host) refused(id string) bool {
	if id == "" {
		return false
	}
	return h.badRequestCount(id) >= 2 || slices.ContainsFunc(h.log.rows, func(e event) bool {
		return e.Task == id && e.Entry == "" && (e.Kind == "handoff-declined" || e.Kind == "declined" && !isBadRequest(e))
	})
}

func (h *host) badRequestCount(id string) int {
	failed := make(map[string]struct{})
	for _, e := range h.log.rows {
		if e.Task == id && e.Entry == "" && isBadRequest(e) {
			failed[e.Request] = struct{}{}
		}
	}
	return len(failed)
}

func reviewID(row oh.Row) string { return "review/" + string(row.Ticket) }

func inAttempt(request, first string) bool {
	return request == first || strings.HasPrefix(request, first+"/retry")
}

func (h *host) reviewRequest(row oh.Row) string {
	id := reviewID(row)
	if slices.ContainsFunc(h.log.rows, func(e event) bool { return inAttempt(e.Request, id) && isBadRequest(e) }) {
		return id + "/reopen"
	}
	return id
}

func (h *host) waitingForReviewer(row oh.Row) bool {
	id := h.reviewRequest(row)
	return slices.ContainsFunc(h.log.rows, func(e event) bool {
		return inAttempt(e.Request, id) && (e.Kind == "unknown" || e.Kind == "invalid-review" || e.Kind == "declined" || e.Kind == "http-400")
	})
}

func (h *host) nextResident(wake int, eligible func(string) bool) string {
	residents := h.config.Residents
	rotation := 1 + (wake-1)%residents
	name := func(i int) string { return fmt.Sprintf("resident-%02d", i) }
	if eligible == nil {
		eligible = func(string) bool { return true }
	}
	level := make(map[string]int, residents)
	for _, row := range h.view.Rows() {
		if row.Status == oh.Passed {
			level[row.Submission.By.Name]++
		}
	}
	pick := ""
	for i := 0; i < residents; i++ {
		candidate := name(1 + (rotation+i-1)%residents)
		if !eligible(candidate) {
			continue
		}
		if wake <= residents {
			return candidate // Let available households establish a record before ranking.
		}
		if pick == "" || wake%5 == 0 && level[candidate] < level[pick] ||
			wake%5 != 0 && level[candidate] > level[pick] {
			pick = candidate
		}
	}
	return pick
}

func (h *host) doWake(ctx context.Context, wake event) error {
	if _, stopped := h.lastBadRequest(wake.Wake); stopped {
		return badRequestError{} // A cut between recording the 400 and closing the wake.
	}
	if wake.Task != "" {
		return h.verify(ctx, wake, wake.Task)
	}
	if declined, ok := h.log.last("handoff-declined", ""); ok && declined.Wake == wake.Wake {
		return nil
	}
	var claim event
	for i := len(h.log.rows) - 1; i >= 0; i-- {
		e := h.log.rows[i]
		if e.Kind == "packet-claim" && e.Wake == wake.Wake {
			claim = e
			break
		}
	}
	if claim.Task == "" {
		var err error
		claim, err = h.claim(ctx, wake)
		if err != nil || claim.Task == "" {
			return err
		}
	}
	if wasted, ok := h.log.last("retract", claim.Task); ok && wasted.Wake == wake.Wake {
		return nil
	}
	t, _ := findTask(h.config.Tasks, claim.Task)
	row := h.rows()[t.ID]
	if row.Status == oh.Passed {
		return nil
	}
	// A durable submission is enough to skip all work-side interface calls.
	if row.Status == oh.Pending {
		return h.verify(ctx, wake, t.ID)
	}
	if sent, ok := h.log.last("submit-intent", t.ID); ok && sent.Wake == wake.Wake && row.Submission != nil &&
		oh.Digest(oh.Entry{Task: t.ID, Submission: row.Submission}) == sent.Entry {
		return nil // A verdict for this exact attempt was already recorded.
	}
	p, err := buildPacket(ctx, h.lib, h.config, h.source, claim, h.log.rows[:claim.Line-1])
	if err != nil {
		return err
	}
	_, computed, err := packetBytes(p)
	if err != nil || computed != claim.Ref {
		return errors.New("the claim packet does not match the original")
	}
	answer, reason, err := h.doWork(ctx, wake, t, p)
	if errors.Is(err, errUnconfirmedReturn) {
		return nil // No proven return or hand-in. Only close the scheduling wake.
	}
	if err != nil {
		return err
	}
	if reason != "" {
		if row.Submission == nil && row.Status != oh.Blocked {
			waste := oh.Waste{By: oh.Actor{Name: claim.Who, Family: claim.Family}, Reason: reason}
			if err := h.append(oh.Entry{Task: t.ID, Waste: &waste}); err != nil {
				return err
			}
		}
		return h.log.add(event{Kind: "retract", Task: t.ID, Who: claim.Who, Wake: wake.Wake, Reason: reason})
	}
	entry, staged, err := h.prepareHandIn(ctx, t, claim, answer)
	if err != nil {
		return err
	}
	if sent, ok := h.log.last("submit-intent", t.ID); !ok || sent.Wake != wake.Wake || sent.Request != staged.Request {
		if err := h.log.add(staged); err != nil {
			return err
		}
	}
	if err := h.append(entry); err != nil {
		return err
	}
	return h.verify(ctx, wake, t.ID)
}

func (h *host) prepareHandIn(ctx context.Context, t task, claim event, answer work) (oh.Entry, event, error) {
	ref, err := h.lib.put(ctx, answer)
	if err != nil {
		return oh.Entry{}, event{}, err
	}
	submission, err := h.makeSubmission(ctx, t, claim, answer, ref)
	if err != nil {
		return oh.Entry{}, event{}, err
	}
	entry := oh.Entry{Task: t.ID, Submission: &submission}
	staged := event{Kind: "submit-intent", Task: t.ID, Who: claim.Who, Wake: claim.Wake, Entry: oh.Digest(entry), Ref: ref, NextWait: answer.NextWait}
	if h.config.WaitByTopic {
		// A later resubmission can carry the same content ID: only this
		// formal acceptance step can publish this particular instruction.
		staged.Request = ledgerStep(len(h.view.Log) + 1)
	}
	return entry, staged, nil
}

func (h *host) model() string {
	if h.fake {
		return h.fakeVersion
	}
	return haiku
}

func (h *host) claim(ctx context.Context, wake event) (event, error) {
	var candidates []task
	for _, id := range wake.Picks {
		t, _ := findTask(h.config.Tasks, id)
		if wake.Handoff {
			t.Question.Words = TaskPreview(t.Question.Words)
		}
		candidates = append(candidates, t)
	}
	var prior []event
	if wake.Replan {
		prior = h.log.rows[:wake.Line-1]
	}
	if handsIn(h.config.Tools) && len(candidates) == 1 {
		return h.take(ctx, wake, candidates[0].ID) // Nothing to choose; don't pay to ask.
	}
	request, err := proposalPrompt(candidates, prior)
	if err == nil && wake.Return != nil {
		wrapped := struct {
			Candidates json.RawMessage `json:"candidates"`
			Return     *waitNotice     `json:"wait_receipt"`
		}{json.RawMessage(request), wake.Return}
		var data []byte
		data, err = json.Marshal(wrapped)
		request = string(data)
	}
	if err != nil {
		return event{}, err
	}
	instruction := "Choose one task. Reply only with JSON: {\"task\":\"TASK_ID\"}."
	if wake.Return != nil {
		instruction += " wait_receipt explains why you are being invited now; choose only from candidates."
	}
	body := payload{Model: wake.Model, MaxTokens: 128, Geo: "global",
		System:   []block{{Type: "text", Text: instruction}},
		Messages: []message{prompt(request)},
	}
	if wake.Deep {
		body.MaxTokens = maxTokens
		body.Thinking = &thinking{Type: "adaptive", Display: "summarized"}
	}
	response, err := h.ask(ctx, wake, "select", 1, task{}, body)
	var rejected seatbudget.Rejection
	if errors.Is(err, seatbudget.ErrUncertain) || errors.As(err, &rejected) {
		return event{}, nil // logged; next wake is a different request.
	}
	if err != nil {
		return event{}, err
	}
	if response.Stop == "refusal" {
		if logErr := h.log.add(event{Kind: "declined", Who: wake.Who, Wake: wake.Wake, Request: fmt.Sprintf("wake%d/select/1", wake.Wake), Reason: "the model returned a refusal during task selection; stopping" + refusalDetail(response.Details)}); logErr != nil {
			return event{}, logErr
		}
		return event{}, errors.New("the model returned a refusal during task selection; stopping")
	}
	text, err := plainText(response)
	var selected choice
	if err != nil || decode([]byte(text), &selected) != nil || !slices.Contains(wake.Picks, selected.Task) {
		return event{}, h.log.add(event{Kind: "invalid-selection", Who: wake.Who, Wake: wake.Wake, Reason: "invalid task-selection response"})
	}
	return h.take(ctx, wake, selected.Task)
}

func (h *host) take(ctx context.Context, wake event, id string) (event, error) {
	claim := event{Kind: "packet-claim", Task: id, Who: wake.Who, Family: wake.Family, Model: wake.Model, Wake: wake.Wake, Line: len(h.log.rows) + 1, Deep: wake.Deep, Handoff: wake.Handoff}
	p, err := buildPacket(ctx, h.lib, h.config, h.source, claim, h.log.rows)
	if errors.Is(err, errHandoffTooLarge) {
		declined := event{Kind: "handoff-declined", Task: id, Who: wake.Who, Wake: wake.Wake, Reason: err.Error()}
		if err := h.log.add(declined); err != nil {
			return event{}, err
		}
		fmt.Fprintf(h.output, "Task %s: %s\n", id, declined.Reason)
		return event{}, nil
	}
	if err != nil {
		return event{}, err
	}
	_, claim.Ref, err = packetBytes(p)
	if err != nil {
		return event{}, err
	}
	return claim, h.log.add(claim)
}

func (h *host) doWork(ctx context.Context, wake event, t task, p packet) (work, string, error) {
	var exact string
	var err error
	if wake.Handoff {
		exact, err = taskPrompt(p)
	} else {
		var wire []byte
		wire, err = taskPromptBytes(p) // An already-started wake keeps its request digest.
		exact = string(wire)
	}
	if err != nil {
		return work{}, "", err
	}
	system, err := commonPrompt(p)
	if err != nil {
		return work{}, "", err
	}
	body := payload{Model: p.Model, MaxTokens: 2048, Geo: "global", System: system, Messages: []message{prompt(exact)}, Tools: p.Tools}
	rounds := 12
	if wake.Deep {
		body.MaxTokens = maxTokens
		body.Thinking = &thinking{Type: "adaptive", Display: "summarized"}
		rounds = roundLimit
	}
	direct, misses := handsIn(p.Tools), 0
	if direct {
		// The service moves this breakpoint to the end of the growing conversation.
		body.Cache = &cacheControl{Type: "ephemeral"}
	}
	for turn := 1; turn <= rounds; turn++ {
		result, err := h.ask(ctx, wake, "work", turn, t, body)
		if h.unconfirmedReturn(wake, err) {
			return work{}, "", errUnconfirmedReturn
		}
		if errors.Is(err, seatbudget.ErrUncertain) {
			return work{}, "request completion is unknown; no resend", nil
		}
		var rejected seatbudget.Rejection
		if errors.As(err, &rejected) {
			return work{}, rejected.Error(), nil
		}
		if err != nil {
			return work{}, "", err
		}
		if result.Stop == "refusal" {
			if !h.refused(t.ID) {
				if err := h.log.add(event{Kind: "declined", Task: t.ID, Who: wake.Who, Wake: wake.Wake, Request: fmt.Sprintf("wake%d/work/%d", wake.Wake, turn), Reason: refusedReason + refusalDetail(result.Details)}); err != nil {
					return work{}, "", err
				}
			}
			return work{}, refusedReason, nil
		}
		if direct {
			answer, next, bad, err := h.directTurn(ctx, wake, t, turn, result)
			if err != nil || bad != "" || answer != nil {
				if answer == nil {
					answer = &work{}
				}
				return *answer, bad, err
			}
			if next.missed {
				if misses++; misses == handInMisses {
					return work{}, fmt.Sprintf("submission rejected after %d attempts: %s", misses, next.why), nil
				}
			}
			body.Messages = append(body.Messages, message{Role: "assistant", Content: result.Content}, message{Role: "user", Content: next.content})
			continue
		}
		if result.Stop == "tool_use" && turn < rounds {
			results, bad, err := h.toolResults(ctx, wake, t.ID, turn, result, h.research(wake, t, result))
			if err != nil || bad != "" {
				return work{}, bad, err
			}
			body.Messages = append(body.Messages, message{Role: "assistant", Content: result.Content}, message{Role: "user", Content: results})
			continue
		}
		text, err := plainText(result)
		var answer work
		if err != nil || decode([]byte(text), &answer) != nil || len(answer.Evidence) == 0 || len(answer.Evidence) > 16 ||
			len(answer.Note) > 2000 || len(answer.Conclusion) > 2000 || (wake.Deep && strings.TrimSpace(answer.Conclusion) == "") {
			return work{}, "invalid submission response or turn limit reached", nil
		}
		return answer, "", nil
	}
	return work{}, "turn limit reached", nil
}

type followUp struct {
	content []block
	missed  bool
	why     string
}

// directTurn handles one reply in a volume that hands in through a tool.
// Everything it returns follows from the stored reply, so a restart repeats it.
func (h *host) directTurn(ctx context.Context, wake event, t task, turn int, result reply) (*work, followUp, string, error) {
	switch result.Stop {
	case "end_turn":
		if _, err := plainText(result); err != nil {
			return nil, followUp{}, "the response contains no usable content", nil
		}
		return nil, followUp{content: prompt("No submission received. When you are ready, call hand_in by itself.").Content, missed: true, why: "hand_in was not called"}, "", nil
	case "tool_use":
	default: // A cut-off reply may hold half a tool call. Never run it.
		return nil, followUp{}, "response stopped at " + clip(result.Stop, 40), nil
	}
	results, bad, err := h.toolResults(ctx, wake, t.ID, turn, result, h.research(wake, t, result))
	if err != nil || bad != "" {
		return nil, followUp{}, bad, err
	}
	next := followUp{content: results}
	for _, b := range result.Content {
		if b.Type != "tool_use" || b.Name != handIn {
			continue
		}
		i := slices.IndexFunc(results, func(r block) bool { return r.ToolID == b.ID })
		if !results[i].IsError {
			answer, err := h.receiveFromWake(wake, t, b.Input)
			return &answer, followUp{}, "", err
		}
		next.missed, next.why = true, results[i].Content
	}
	return nil, next, "", nil
}

func stopCategory(raw json.RawMessage) string {
	var d struct {
		Category string `json:"category"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	return d.Category
}

func refusalDetail(raw json.RawMessage) string {
	if category := stopCategory(raw); category != "" {
		return " (" + clip(category, 60) + ")"
	}
	return ""
}

// A toolRunner answers one call: the text, the tool name to record, whether it
// failed, and a host error that must stop the run.
type toolRunner func(name string, input json.RawMessage) (answer, known string, failed bool, err error)

// A stored answer is replayed as is, so a resumed wake sends what it sent.
func (h *host) toolResults(ctx context.Context, wake event, id string, turn int, result reply, run toolRunner) ([]block, string, error) {
	seen := map[string]bool{}
	var responses []block
	for _, b := range result.Content {
		if b.Type == "text" || b.isThinking() {
			continue
		}
		if len(seen) == 16 {
			return nil, "unexpected number of tool responses", nil
		}
		if b.Type != "tool_use" || !taskID.MatchString(b.ID) || seen[b.ID] || len(b.Input) == 0 || string(b.Input)[0] != '{' {
			return nil, "invalid tool response", nil
		}
		seen[b.ID] = true
		var row block
		key := fmt.Sprintf("wake%d/work/%d/%s", wake.Wake, turn, b.ID)
		if i := slices.IndexFunc(h.log.rows, func(e event) bool { return e.Kind == "tool" && e.Request == key }); i >= 0 {
			if err := h.lib.get(ctx, h.log.rows[i].Ref, &row); err != nil {
				return nil, "", err
			}
		} else {
			answer, known, failed, err := run(b.Name, b.Input)
			if err != nil {
				return nil, "", err
			}
			row = block{Type: "tool_result", ToolID: b.ID, Content: answer, IsError: failed}
			ref, err := h.lib.put(ctx, row)
			if err != nil {
				return nil, "", err
			}
			if err := h.log.add(event{Kind: "tool", Task: id, Who: wake.Who, Wake: wake.Wake, Request: key, Ref: ref, Reason: known}); err != nil {
				return nil, "", err
			}
		}
		responses = append(responses, row)
	}
	if len(responses) == 0 {
		return nil, "no tool calls in the response", nil
	}
	return responses, "", nil
}

// research runs the house's own tools for one reply.
func (h *host) research(wake event, t task, result reply) toolRunner {
	calls := 0
	for _, b := range result.Content {
		if b.Type == "tool_use" {
			calls++
		}
	}
	return func(name string, input json.RawMessage) (string, string, bool, error) {
		var answer string
		var toolErr error
		switch {
		case name != handIn || !handsIn(h.config.Tools):
			answer, toolErr = runTool(h.source, t, name, input, h.config.Paged)
		case calls > 1:
			toolErr = errors.New("not accepted: call hand_in by itself and wait for the result before submitting again")
		default:
			if _, toolErr = h.receiveFromWake(wake, t, input); toolErr == nil {
				answer = "accepted"
			}
		}
		if toolErr != nil && answer == "" {
			answer = toolErr.Error()
		}
		return answer, knownTool(name), toolErr != nil, nil
	}
}

func knownTool(name string) string {
	if name == "run_check" { // Volumes opened before hand_in.
		return name
	}
	for _, t := range tools {
		if t.Name == name {
			return name
		}
	}
	return "unknown tool"
}

func (h *host) verify(ctx context.Context, wake event, id string) error {
	row := h.rows()[id]
	if row.Status != oh.Pending || !h.fake || h.waitingForReviewer(row) {
		return nil
	}
	t, _ := findTask(h.config.Tasks, id)
	answer, err := h.submittedAnswer(ctx, t, *row.Submission)
	if err != nil {
		return err
	}
	// Keep the wire shape for prior tickets, which may have a durable request.
	judgeInput := h.reviewEvidence(row, t, answer)
	data, err := json.Marshal(judgeInput)
	if err != nil {
		return err
	}
	instruction := "Check the question and confirm the submission’s quotations verbatim. Reply only with {\"approved\":true} or {\"approved\":false,\"reason\":\"REASON\"}."
	if answer.Conclusion != "" {
		instruction = "Use the pinned source to check whether the conclusion answers the question, then verify the quotations verbatim. " + instruction
	}
	body := payload{Model: reviewModel, MaxTokens: 128,
		System:   []block{{Type: "text", Text: instruction}},
		Messages: []message{prompt(string(data))}}
	out, err := h.ask(ctx, wake, "review", 1, t, body)
	var rejected seatbudget.Rejection
	if errors.Is(err, seatbudget.ErrUncertain) || errors.As(err, &rejected) {
		return nil // Keep the original submission pending a separate manual verdict.
	}
	if err != nil {
		return err
	}
	var decision review
	txt, err := plainText(out)
	if err != nil || decode([]byte(txt), &decision) != nil || decision.Approved.Value == nil {
		return h.log.add(event{Kind: "invalid-review", Task: id, Who: "fake-reviewer", Wake: wake.Wake,
			Request: h.reviewRequest(row), Reason: "the review did not contain an explicit verdict; this submission remains pending review by another family"})
	}
	return h.recordReview(ctx, row, t, answer, ReviewDecision{
		By: oh.Actor{Name: "fake-reviewer", Family: "fake-independent"}, DecidedBy: "fake-reviewer", Approved: *decision.Approved.Value,
	})
}

func (h *host) recordReview(ctx context.Context, row oh.Row, t task, answer work, decision ReviewDecision) error {
	sub := row.Submission
	code, checked := 0, fmt.Sprintf("checked %d quotations verbatim", len(answer.Evidence))
	if err := checkEvidence(h.source, t, answer); err != nil {
		code, checked = 1, err.Error()
	}
	receiptOutput, err := h.lib.put(ctx, checked)
	if err != nil {
		return err
	}
	receipt := oh.NewReceipt(sub.Commit, sub.Tree, t.Question.Check, code, stripDigest(receiptOutput))
	reason := "passed"
	if code != 0 {
		reason = checked
	} else if !decision.Approved {
		reason = "rejected by another family"
		if decision.Reason != "" {
			reason = decision.Reason
		}
	}
	verification := oh.Verification{
		Submission: row.Ticket, Commit: sub.Commit, Tree: sub.Tree, By: decision.By,
		DecidedBy: decision.DecidedBy, Approved: decision.Approved && code == 0, Reason: reason, After: &receipt,
	}
	return h.append(oh.Entry{Task: t.ID, Verification: &verification})
}

// Manual review can arrive before the host restarts. Recover the independent
// request's bill (or missing receipt) before the submission leaves the queue.
func (h *host) restoreReviewPayment(row oh.Row) error {
	if !h.config.Fake {
		return nil // Real reviews are offline and have no hosted request.
	}
	first := h.reviewRequest(row)
	if slices.ContainsFunc(h.log.rows, func(e event) bool {
		return inAttempt(e.Request, first) && (e.Kind == "unknown" || e.Kind == "settled" || e.Kind == "declined" || e.Kind == "http-400")
	}) {
		return nil
	}
	meter, err := seatbudget.OpenMeter(filepath.Join(h.dir, "budget"), "0")
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		id := attemptID(first, attempt)
		paid, found, err := meter.Lookup(id)
		if !found {
			return err
		}
		if _, retry := retryReason(err); retry {
			continue // The reservation for this try was returned.
		}
		wake, _ := h.log.last("wake", "")
		report := event{Task: row.Task, Who: "fake-reviewer", Family: "fake-independent", Model: reviewModel,
			Wake: wake.Wake, Request: id, Entry: row.Ticket}
		if err := setPaymentEvent(&report, paid, err); err != nil {
			return err
		}
		return h.log.add(report)
	}
}

func setPaymentEvent(report *event, paid seatbudget.MeteredAnswer, err error) error {
	report.Hold = paid.ReservedNanoUSD
	var rejected seatbudget.Rejection
	switch {
	case errors.Is(err, seatbudget.ErrBudget):
		report.Kind = "budget-exhausted"
	case errors.As(err, &rejected):
		report.Kind, report.Reason = "declined", rejected.Error()+"; reservation released"
		if rejected.Status == http.StatusBadRequest {
			report.Kind = "http-400"
		}
	case errors.Is(err, seatbudget.ErrUncertain):
		report.Kind, report.Reason = "unknown", "a reservation exists without a complete usable response; no resend"
		if report.Entry != "" {
			report.Reason += "; this submission remains pending review by another family"
		}
	case err != nil:
		return err
	default:
		report.Kind, report.Paid = "settled", paid.ChargeNanoUSD
	}
	return nil
}

func retryReason(err error) (string, bool) {
	var refused seatbudget.Rejection
	if !errors.As(err, &refused) || refused.RetryAt == 0 {
		return "", false
	}
	if refused.BeforeSend {
		return "connection not established; waiting to reconnect", true
	}
	if refused.Status == http.StatusTooManyRequests {
		return "HTTP 429; retrying when the rate limit lifts", true
	}
	return "", false
}

func attemptID(first string, attempt int) string {
	if attempt == 1 {
		return first
	}
	return first + fmt.Sprintf("/retry%d", attempt)
}

func (h *host) ask(ctx context.Context, wake event, phase string, turn int, t task, body payload) (reply, error) {
	for attempt := 1; ; attempt++ {
		answer, err := h.askAttempt(ctx, wake, phase, turn, t, body, attempt)
		var refusal seatbudget.Rejection
		if errors.As(err, &refusal) && refusal.Status == http.StatusBadRequest {
			return reply{}, badRequestError{}
		}
		reason, retry := retryReason(err)
		if !wake.Handoff || !retry {
			return answer, err
		}
		fmt.Fprintln(h.output, reason)
	}
}

func (h *host) askAttempt(ctx context.Context, wake event, phase string, turn int, t task, body payload, attempt int) (reply, error) {
	id := fmt.Sprintf("wake%d/%s/%d", wake.Wake, phase, turn)
	var ticket oh.Ref
	if phase == "review" {
		row := h.rows()[t.ID]
		id, ticket = h.reviewRequest(row), row.Ticket
	}
	id = attemptID(id, attempt)
	c := call{ID: id, Phase: phase, Picks: wake.Picks, Task: t, Source: h.source, Body: body, Legacy: !wake.Deep, KeepDetails: handsIn(h.config.Tools) || h.config.Counter != nil}
	if wake.Handoff {
		c.Attempt = attempt
	}
	wire, err := json.Marshal(body)
	if err != nil || len(wire) > maxRequest {
		return reply{}, errors.New("provider input exceeds this volume’s source material limit")
	}
	identity := wake.Who
	family := wake.Family
	if phase == "review" {
		identity, family = "fake-reviewer", "fake-independent"
	}
	report := event{Task: t.ID, Who: identity, Family: family, Model: body.Model, Wake: wake.Wake, Request: id, Entry: ticket}
	version := "haiku-5-5"
	if h.fake {
		version = "fake-v1"
	}
	if err := h.waitForRateLimit(ctx, id, attempt == 1); err != nil {
		return reply{}, err
	}
	var rateLimit time.Time
	sent, why := false, "response received but not recorded (reservation exceeded, possible credential, or disk write failed)"
	if h.reserveNext > 0 {
		c.Reserve = h.reserveNext
	}
	paid, err := h.meter.Exchange(ctx, id, string(stripDigest(bridge.DigestBytes(wire))), h.api.reserve(c), version,
		func(ctx context.Context) (string, int64, error) {
			sent = true
			h.log.checkpoint("reserved-before-send")
			answer, charge, until, err := h.api.exchange(ctx, c, wire)
			h.log.checkpoint("received-before-recording")
			rateLimit = until
			if err != nil {
				why = err.Error()
				return "", 0, err
			}
			b, err := json.Marshal(answer)
			return string(b), charge, err
		})
	var rejected seatbudget.Rejection
	if errors.As(err, &rejected) && rejected.RetryAt != 0 {
		rateLimit = time.Unix(rejected.RetryAt, 0)
	}
	if rateLimit.After(time.Now()) {
		if logErr := h.logRateLimit(id, rateLimit); logErr != nil {
			return reply{}, logErr
		}
	}
	if logErr := setPaymentEvent(&report, paid, err); logErr != nil {
		return reply{}, logErr
	}
	if wake.Handoff && rejected.Status == 429 {
		report.Kind = "rate-limited"
	}
	if wake.Handoff && rejected.BeforeSend {
		report.Kind = "not-connected"
	}
	if report.Kind == "unknown" {
		if !sent {
			why = "no new request was sent; the ledger holds a reservation for an earlier request with no recorded result"
		}
		report.Reason += "; reason: " + why
	}
	i := slices.IndexFunc(h.log.rows, func(e event) bool { return e.Request == id && e.Kind == report.Kind })
	if i < 0 {
		if logErr := h.log.add(report); logErr != nil {
			return reply{}, logErr
		}
		i = len(h.log.rows) - 1
	}
	if report.Kind == "budget-exhausted" {
		fmt.Fprintf(h.output, "budget cap reached at line %d (%s, task %s): %s\n", h.log.rows[i].Line, id, t.ID, err)
	}
	if err != nil {
		return reply{}, err
	}
	var answer reply
	if err := decode([]byte(paid.Text), &answer); err != nil {
		return reply{}, errors.New("cannot retrieve the original response for the settled request")
	}
	return answer, nil
}

func (h *host) logRateLimit(id string, until time.Time) error {
	if e, ok := h.log.last("rate-limit", ""); ok {
		n, _ := strconv.ParseInt(e.Reason, 10, 64)
		if n >= until.Unix() {
			return nil
		}
	}
	return h.log.add(event{Kind: "rate-limit", Reason: strconv.FormatInt(until.Unix(), 10), Request: id})
}

func (h *host) waitForRateLimit(ctx context.Context, request string, announce bool) error {
	e, ok := h.log.last("rate-limit", "")
	if !ok {
		return nil
	}
	n, _ := strconv.ParseInt(e.Reason, 10, 64)
	duration := time.Until(time.Unix(n, 0))
	if duration <= 0 {
		return nil
	}
	_, found, err := h.meter.Lookup(request)
	if found {
		return nil // No dispatch for a replay.
	}
	if err != nil {
		return err
	}
	if announce {
		fmt.Fprintf(h.output, "waiting for the service rate limit to lift (%s)\n", duration.Round(time.Second))
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
