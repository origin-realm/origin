package house

// 0x00 counter-machine volume: each machine has a "rule" row and a "done" row.
// The schedule is fixed by code; the model only writes rules.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/lab00/counter"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	counterCheck     = "oh-counter"
	counterScope     = "lab00/counter"
	counterFamily    = "program"
	counterJudge     = "judge"
	wakesPerMachine  = 12
	wakesPerVolume   = 120
	turnsPerWake     = 12
	wakeCapNano      = 30_000_000 // 3 cents
	counterMaxTokens = 12000
	entryStop        = 278
	soloClearTokens  = 60_000
	gapsKept         = 3
	stageEnd         = "deadline"
)

//go:embed counter-manual.md
var counterManual string

type counterMachine struct {
	Num     string `json:"number"`
	Machine string `json:"machine"`
}

func (m counterMachine) rule() string { return "m" + m.Num + "-r" }
func (m counterMachine) done() string { return "m" + m.Num + "-d" }

var counterTools = []tool{
	{"walk", "Run the machine from its initial or specified configuration and list register values on visits to an instruction.", json.RawMessage(`{"type":"object","properties":{"from_pc":{"type":"string"},"from_cells":{"type":"array","items":{"type":"integer"}},"at":{"type":"string"},"count":{"type":"integer"}},"additionalProperties":false}`), false},
	{"try_rules", "Try to prove a batch of rule lines and report each result without saving anything.", json.RawMessage(`{"type":"object","properties":{"lines":{"type":"array","items":{"type":"string"}}},"required":["lines"],"additionalProperties":false}`), false},
	{"submit_rules", "Submit rules. The board records rules the program proves and both judges accept. Optionally put one rule you still need in gap.", json.RawMessage(`{"type":"object","properties":{"lines":{"type":"array","items":{"type":"string"}},"gap":{"type":"string"}},"required":["lines"],"additionalProperties":false}`), false},
	{"submit_machine", "Submit rule lines and a shape line to prove that the machine never halts.", json.RawMessage(`{"type":"object","properties":{"lines":{"type":"array","items":{"type":"string"}}},"required":["lines"],"additionalProperties":false}`), false},
}

// readMachines reads exam tables with an ID column (index or exam_id), machine,
// and an optional volume column to select one of the two parts.
func readMachines(name, book string) ([]counterMachine, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(raw), "\r", "")), "\n")
	head := strings.Split(strings.TrimPrefix(lines[0], "\ufeff"), "\t")
	column := func(names ...string) int {
		return slices.IndexFunc(head, func(h string) bool { return slices.Contains(names, h) })
	}
	num, machine, part := column("index", "exam_id"), column("machine"), column("volume")
	if num < 0 || machine < 0 || (book != "" && part < 0) || (book == "" && part >= 0) {
		return nil, errors.New("the machine table needs index or exam_id and machine columns; specify --volume-id for partitioned tables")
	}
	var out []counterMachine
	seen := map[string]bool{}
	for _, line := range lines[1:] {
		cells := strings.Split(line, "\t")
		if len(cells) < len(head) {
			return nil, errors.New("a row in the machine table is missing a column")
		}
		if book != "" && cells[part] != book {
			continue
		}
		m := counterMachine{cells[num], cells[machine]}
		if _, err := counter.Parse(m.Machine); err != nil || !taskID.MatchString(m.rule()) || seen[m.Num] {
			return nil, fmt.Errorf("invalid machine at position %d in the table", len(out)+1)
		}
		seen[m.Num] = true
		out = append(out, m)
	}
	if len(out) < 1 || len(out) > volumeLimit/2 {
		return nil, fmt.Errorf("a volume needs 1–%d machines; found %d", volumeLimit/2, len(out))
	}
	return out, nil
}

func counterTasks(machines []counterMachine) []task {
	var out []task
	for _, m := range machines {
		question := func(stage, words string, needs ...string) oh.Question {
			return oh.Question{Kind: oh.Research, Check: []string{counterCheck}, Scope: []string{counterScope},
				Checker: counter.GateName(m.Machine, stage), Needs: needs, Words: "Machine " + m.Machine + ": " + words}
		}
		out = append(out,
			task{ID: m.rule(), Question: question(counter.StageRule, "Prove a rule reachable from the initial configuration.")},
			task{ID: m.done(), Question: question(counter.StageDone, "Prove that the machine never halts.", m.rule())})
	}
	return out
}

