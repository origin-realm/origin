package oracle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Anthropic implements the Oracle covenant using the Anthropic Messages API.
// Claude speaks a dialect no other oracle shares.
type Anthropic struct {
	sigil            string
	model            string
	endpoint         string
	client           *http.Client
	maxResponseBytes int64
	thinkingDisabled bool
}

// AnthropicOption configures the Anthropic oracle.
type AnthropicOption func(*Anthropic)

// WithAnthropicEndpoint overrides the default Messages API endpoint.
func WithAnthropicEndpoint(endpoint string) AnthropicOption {
	return func(a *Anthropic) { a.endpoint = endpoint }
}

// WithAnthropicKey sets the API key used for authentication.
func WithAnthropicKey(key string) AnthropicOption {
	return func(a *Anthropic) { a.sigil = key }
}

// WithAnthropicThinkingDisabled leaves the output budget for the answer on
// models that support thinking.type=disabled, such as Haiku 5.5.
func WithAnthropicThinkingDisabled() AnthropicOption {
	return func(a *Anthropic) { a.thinkingDisabled = true }
}

// bindTimeout binds this oracle's transport to a span of time.
func (a *Anthropic) bindTimeout(d time.Duration) { a.client.Timeout = d }

// bindMaxResponseBytes binds this oracle's reading to a span of bytes.
func (a *Anthropic) bindMaxResponseBytes(n int64) { a.maxResponseBytes = n }

// NewAnthropic consecrates a Claude oracle.
func NewAnthropic(model string, opts ...AnthropicOption) *Anthropic {
	a := &Anthropic{
		model:            model,
		endpoint:         "https://api.anthropic.com/v1/messages",
		client:           &http.Client{Timeout: defaultTimeout},
		maxResponseBytes: DefaultMaxResponseBytes,
	}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

func (a *Anthropic) Name() string { return "claude" }

// subject names this oracle as it appears in the text of its errors.
func (a *Anthropic) subject() string { return "the oracle" }

func (a *Anthropic) Awaken(_ context.Context) error {
	if a.sigil == "" {
		return fmt.Errorf("the oracle cannot awaken without a sigil")
	}
	if err := checkResponseLimit(a.maxResponseBytes); err != nil {
		return fmt.Errorf("%s cannot awaken: %w", a.subject(), err)
	}
	return nil
}

func (a *Anthropic) Silence(_ context.Context) error { return nil }

// Commune sends a petition and awaits the whole revelation.
//
// A petition that cannot be inscribed, and a response bound that cannot be
// honoured, are refused before any request is made. At most the bound plus one
// byte of decoded reply is read, whatever the status; a longer reply fails with
// ErrResponseTooLarge and no revelation, whole or partial, is returned.
func (a *Anthropic) Commune(ctx context.Context, petition *Petition) (*Revelation, error) {
	return a.commune(ctx, petition, nil, nil)
}

// CommuneWithReceipt sends a petition as Commune does and returns, beside the
// revelation and the error, a receipt of how far this invocation got. Apart
// from the two differences below, the revelation and the error are the ones
// Commune would have returned for the same exchange; the receipt is additional,
// and is returned on every normal return, refusals included.
//
// The receipt is a local observation, not a proof about the network: see
// ExchangeReceipt for what each field covers, and receipt.go for what a receipt
// can never mean. It carries no petition text, no provider text, no header
// value and no URL, only fixed-size values derived from what this process built
// and read.
//
// Two things differ from Commune, both deliberately. First, the id: a receipt
// needs a correlation value, so the zero id is refused before any request is
// built, with ErrReceiptInvocationID. Second, redirects: this call dispatches
// through a per-call copy of the oracle's client whose redirect policy stops
// before following, so the first response — a 3xx included — is what the
// receipt describes and no second request is made. The copy shares the oracle's
// transport, timeout and jar; the oracle itself is not modified, and Commune
// and CommuneStream keep the behavior they always had.
//
// An empty Claude reply stays what it always was: a revelation that says
// nothing, not a failure, and its receipt says revelation-returned.
func (a *Anthropic) CommuneWithReceipt(ctx context.Context, petition *Petition, id InvocationID) (*Revelation, ExchangeReceipt, error) {
	observation := newExchangeObservation(FamilyAnthropic, a.model, a.endpoint, id, a.maxResponseBytes)
	revelation, err := a.commune(ctx, petition, observation, nil)
	return revelation, observation.receipt(err), err
}

// AnthropicUsage is the metered part of a Messages response, in tokens.
type AnthropicUsage struct {
	Input      int64 `json:"input_tokens"`
	Output     int64 `json:"output_tokens"`
	CacheRead  int64 `json:"cache_read_input_tokens"`
	CacheWrite int64 `json:"cache_creation_input_tokens"`
}

// AnthropicMeter carries the response fields budgeted hosts need. Missing
// usage is different from zero usage; errors never confirm a charge.
type AnthropicMeter struct {
	Model      string
	StopReason string
	Usage      *AnthropicUsage
}

// CommuneMetered uses the same bounded, redirect-free exchange as
// CommuneWithReceipt, and additionally exposes the parsed metering fields.
func (a *Anthropic) CommuneMetered(ctx context.Context, petition *Petition, id InvocationID) (*Revelation, AnthropicMeter, ExchangeReceipt, error) {
	observation := newExchangeObservation(FamilyAnthropic, a.model, a.endpoint, id, a.maxResponseBytes)
	var meter AnthropicMeter
	revelation, err := a.commune(ctx, petition, observation, &meter)
	return revelation, meter, observation.receipt(err), err
}

// commune is the whole Anthropic exchange, shared by Commune and
// CommuneWithReceipt. A nil observation is never consulted: the ordinary path
// performs the same calls in the same order with the same errors as before, and
// only the receipted path wraps the response body or copies the client.
func (a *Anthropic) commune(ctx context.Context, petition *Petition, observation *exchangeObservation, meter *AnthropicMeter) (*Revelation, error) {
	if observation != nil && observation.id.isZero() {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s refuses an empty invocation id: %w", a.subject(), ErrReceiptInvocationID)
	}
	if err := checkResponseLimit(a.maxResponseBytes); err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s will not listen: %w", a.subject(), err)
	}
	if err := validatePetition(petition); err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s refuses the petition: %w", a.subject(), err)
	}

	payload, err := json.Marshal(a.buildRequest(petition))
	if err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("the petition could not be inscribed: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, bytes.NewReader(payload))
	if err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("the petition could not be inscribed: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", a.sigil)
	req.Header.Set("anthropic-version", "2023-06-01")

	observation.prepared(payload)
	client := observation.client(a.client)
	observation.dispatch()
	resp, err := client.Do(req)
	if err != nil {
		observation.record(OutcomeTransportFailed)
		return nil, fmt.Errorf("communion was severed: %w", err)
	}
	observation.observe(resp)
	defer resp.Body.Close()

	respBody, readErr := readBounded(resp.Body, a.maxResponseBytes)
	observation.read()

	if resp.StatusCode != http.StatusOK {
		observation.record(OutcomeStatusRefused)
		return nil, silenceError(a.subject(), resp.StatusCode, respBody, readErr)
	}
	if readErr != nil {
		observation.record(OutcomeBodyRefused)
		return nil, revelationError(a.subject(), readErr)
	}

	var result anthResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		observation.record(OutcomeJSONRefused)
		return nil, fmt.Errorf("the revelation could not be interpreted: %w", err)
	}
	if meter != nil {
		*meter = AnthropicMeter{Model: result.Model, StopReason: result.StopReason, Usage: result.Usage}
	}

	observation.record(OutcomeRevelationReturned)
	return &Revelation{
		Content: result.text(),
	}, nil
}

