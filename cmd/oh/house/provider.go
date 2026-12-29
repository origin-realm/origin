package house

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
)

const (
	fakeCharge   = 1_000_000 // $0.001 simulated, never sent to a paid account.
	haiku        = "claude-haiku-5-5"
	fakeModel    = "fake-haiku"
	reviewModel  = "fake-independent"
	maxTokens    = 16000
	inputCeiling = 1_000_000
	roundLimit   = 40
	maxRequest   = 16 << 20 // The pinned source and the full tool conversation.
	anthropicURL = "https://api.anthropic.com/v1/messages"
)

type block struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"`
	ToolID   string          `json:"tool_use_id,omitempty"`
	Content  string          `json:"content,omitempty"`
	IsError  bool            `json:"is_error,omitempty"`
	Cache    *cacheControl   `json:"cache_control,omitempty"`
	original json.RawMessage
}

// Keep the provider's assistant blocks (including opaque signatures/data and
// empty fields) intact through storage and the next tool request.
func (b *block) UnmarshalJSON(raw []byte) error {
	type fields block
	var decoded fields
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	*b = block(decoded)
	b.original = bytes.Clone(raw)
	return nil
}

func (b block) MarshalJSON() ([]byte, error) {
	if b.original != nil {
		return b.original, nil
	}
	type fields block
	return json.Marshal(fields(b))
}

func (b block) isThinking() bool {
	return b.Type == "thinking" || b.Type == "redacted_thinking"
}

type cacheControl struct {
	Type string `json:"type"`
}

type message struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

type payload struct {
	Model     string    `json:"model"`
	MaxTokens int       `json:"max_tokens"`
	System    []block   `json:"system"`
	Messages  []message `json:"messages"`
	Tools     []tool    `json:"tools,omitempty"`
	Geo       string    `json:"inference_geo,omitempty"`
	Thinking  *thinking `json:"thinking,omitempty"`
	// Cache is absent from volumes opened before hand_in.
	Cache *cacheControl `json:"cache_control,omitempty"`
}

type thinking struct {
	Type    string `json:"type"`
	Display string `json:"display"`
}

type usage struct {
	Input  *int64 `json:"input_tokens"`
	Write  int64  `json:"cache_creation_input_tokens"`
	Read   int64  `json:"cache_read_input_tokens"`
	Output *int64 `json:"output_tokens"`
}

type receivedUsage struct {
	Input  singleValue[int64] `json:"input_tokens"`
	Write  singleValue[int64] `json:"cache_creation_input_tokens"`
	Read   singleValue[int64] `json:"cache_read_input_tokens"`
	Output singleValue[int64] `json:"output_tokens"`
}

type reply struct {
	Stop    string  `json:"stop_reason"`
	Content []block `json:"content"`
	Usage   *usage  `json:"usage"`
	// Details says why a request was refused. It is kept with the paid receipt.
	Details json.RawMessage `json:"stop_details,omitempty"`
}

type call struct {
	Attempt int // Nonzero for a recoverable research request.
	ID      string
	Phase   string
	Picks   []string
	Task    task
	Source  []sourceFile
	Body    payload
	Legacy  bool
	// KeepDetails is off in volumes opened before hand_in, so the older
	// program can still read every receipt in them.
	KeepDetails bool
	// Reserve, when set, is the counted price of this request; a fake
	// counter request is then billed from its usage like a real one.
	Reserve int64
}

type provider struct {
	fake   bool
	addr   string
	key    string
	client *http.Client
}

// The credential getter is only reached upon the real operator's switch.
func newProvider(fake bool, address string) (provider, error) {
	p := provider{fake: fake, addr: address}
	timeout := 90 * time.Second
	if fake && address != "" {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.RawQuery != "" ||
			u.Port() == "" || !net.ParseIP(u.Hostname()).IsLoopback() {
			return p, errors.New("--fake-endpoint must be a local HTTP test service")
		}
	}
	if !fake {
		if address != "" {
			return p, errors.New("live mode uses a fixed service endpoint")
		}
		p.addr = anthropicURL
		info, err := os.Stdin.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			return p, errors.New("the launcher must supply the live API credential through a pipe")
		}
		if p.key, err = readCredential(os.Stdin); err != nil {
			return p, err
		}
		if err := os.Stdin.Close(); err != nil {
			return p, errors.New("could not close the credential pipe")
		}
		timeout = 15 * time.Minute
	}
	p.client = &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return p, nil
}

func (p provider) reserve(c call) int64 {
	if c.Reserve > 0 {
		return c.Reserve
	}
	if p.fake {
		return fakeCharge
	}
	// Reserve the hard service context ceiling at the maximum 5m cache
	// write tier, including output at the long-context tier. Do not use a
	// character/token guess as a spending guarantee.
	return inputCeiling*625 + int64(c.Body.MaxTokens)*2500
}