func counterChecks(machines []counterMachine) map[string]oh.Check {
	checks := map[string]oh.Check{}
	for _, m := range machines {
		for _, stage := range []string{counter.StageRule, counter.StageDone} {
			checks[counter.GateName(m.Machine, stage)] = counter.Gate(m.Machine, stage, counter.LedgerJudge)
		}
	}
	return checks
}

// release records the standing authorization the claims rely on.
func (h *host) release(limit string) error {
	if slices.ContainsFunc(h.view.Log, func(r oh.Record) bool { return r.Entry.Release != nil }) {
		return nil
	}
	nano, err := seatbudget.ParseUSD(limit)
	if err != nil {
		return err
	}
	return h.append(oh.Entry{Release: &oh.Release{Households: h.config.Residents, Families: []string{h.makerFamily()},
		MaxUSDCents: nano / 10_000_000, DecidedBy: "host-command"}})
}

func (h *host) makerFamily() string {
	if h.config.Fake {
		return "fake-maker"
	}
	return "anthropic"
}

func (h *host) counterReport(paid seatbudget.Totals) error {
	done, rows := 0, h.rows()
	for _, m := range h.config.Counter {
		if rows[m.done()].Status == oh.Passed {
			done++
		}
	}
	money := "actual spend"
	if h.config.Fake {
		money = "simulated spend"
	}
	fmt.Fprintf(h.output, "Machines: %d; proved: %d; wakes: %d; settled: %d, unknown: %d, declined: %d; %s %s, held: %s\n",
		len(h.config.Counter), done, len(kinds(h.log.rows, "wake")), paid.Settled, paid.Unknown, paid.Rejected,
		money, dollars(paid.SettledNanoUSD), dollars(paid.HeldNanoUSD))
	return nil
}