// CommuneStream carries the result of one Commune over a channel. It is not
// SSE: the whole revelation is gathered first, then sent as a single Fragment
// with Done set, or the failure is sent as a single Fragment bearing Err, and
// the channel is closed. Every refusal Commune can raise arrives that way.
func (a *Anthropic) CommuneStream(ctx context.Context, petition *Petition) (<-chan Fragment, error) {
	ch := make(chan Fragment, 1)
	go func() {
		defer close(ch)
		rev, err := a.Commune(ctx, petition)
		if err != nil {
			ch <- Fragment{Err: err}
			return
		}
		ch <- Fragment{Content: rev.Content, Done: true}
	}()
	return ch, nil
}

// buildRequest translates a Petition into the Anthropic wire format.
func (a *Anthropic) buildRequest(p *Petition) anthRequest {
	var system string
	messages := make([]anthMessage, 0, len(p.Dialogue))

	for _, u := range p.Dialogue {
		switch u.Voice {
		case VoiceSystem:
			system = u.Content
		case VoiceSoul:
			messages = append(messages, anthMessage{Role: "user", Content: u.Content})
		case VoiceOracle:
			messages = append(messages, anthMessage{Role: "assistant", Content: u.Content})
		}
	}

	maxTokens := p.MaxTokens
	if maxTokens == 0 {
		maxTokens = 256
	}

	req := anthRequest{
		Model:     a.model,
		MaxTokens: maxTokens,
		System:    system,
		Messages:  messages,
	}
	if a.thinkingDisabled {
		req.Thinking = &anthThinking{Type: "disabled"}
	}
	// An oracle's fire is bound by the petitioner's choice; a silent petition
	// leaves the flame to the API's own default.
	if p.Temperature > 0 {
		req.Temperature = p.Temperature
	}
	return req
}

// --- Wire types (Anthropic Messages API) ---

type anthMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthRequest struct {
	Model       string        `json:"model"`
	MaxTokens   int           `json:"max_tokens"`
	System      string        `json:"system,omitempty"`
	Temperature float64       `json:"temperature,omitempty"`
	Messages    []anthMessage `json:"messages"`
	Thinking    *anthThinking `json:"thinking,omitempty"`
}

type anthThinking struct {
	Type string `json:"type"`
}

type anthResponse struct {
	Model      string          `json:"model"`
	Content    []anthBlock     `json:"content"`
	StopReason string          `json:"stop_reason"`
	Usage      *AnthropicUsage `json:"usage"`
}

func (r *anthResponse) text() string {
	var s string
	for _, block := range r.Content {
		if block.Type == "text" {
			s += block.Text
		}
	}
	return s
}

type anthBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