// request builds one POST to the service, the only way bytes leave the house.
func (p provider) request(ctx context.Context, url string, wire []byte) (*http.Request, error) {
	if seatbudget.ContainsCredential(string(wire), p.key) {
		return nil, errors.New("the request may contain a credential")
	}
	// Hide GetBody and forbid redirects/retries. No header grants retries.
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, io.NopCloser(bytes.NewReader(wire)))
	if err != nil {
		return nil, errors.New("could not prepare the request")
	}
	r.ContentLength = int64(len(wire))
	r.Header.Set("content-type", "application/json")
	if !p.fake {
		r.Header.Set("anthropic-version", "2023-06-01")
		r.Header.Set("x-api-key", p.key)
	}
	return r, nil
}

func (p provider) exchange(ctx context.Context, c call, wire []byte) (reply, int64, time.Time, error) {
	if p.fake && p.addr == "" {
		response, err := fakeReply(c)
		return response, fakeCharge, time.Time{}, err
	}
	r, err := p.request(ctx, p.addr, wire)
	if err != nil {
		return reply{}, 0, time.Time{}, err
	}
	if p.fake {
		r.Header.Set("X-Oh-Request", c.ID)
		r.Header.Set("X-Oh-Phase", c.Phase)
	}
	res, err := p.client.Do(r)
	if err != nil {
		var dial *net.OpError
		if c.Attempt > 0 && errors.As(err, &dial) && dial.Op == "dial" {
			// The direct transport has no proxy or connection reuse. Nothing was sent.
			return reply{}, 0, time.Time{}, seatbudget.Rejection{BeforeSend: true, RetryAt: retryAfter(c.Attempt)}
		}
		return reply{}, 0, time.Time{}, fmt.Errorf("sending the request or waiting for response headers: %s", broke(err))
	}
	defer res.Body.Close()
	until := restriction(res.Header, time.Now(), res.StatusCode == http.StatusTooManyRequests)
	if res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusTooManyRequests {
		var retryAt int64
		if until.After(time.Now()) {
			retryAt = until.Unix() + 1
		}
		if res.StatusCode == http.StatusTooManyRequests && c.Attempt > 0 {
			retryAt = max(retryAt, retryAfter(c.Attempt))
		}
		return reply{}, 0, time.Time{}, seatbudget.Rejection{Status: res.StatusCode, RetryAt: retryAt}
	}
	// Every later failure names the service's own request ID, if it gave a clean one.
	id := res.Header.Get("request-id")
	if requestIDs.MatchString(id) && !seatbudget.ContainsCredential(id, p.key) {
		id = "; request ID " + id
	} else {
		id = ""
	}
	if res.StatusCode != http.StatusOK {
		return reply{}, 0, until, fmt.Errorf("status %d%s", res.StatusCode, id)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxObject+1))
	if err != nil {
		return reply{}, 0, until, fmt.Errorf("reading the response body after %d bytes: %s%s", len(raw), broke(err), id)
	}
	if len(raw) > maxObject || seatbudget.ContainsCredential(string(raw), p.key) {
		return reply{}, 0, until, fmt.Errorf("response exceeds the size limit or may contain a credential; not saved%s", id)
	}
	var received struct {
		reply
		Usage singleValue[receivedUsage] `json:"usage"`
	}
	if err := json.Unmarshal(raw, &received); err != nil {
		return reply{}, 0, until, fmt.Errorf("could not parse the response (%d bytes)%s", len(raw), id)
	}
	if received.Usage.Value == nil {
		return reply{}, 0, until, fmt.Errorf("response has no usage data%s", id)
	}
	u := received.Usage.Value
	out := received.reply
	category := stopCategory(out.Details) // Read before an older volume drops it.
	if string(out.Details) == "null" || !c.KeepDetails {
		out.Details = nil
	}
	out.Usage = &usage{Input: u.Input.Value, Write: u.Write.orZero(), Read: u.Read.orZero(), Output: u.Output.Value}
	refused := out.Stop == "refusal"
	charged, err := out.Usage.charge(int64(c.Body.MaxTokens), refused)
	if err != nil {
		return reply{}, 0, until, fmt.Errorf("%w%s", err, id)
	}
	if p.fake && c.Reserve == 0 {
		charged = fakeCharge
	}
	if refused && len(out.Content) == 0 && *out.Usage.Output == 0 && slices.Contains(unbilled, category) {
		charged = 0
	}
	return out, charged, until, nil
}

func retryAfter(attempt int) int64 {
	backoff := time.Second << min(attempt-1, 6)
	return time.Now().Add(backoff).Unix() + 1
}

// A refusal before any output is not billed in these categories ("" is none);
// every other refusal costs what its usage says.
// platform.claude.com/docs/en/build-with-claude/refusals-and-fallback/pricing
var unbilled = []string{"", "cyber", "cryptanalysis", "general_harms"}

var requestIDs = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)