func kinds(rows []event, kind string) []event {
	var out []event
	for _, e := range rows {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (h *host) runCounter(ctx context.Context) error {
	if err := h.stillDisagree(ctx); err != nil {
		return err
	}
	limit, _, err := h.budgetLimit()
	if err != nil {
		return err
	}
	if err := h.release(limit); err != nil {
		return err
	}
	// The journal says from which row on an output cap applies.
	params := fmt.Sprintf("output cap per turn: %d", counterMaxTokens)
	if last, _ := h.log.last("settings", ""); last.Reason != params {
		if err := h.log.add(event{Kind: "settings", Reason: params}); err != nil {
			return err
		}
	}
	var until time.Time
	if h.deadline != "" {
		if until, err = time.ParseInLocation("2006-01-02T15:04", h.deadline, time.Local); err != nil {
			return errors.New("enter --deadline as a local date and time, e.g. 2026-12-26T20:00")
		}
	}
	started := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := h.settlePending(ctx); err != nil {
			return err
		}
		last, found := h.log.last("wake", "")
		done, _ := h.log.last("wake-closed", "")
		if !found || done.Wake == last.Wake {
			if !until.IsZero() && !time.Now().Before(until) {
				fmt.Fprintln(h.output, "Deadline reached; no new wake will start.")
				return nil
			}
			if h.outOfMoney() {
				return nil
			}
			next, ok := h.nextCounterWake(last.Wake + 1)
			if !ok || started == h.wakes {
				return nil
			}
			if err := h.log.add(next); err != nil {
				return err
			}
			last, _ = h.log.last("wake", "")
			started++
		}
		stopped, err := h.counterWake(ctx, last, until)
		var rejected badRequestError
		if err != nil && !errors.As(err, &rejected) {
			return err
		}
		if closeErr := h.log.add(event{Kind: "wake-closed", Who: last.Who, Wake: last.Wake, Task: last.Task}); closeErr != nil || err != nil {
			return errors.Join(err, closeErr)
		}
		if stopped {
			return nil
		}
	}
}

// A volume that hit its cap remains stopped until --change-budget raises it.
func (h *host) outOfMoney() bool {
	for i := len(h.log.rows) - 1; i >= 0; i-- {
		switch h.log.rows[i].Kind {
		case "budget-changed":
			return false
		case "budget-exhausted":
			return true
		}
	}
	return false
}

// nextCounterWake goes round the unfinished machines in list order. In the
// group arm the household must differ from the one that last held a machine.
func (h *host) nextCounterWake(n int) (event, bool) {
	if h.view.IntakeClosed() || len(h.view.Log) >= entryStop || n > wakesPerVolume {
		return event{}, false
	}
	count := map[string]int{}
	holder := map[string]string{}
	for _, e := range h.log.rows {
		if e.Kind == "wake" {
			count[e.Task]++
			holder[e.Task] = e.Who
		}
	}
	rows := h.rows()
	best := -1
	last, _ := h.lastBadRequest(n - 1)
	for i, m := range h.config.Counter {
		if rows[m.done()].Status == oh.Passed || h.stopped(m.rule()) || h.stopped(m.done()) || count[m.Num] >= wakesPerMachine {
			continue
		}
		if last.Task == m.rule() || last.Task == m.done() {
			best = i
			break
		}
		if best < 0 || count[m.Num] < count[h.config.Counter[best].Num] {
			best = i
		}
	}
	if best < 0 {
		return event{}, false
	}
	m := h.config.Counter[best]
	index := (n - 1) % h.config.Residents
	name := func(i int) string { return fmt.Sprintf("resident-%02d", 1+i%h.config.Residents) }
	who := name(index)
	if h.config.Solo {
		who = name(0)
	} else if who == holder[m.Num] {
		who = name(index + 1)
	}
	return event{Kind: "wake", Who: who, Family: h.makerFamily(), Wake: n, Task: m.Num, Model: h.model(), Deep: true}, true
}

type boardRule struct {
	Line        string          `json:"line"`
	Families    []string        `json:"families,omitempty"`
	Certificate json.RawMessage `json:"certificate"`
}

type board struct {
	families, rules, counterexamples, gaps []string
	certificates                           []json.RawMessage
}

func (b board) known() []string { return append(append([]string(nil), b.families...), b.rules...) }

// board is what one arm has proven about a machine, from the journal rows given.
func (h *host) board(ctx context.Context, num string, rows []event) (board, error) {
	var b board
	for _, e := range rows {
		if e.Task != num {
			continue
		}
		switch e.Kind {
		case "rule":
			var r boardRule
			if err := h.lib.get(ctx, e.Ref, &r); err != nil {
				return b, err
			}
			for _, f := range r.Families {
				if !slices.Contains(b.families, f) {
					b.families = append(b.families, f)
				}
			}
			b.rules = append(b.rules, r.Line)
			b.certificates = append(b.certificates, r.Certificate)
		case "counterexample":
			b.counterexamples = append(b.counterexamples, e.Reason)
		case "gap":
			b.gaps = append(b.gaps, e.Reason)
		}
	}
	b.counterexamples = b.counterexamples[max(0, len(b.counterexamples)-gapsKept):]
	b.gaps = b.gaps[max(0, len(b.gaps)-gapsKept):]
	return b, nil
}

func (h *host) boardText(m counterMachine, b board) (string, error) {
	listing, err := counter.Listing(m.Machine)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Machine for this wake: %s\n%s", m.Machine, listing)
	section := func(title string, lines []string) {
		if len(lines) == 0 {
			return
		}
		fmt.Fprintf(&out, "\n%s\n%s\n", title, strings.Join(lines, "\n"))
	}
	section("Proved rules on the board (accepted by both judges; use them without resubmitting):", b.known())
	section("Board counterexamples (the rules as written are false):", b.counterexamples)
	section("Open gaps on the board (unproved conjectures):", b.gaps)
	if len(b.rules) == 0 {
		out.WriteString("\nThe board does not have any rules yet.\n")
	}
	return out.String(), nil
}

type conversation struct {
	Tokens   int64     `json:"tokens"`
	Messages []message `json:"messages"`
}

// counterWake runs one household on one machine. It reports whether the whole
// run must stop (money or time).
func (h *host) counterWake(ctx context.Context, wake event, until time.Time) (bool, error) {
	i := slices.IndexFunc(h.config.Counter, func(m counterMachine) bool { return m.Num == wake.Task })
	if i < 0 {
		return false, errors.New("the wake refers to a machine outside this volume")
	}
	m := h.config.Counter[i]
	actor := oh.Actor{Name: wake.Who, Family: wake.Family}
	stop400 := func(err error) error {
		if cleanup := h.counterGiveUp(wake, m, actor, err.Error()); cleanup != nil {
			// Report the 400 without classifying this as a wake we can close yet.
			return fmt.Errorf("%v; failed to return the claim: %w", err, cleanup)
		}
		return err
	}
	if _, failed := h.lastBadRequest(wake.Wake); failed {
		return true, stop400(badRequestError{})
	}
	before := h.log.rows[:wake.Line-1]
	b, err := h.board(ctx, m.Num, before)
	if err != nil {
		return false, err
	}
	text, err := h.boardText(m, b)
	if err != nil {
		return false, err
	}
	target := m.rule()
	if h.rows()[target].Status == oh.Passed {
		target = m.done()
	}
	if h.rows()[target].Status == oh.Passed || h.stopped(target) {
		return false, nil
	}
	// A resumed wake may already have claimed or even settled its row.
	claimed := slices.ContainsFunc(h.log.rows[wake.Line:], func(e event) bool {
		return e.Kind == "claim" && (e.Task == m.rule() || e.Task == m.done())
	})
	if !claimed {
		if err := h.counterClaim(ctx, target, actor, wake, text); err != nil {
			return false, err
		}
	}

	var previous conversation
	if h.config.Solo {
		for _, e := range before {
			if (e.Task == m.rule() || e.Task == m.done()) && isBadRequest(e) {
				previous = conversation{}
			}
			if e.Kind == "conversation" && e.Task == m.Num {
				previous = conversation{}
				if err := h.lib.get(ctx, e.Ref, &previous); err != nil {
					return false, err
				}
			}
		}
		if previous.Tokens > soloClearTokens {
			previous = conversation{}
		}
	}
	messages := previous.Messages
	if n := len(messages); n != 0 && messages[n-1].Role == "user" {
		messages[n-1].Content = append(slices.Clone(messages[n-1].Content), block{Type: "text", Text: text})
	} else {
		messages = append(messages, prompt(text))
	}
	body := payload{Model: wake.Model, MaxTokens: counterMaxTokens, Geo: "global",
		System:   []block{{Type: "text", Text: h.config.Rules, Cache: &cacheControl{Type: "ephemeral"}}},
		Messages: messages, Tools: h.config.Tools,
		Thinking: &thinking{Type: "adaptive", Display: "summarized"}}

	reason, stop := "12-turn limit reached", false
	var tokens int64
	for turn := 1; turn <= turnsPerWake; turn++ {
		id := fmt.Sprintf("wake%d/work/%d", wake.Wake, turn)
		reserve, err := h.countReserve(ctx, id, body)
		var badRequest badRequestError
		if errors.As(err, &badRequest) {
			if logErr := h.log.add(event{Kind: "http-400", Task: target, Who: wake.Who, Wake: wake.Wake,
				Request: id + "/count", Reason: "the service rejected input token counting (HTTP 400); the request body was not sent"}); logErr != nil {
				return false, fmt.Errorf("%v; could not record the service rejection: %w", err, logErr)
			}
			return true, stop400(err)
		}
		if err != nil {
			// Stop the run: a broken counter must not use up every wake.
			reason, stop = "could not count input tokens; request not sent", true
			break
		}
		_, sent, err := h.meter.Lookup(id)
		if !sent && err != nil {
			return false, err
		}
		if !sent && !canSpendThisWake(h.log.rows[wake.Line:], wake.Wake, reserve) {
			reason = "wake budget cap reached"
			break
		}
		if !sent && !until.IsZero() && !time.Now().Before(until) {
			reason, stop = stageEnd, true
			break
		}
		h.reserveNext = max(reserve, 1)
		result, err := h.ask(ctx, wake, "work", turn, task{ID: target}, body)
		h.reserveNext = 0
		if errors.As(err, &badRequest) {
			return true, stop400(err)
		}
		var rejected seatbudget.Rejection
		switch {
		case errors.Is(err, seatbudget.ErrBudget):
			reason, stop = "volume budget cap reached", true
		case errors.Is(err, seatbudget.ErrUncertain):
			reason = "request completion is unknown; no resend"
		case errors.As(err, &rejected):
			reason = rejected.Error()
		case err != nil:
			return false, err
		}
		if err != nil {
			break
		}
		if u := result.Usage; u != nil && u.Input != nil && u.Output != nil {
			tokens = *u.Input + u.Read + u.Write + *u.Output
		}
		if result.Stop == "refusal" {
			// Never resend or rephrase: record the category and move on. The
			// solo conversation is dropped so the next wake is not the same ask.
			body.Messages = nil
			reason = "model refusal: " + refusalCategory(result.Details)
			if !slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "model-refusal" && e.Request == id }) {
				if err := h.log.add(event{Kind: "model-refusal", Task: m.Num, Who: wake.Who, Wake: wake.Wake, Request: id, Reason: refusalCategory(result.Details)}); err != nil {
					return false, err
				}
			}
			break
		}
		if result.Stop != "tool_use" {
			reason = "no further tool use (" + clip(result.Stop, 40) + ")"
			said := slices.DeleteFunc(slices.Clone(result.Content), func(b block) bool {
				return b.Type == "text" && strings.TrimSpace(b.Text) == ""
			})
			// The service refuses a history that holds an empty text block or an empty reply.
			if result.Stop == "end_turn" && len(said) != 0 {
				body.Messages = append(body.Messages, message{Role: "assistant", Content: said})
			}
			break
		}
		responses, bad, err := h.toolResults(ctx, wake, m.Num, turn, result, func(name string, input json.RawMessage) (string, string, bool, error) {
			answer, failed, err := h.counterTool(ctx, wake, m, name, input)
			if !slices.ContainsFunc(counterTools, func(t tool) bool { return t.Name == name }) {
				name = "unknown tool"
			}
			return clip(answer, 6000), name, failed, err
		})
		if err != nil {
			return false, err
		}
		if bad != "" {
			reason = bad
			break
		}
		body.Messages = append(body.Messages, message{Role: "assistant", Content: result.Content}, message{Role: "user", Content: responses})
		if h.rows()[m.done()].Status == oh.Passed {
			reason = "machine proved"
			break
		}
		if h.stopped(m.rule()) || h.stopped(m.done()) {
			reason = "paused after two unfinished judging attempts"
			break
		}
	}
	if h.config.Solo {
		ref, err := h.lib.put(ctx, conversation{Tokens: tokens, Messages: body.Messages})
		if err != nil {
			return false, err
		}
		if !slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "conversation" && e.Wake == wake.Wake }) {
			if err := h.log.add(event{Kind: "conversation", Task: m.Num, Wake: wake.Wake, Ref: ref}); err != nil {
				return false, err
			}
		}
	}
	if err := h.passRuleRow(ctx, wake, m); err != nil {
		return false, err
	}
	return stop, h.counterGiveUp(wake, m, actor, reason)
}

func canSpendThisWake(rows []event, wake int, reserve int64) bool {
	remaining := wakeCapNano - reserve
	for _, e := range rows {
		if e.Wake != wake {
			continue
		}
		switch e.Kind {
		case "settled":
			remaining -= e.Paid
		case "unknown":
			remaining -= e.Hold
		}
	}
	return remaining >= 0
}

// Every claim still open at the end of a wake is written off with what was
// gained, so the next household can take the machine.
func (h *host) counterGiveUp(wake event, m counterMachine, actor oh.Actor, reason string) error {
	var gained []string
	for _, e := range h.log.rows[wake.Line:] {
		if e.Kind == "rule" && e.Task == m.Num {
			gained = append(gained, string(stripDigest(e.Ref))[:12])
		}
	}
	for _, id := range []string{m.rule(), m.done()} {
		row := h.rows()[id]
		if row.Claim == nil || row.Claim.By != actor || h.stopped(id) {
			continue
		}
		waste := oh.Waste{Claim: row.ClaimRef, By: actor,
			Reason: fmt.Sprintf("Wake %d did not prove the machine: %s; new rules: %d %s", wake.Wake, reason, len(gained), strings.Join(gained, ","))}
		if err := h.append(oh.Entry{Task: id, Waste: &waste}); err != nil {
			return err
		}
	}
	return nil
}