// broke names how the connection failed, without the text of the error.
func broke(err error) string {
	var slow net.Error
	var dial *net.OpError
	switch {
	case errors.As(err, &slow) && slow.Timeout():
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &dial) && dial.Op == "dial":
		return "connection not established"
	}
	return "connection lost"
}

func (u usage) charge(maxOutput int64, refused bool) (int64, error) {
	if u.Input == nil || u.Output == nil {
		return 0, errors.New("service response has no usage data; cannot settle the charge")
	}
	input, output := *u.Input, *u.Output
	if input < 0 || input > inputCeiling || u.Read < 0 || u.Read > inputCeiling-input ||
		u.Write < 0 || u.Write > inputCeiling-input-u.Read || output < 0 || output == 0 && !refused || output > maxOutput {
		return 0, errors.New("cannot settle the charge from the service usage data")
	}
	n := 100*input + 10*u.Read + 125*u.Write + 500*output
	if input+u.Read+u.Write > 100_000 {
		n *= 5
	}
	return n, nil
}

func restriction(h http.Header, now time.Time, limited bool) time.Time {
	var at time.Time
	if limited {
		at = now.Add(30 * time.Second)
		if n, err := strconv.ParseUint(h.Get("retry-after"), 10, 32); err == nil {
			at = now.Add(time.Duration(n) * time.Second)
		} else if dt, err := http.ParseTime(h.Get("retry-after")); err == nil {
			at = dt
		}
	}
	for _, kind := range []string{"requests", "input-tokens", "output-tokens"} {
		prefix := "anthropic-ratelimit-" + kind
		if remaining, err := strconv.ParseInt(h.Get(prefix+"-remaining"), 10, 64); err == nil && remaining <= 0 {
			if reset, err := time.Parse(time.RFC3339Nano, h.Get(prefix+"-reset")); err == nil && reset.After(at) {
				at = reset
			}
		}
	}
	return at
}

func plainText(r reply) (string, error) {
	if r.Stop != "end_turn" || len(r.Content) == 0 {
		return "", errors.New("the response is not a complete submission")
	}
	var s strings.Builder
	for _, b := range r.Content {
		if b.isThinking() {
			continue
		}
		if b.Type != "text" {
			return "", errors.New("the submission contains unrecognized content")
		}
		s.WriteString(b.Text)
	}
	return s.String(), nil
}

func fakeReply(c call) (reply, error) {
	one := int64(1)
	mockUsage := &usage{Input: &one, Output: &one}
	text := func(v any) (reply, error) {
		raw, err := json.Marshal(v)
		return reply{Stop: "end_turn", Content: []block{{Type: "text", Text: string(raw)}}, Usage: mockUsage}, err
	}
	switch c.Phase {
	case "select":
		return text(choice{Task: c.Picks[0]})
	case "review":
		return text(map[string]bool{"approved": true})
	}
	target := c.Task.Target
	if target == nil {
		return reply{}, errors.New("the repeatable fake service only has canned responses for example tasks")
	}
	if len(c.Body.Messages) == 1 {
		line := strings.Split(sourceText(c.Source, target.Path), "\n")[target.Line-1]
		check := work{Evidence: []citation{{target.Path, target.Line, strings.TrimSuffix(line, "\r")}}}
		args := []any{
			map[string]string{"path": "."},
			map[string]string{"pattern": "^func ", "path": target.Path},
			fileRange{target.Path, target.Line, target.Line},
			check,
		}
		args[3] = struct {
			Evidence []citation `json:"evidence"`
		}{check.Evidence}
		names := []string{"list_dir", "search", "read_file", "run_check"}
		if handsIn(c.Body.Tools) {
			names = names[:3]
		}
		var calls []block
		for i, name := range names {
			data, err := json.Marshal(args[i])
			if err != nil {
				return reply{}, err
			}
			calls = append(calls, block{Type: "tool_use", ID: fmt.Sprintf("tool-%d", i+1), Name: name, Input: data})
		}
		return reply{Stop: "tool_use", Content: calls, Usage: mockUsage}, nil
	}
	tail := c.Body.Messages[len(c.Body.Messages)-1].Content
	for _, b := range tail {
		if b.ToolID == "tool-3" && !b.IsError {
			first, _, _ := strings.Cut(b.Content, "\n")
			_, line, ok := strings.Cut(first, "\t")
			if ok {
				answer := work{Evidence: []citation{{target.Path, target.Line, line}}, Note: "Next time, start with the function declaration in the original source."}
				if !c.Legacy {
					answer.Conclusion = fmt.Sprintf("The function declaration is at %s:%d.", target.Path, target.Line)
				}
				if handsIn(c.Body.Tools) {
					data, err := json.Marshal(answer)
					return reply{Stop: "tool_use", Content: []block{{Type: "tool_use", ID: "tool-4", Name: handIn, Input: data}}, Usage: mockUsage}, err
				}
				return text(answer)
			}
		}
	}
	return reply{}, errors.New("the fake service did not receive the file-reading result")
}