func (h *host) counterClaim(ctx context.Context, id string, actor oh.Actor, wake event, packet string) error {
	ref, err := h.lib.put(ctx, struct {
		Wake  int    `json:"wake"`
		Board string `json:"board"`
	}{wake.Wake, packet})
	if err != nil {
		return err
	}
	return h.append(oh.Entry{Task: id, Claim: &oh.Claim{By: actor, Model: wake.Model, Packet: stripDigest(ref)}})
}

func refusalCategory(raw json.RawMessage) string {
	var details struct {
		Category string `json:"category"`
	}
	if json.Unmarshal(raw, &details) != nil || details.Category == "" {
		return "uncategorized"
	}
	return clip(details.Category, 60)
}

// countReserve sizes the whole request with the service's own counter and
// prices input at the cache-write tier and output at its cap.
func (h *host) countReserve(ctx context.Context, id string, body payload) (int64, error) {
	if _, sent, err := h.meter.Lookup(id); sent {
		return 1, nil // A recorded request replays; nothing new is reserved.
	} else if err != nil {
		return 0, err
	}
	input, err := h.api.countTokens(ctx, body)
	if err != nil {
		return 0, err
	}
	input += input/20 + 200
	n := 125*input + 500*int64(body.MaxTokens)
	if input > 100_000 {
		n *= 5
	}
	return n, nil
}

func (p provider) countTokens(ctx context.Context, body payload) (int64, error) {
	wire, err := json.Marshal(struct {
		Model    string    `json:"model"`
		System   []block   `json:"system"`
		Messages []message `json:"messages"`
		Tools    []tool    `json:"tools,omitempty"`
		Thinking *thinking `json:"thinking,omitempty"`
	}{body.Model, body.System, body.Messages, body.Tools, body.Thinking})
	if err != nil {
		return 0, err
	}
	if p.fake && p.addr == "" {
		return int64(len(wire)/2) + 1, nil
	}
	r, err := p.request(ctx, p.addr+"/count_tokens", wire)
	if err != nil {
		return 0, err
	}
	res, err := p.client.Do(r)
	if err != nil {
		return 0, errors.New("token count response missing")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusBadRequest {
		return 0, badRequestError{}
	}
	var out struct {
		Input int64 `json:"input_tokens"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil || res.StatusCode != http.StatusOK || json.Unmarshal(raw, &out) != nil || out.Input <= 0 || out.Input > inputCeiling {
		return 0, errors.New("could not count tokens")
	}
	return out.Input, nil
}

type proofRequest struct {
	Machine string   `json:"machine"`
	Known   []string `json:"known"`
	Lines   []string `json:"lines"`
	Gap     string   `json:"gap,omitempty"`
	Without []string `json:"without,omitempty"`
	Lenient bool     `json:"lenient,omitempty"`
}

// winning keeps the winner's own lines, so the tally can prove them alone.
type winning struct {
	Lines []string `json:"lines"`
}

type proofReply struct {
	OK    bool `json:"ok"`
	Lines []struct {
		Line           string          `json:"line"`
		OK             bool            `json:"ok"`
		Why            string          `json:"why"`
		Counterexample json.RawMessage `json:"counterexample"`
	} `json:"lines"`
	Rules []struct {
		Line        string          `json:"line"`
		Families    []string        `json:"families"`
		Certificate json.RawMessage `json:"certificate"`
		Why         string          `json:"why"`
	} `json:"rules"`
	Certificate *json.RawMessage `json:"certificate"` // nil for null: not settled
	Whole       string           `json:"whole"`
	Gap         *struct {
		OK             bool            `json:"ok"`
		Why            string          `json:"why"`
		Counterexample json.RawMessage `json:"counterexample"`
	} `json:"gap"`
}

// counterTool returns the text for the model, whether it is a failure, and a
// host error that must stop the run.
func (h *host) counterTool(ctx context.Context, wake event, m counterMachine, name string, input json.RawMessage) (string, bool, error) {
	if name == "walk" {
		var req struct {
			PC    string        `json:"from_pc"`
			Cells []json.Number `json:"from_cells"`
			At    string        `json:"at"`
			Count int           `json:"count"`
		}
		if err := decode(input, &req); err != nil {
			return "invalid arguments", true, nil
		}
		if req.PC == "" && len(req.Cells) > 0 {
			req.PC = "A" // Cells alone would otherwise walk from zero.
		}
		cells := make([]string, len(req.Cells))
		for i, c := range req.Cells {
			cells[i] = c.String()
		}
		if req.Count == 0 {
			req.Count = 20
		}
		out, err := counter.Walk(m.Machine, req.PC, cells, req.At, req.Count)
		if err != nil {
			return err.Error(), true, nil
		}
		return out, false, nil
	}
	if name != "try_rules" && name != "submit_rules" && name != "submit_machine" {
		return "unknown tool", true, nil
	}
	var req struct {
		Lines []string `json:"lines"`
		Gap   string   `json:"gap"`
	}
	if err := decode(input, &req); err != nil || len(req.Lines) == 0 || len(req.Gap) > 400 || len(strings.Join(req.Lines, "")) > 8000 {
		return "invalid arguments: lines must be an array with one rule line per element", true, nil
	}
	b, err := h.board(ctx, m.Num, h.log.rows)
	if err != nil {
		return "", false, err
	}
	gap := ""
	if name == "submit_rules" {
		gap = req.Gap
	}
	raw, err := json.Marshal(proofRequest{Machine: m.Machine, Known: b.known(), Lines: req.Lines, Gap: gap})
	if err != nil {
		return "", false, err
	}
	out, err := counter.Prove(ctx, raw)
	if err != nil {
		return err.Error(), true, nil
	}
	var proof proofReply
	if err := json.Unmarshal(out, &proof); err != nil {
		return "", false, errors.New("cannot read the proof program’s response")
	}
	var report strings.Builder
	for _, line := range proof.Lines {
		switch {
		case !line.OK:
			fmt.Fprintf(&report, "Not proved: %s | %s\n", line.Line, line.Why)
			if line.Counterexample != nil {
				fmt.Fprintf(&report, "  Counterexample: %s\n", line.Counterexample)
				if name != "try_rules" {
					if err := h.note("counterexample", m, wake, line.Line+" | "+string(line.Counterexample)); err != nil {
						return "", false, err
					}
				}
			}
		case line.Why != "":
			fmt.Fprintf(&report, "%s | %s\n", line.Line, line.Why)
		default:
			fmt.Fprintf(&report, "Proved: %s\n", line.Line)
		}
	}
	if proof.Gap != nil {
		fmt.Fprintf(&report, "Gap: %s\n", proof.Gap.Why)
		if proof.Gap.OK {
			if err := h.note("gap", m, wake, gap+" (conjecture)"); err != nil {
				return "", false, err
			}
		}
	}
	if !proof.OK {
		report.WriteString("The batch was not accepted because at least one line could not be proved.")
		return report.String(), true, nil
	}
	if name == "try_rules" {
		if proof.Certificate != nil {
			report.WriteString("The complete certificate is provable. Submit it with submit_machine.")
		} else if proof.Whole != "" {
			report.WriteString("Shape not established: " + proof.Whole)
		}
		return report.String(), false, nil
	}
	var whole []byte
	if name == "submit_machine" {
		if proof.Certificate == nil {
			why := proof.Whole
			if why == "" {
				why = "no shape line"
			}
			return report.String() + "Could not prove the machine: " + why, true, nil
		}
		if whole, err = json.Marshal(proof.Certificate); err != nil {
			return "", false, err
		}
	}
	for _, rule := range proof.Rules {
		if rule.Certificate == nil {
			fmt.Fprintf(&report, "Not added to the board: %s | %s\n", rule.Line, rule.Why)
			continue
		}
		certificate, err := json.Marshal(rule.Certificate)
		if err != nil {
			return "", false, err
		}
		line, err := h.judge(ctx, m, counter.StageRule, certificate)
		switch {
		case errors.Is(err, counter.ErrUnfinished):
			fmt.Fprintf(&report, "Not added to the board: %s | The judges did not finish in two attempts; this is not a rejection.\n", rule.Line)
			fmt.Fprintf(h.output, "Judging did not finish; not added to the board: machine %s, %s\n", m.Num, rule.Line)
			continue
		case errors.Is(err, errRefused):
			fmt.Fprintf(&report, "Not added to the board: %s | Judges rejected it: %s\n", rule.Line, line)
			continue
		case err != nil:
			return "", false, err
		}
		if !slices.Contains(b.rules, rule.Line) {
			ref, err := h.lib.put(ctx, boardRule{rule.Line, rule.Families, certificate})
			if err != nil {
				return "", false, err
			}
			if err := h.log.add(event{Kind: "rule", Task: m.Num, Who: wake.Who, Wake: wake.Wake, Ref: ref}); err != nil {
				return "", false, err
			}
			b.rules = append(b.rules, rule.Line)
			fmt.Fprintf(&report, "Added to the board: %s\n", rule.Line)
		}
	}
	if err := h.passRuleRow(ctx, wake, m); err != nil {
		return "", false, err
	}
	if whole == nil {
		return report.String(), false, nil
	}
	if h.rows()[m.rule()].Status != oh.Passed {
		return report.String() + "The complete proof first needs a rule reachable from the initial configuration.", true, nil
	}
	ref, err := h.lib.put(ctx, winning{req.Lines})
	if err != nil {
		return "", false, err
	}
	if !slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == "full-certificate" && e.Wake == wake.Wake && e.Ref == ref }) {
		if err := h.log.add(event{Kind: "full-certificate", Task: m.Num, Who: wake.Who, Wake: wake.Wake, Ref: ref}); err != nil {
			return "", false, err
		}
	}
	line, ok, err := h.handIn(ctx, wake, m, counter.StageDone, whole)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return report.String() + "Full certificate not recorded: " + line, true, nil
	}
	report.WriteString("Machine proved: both judges accepted the certificate, and it was recorded.")
	return report.String(), false, nil
}

// passRuleRow settles the rule row from the board. Working from the board, not
// from this batch, means a cut between the two writes is repaired later.
func (h *host) passRuleRow(ctx context.Context, wake event, m counterMachine) error {
	if h.rows()[m.rule()].Status == oh.Passed {
		return nil
	}
	b, err := h.board(ctx, m.Num, h.log.rows)
	if err != nil || len(b.certificates) == 0 {
		return err
	}
	_, _, err = h.handIn(ctx, wake, m, counter.StageRule, b.certificates[0])
	return err
}

func (h *host) note(kind string, m counterMachine, wake event, text string) error {
	if slices.ContainsFunc(h.log.rows, func(e event) bool { return e.Kind == kind && e.Task == m.Num && e.Reason == text }) {
		return nil
	}
	return h.log.add(event{Kind: kind, Task: m.Num, Who: wake.Who, Wake: wake.Wake, Reason: text})
}

// handIn is the one way a certificate reaches the ledger, and both judges see
// exactly the bytes stored. A refusal writes off the claim with the judge's own
// line; it can never become a review. An unfinished certificate stays handed in
// and unreviewed, and its row stops.
func (h *host) handIn(ctx context.Context, wake event, m counterMachine, stage string, certificate []byte) (string, bool, error) {
	id := m.rule()
	if stage == counter.StageDone {
		id = m.done()
	}
	const held = "This task is paused: the judges did not finish in two attempts, which is not a rejection."
	if h.rows()[id].Status == oh.Passed {
		return "", true, nil
	}
	if h.stopped(id) {
		return held, false, nil
	}
	actor := oh.Actor{Name: wake.Who, Family: wake.Family}
	t, _ := findTask(h.config.Tasks, id)
	if row := h.rows()[id]; row.Claim == nil || row.Claim.By != actor {
		if err := h.counterClaim(ctx, id, actor, wake, t.Question.Words); err != nil {
			return "", false, err
		}
	}
	line, err := h.judge(ctx, m, stage, certificate)
	unfinished := errors.Is(err, counter.ErrUnfinished)
	if errors.Is(err, errRefused) {
		waste := oh.Waste{Claim: h.rows()[id].ClaimRef, By: actor, Reason: line}
		return line, false, h.append(oh.Entry{Task: id, Waste: &waste})
	}
	if err != nil && !unfinished {
		return "", false, err
	}
	ref := bridge.DigestBytes(certificate)
	if err := h.lib.objects.Put(ctx, ref, bytes.NewReader(certificate)); err != nil {
		return "", false, err
	}
	commit, tree, scope, err := h.commitAnswer(ctx, t, certificate)
	if err != nil {
		return "", false, err
	}
	if err := h.keepCommit(ctx, commit); err != nil {
		return "", false, err
	}
	entry := oh.Entry{Task: id, Submission: &oh.Submission{Commit: commit, Tree: tree, Scope: scope, By: actor,
		CheckInput: stripDigest(ref), Claim: h.rows()[id].ClaimRef}}
	if err := h.log.add(event{Kind: "submit-intent", Task: id, Who: wake.Who, Wake: wake.Wake, Entry: oh.Digest(entry), Ref: ref}); err != nil {
		return "", false, err
	}
	if err := h.append(entry); err != nil {
		return "", false, err
	}
	if unfinished {
		return held, false, h.stopRow(id)
	}
	return "", true, h.settle(id, line, certificate)
}

// settle records the recomputed verdict. The review's reason is the judge's
// whole line, unchanged.
func (h *host) settle(id, line string, certificate []byte) error {
	row := h.rows()[id]
	sub := row.Submission
	digest := oh.BytesDigest([]byte(line))
	receipt := oh.NewReceipt(sub.Commit, sub.Tree, row.Question.Check, 0, digest)
	verification := oh.Verification{Submission: row.Ticket, Commit: sub.Commit, Tree: sub.Tree,
		By: oh.Actor{Name: counterJudge, Family: counterFamily}, DecidedBy: counterJudge, Approved: true,
		Reason: line, After: &receipt, Proof: &oh.ReplayProof{Input: certificate, Result: digest}}
	return h.append(oh.Entry{Task: id, Verification: &verification})
}

// settlePending finishes a certificate that was submitted and then cut off.
func (h *host) settlePending(ctx context.Context) error {
	for _, m := range h.config.Counter {
		for _, stage := range []string{counter.StageRule, counter.StageDone} {
			id := m.rule()
			if stage == counter.StageDone {
				id = m.done()
			}
			row := h.rows()[id]
			if row.Status != oh.Pending || h.stopped(id) {
				continue
			}
			f, err := h.lib.objects.Open(ctx, bridge.Digest("sha256:"+string(row.Submission.CheckInput)))
			if err != nil {
				return err
			}
			certificate, err := io.ReadAll(f)
			if err := errors.Join(err, f.Close()); err != nil {
				return err
			}
			line, err := h.judge(ctx, m, stage, certificate)
			switch {
			case errors.Is(err, counter.ErrUnfinished):
				err = h.stopRow(id)
			case err != nil:
				return fmt.Errorf("%s: the submitted certificate failed verification on replay: %w", id, err)
			default:
				err = h.settle(id, line, certificate)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}
