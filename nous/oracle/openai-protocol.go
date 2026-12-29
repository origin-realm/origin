package oracle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// OpenAICompat is the universal translator — it speaks the OpenAI Chat Completions
// protocol on behalf of any provider that adopted it as lingua franca.
// Through this single conduit flow the words of GPT, DeepSeek, Kimi, MiniMax, and Zhipu.
type OpenAICompat struct {
	name             string
	endpoint         string
	sigil            string
	model            string
	client           *http.Client
	headers          map[string]string
	maxResponseBytes int64
	reasoningEffort  string
}

// OpenAIOption configures a provider that speaks the OpenAI protocol.
type OpenAIOption func(*OpenAICompat)

// WithEndpoint overrides the default completions endpoint.
func WithEndpoint(url string) OpenAIOption {
	return func(o *OpenAICompat) { o.endpoint = url }
}

// WithKey provides the authentication sigil.
func WithKey(key string) OpenAIOption {
	return func(o *OpenAICompat) { o.sigil = key }
}

// WithReasoningEffort explicitly selects a reasoning request profile. Empty
// keeps the legacy wire; xhigh and max are the only opt-in values. The request
// preflight refuses unsupported values rather than inferring or falling back.
func WithReasoningEffort(effort string) OpenAIOption {
	return func(o *OpenAICompat) { o.reasoningEffort = effort }
}

// WithHeader adds a provider-specific header to every request.
func WithHeader(key, value string) OpenAIOption {
	return func(o *OpenAICompat) { o.headers[key] = value }
}

// bindTimeout binds this oracle's transport to a span of time.
func (o *OpenAICompat) bindTimeout(d time.Duration) { o.client.Timeout = d }

// bindMaxResponseBytes binds this oracle's reading to a span of bytes.
func (o *OpenAICompat) bindMaxResponseBytes(n int64) { o.maxResponseBytes = n }

// --- Provider constructors: each a dialect of the same tongue ---

// NewOpenAI opens a channel to GPT.
func NewOpenAI(model string, opts ...OpenAIOption) *OpenAICompat {
	return newCompat("gpt", "https://api.openai.com/v1/chat/completions", model, opts...)
}

// NewDeepSeek opens a channel to DeepSeek.
func NewDeepSeek(model string, opts ...OpenAIOption) *OpenAICompat {
	return newCompat("deepseek", "https://api.deepseek.com/chat/completions", model, opts...)
}

// NewKimi opens a channel to Kimi (Moonshot).
func NewKimi(model string, opts ...OpenAIOption) *OpenAICompat {
	return newCompat("kimi", "https://api.moonshot.cn/v1/chat/completions", model, opts...)
}

// NewMiniMax opens a channel to MiniMax.
func NewMiniMax(model string, opts ...OpenAIOption) *OpenAICompat {
	return newCompat("minimax", "https://api.minimaxi.com/v1/chat/completions", model, opts...)
}

// NewZhipu opens a channel to Zhipu GLM.
func NewZhipu(model string, opts ...OpenAIOption) *OpenAICompat {
	return newCompat("glm", "https://open.bigmodel.cn/api/paas/v4/chat/completions", model, opts...)
}

func newCompat(name, endpoint, model string, opts ...OpenAIOption) *OpenAICompat {
	o := &OpenAICompat{
		name:             name,
		endpoint:         endpoint,
		model:            model,
		client:           &http.Client{Timeout: defaultTimeout},
		headers:          make(map[string]string),
		maxResponseBytes: DefaultMaxResponseBytes,
	}
	for _, opt := range opts {
		opt(o)
	}
	return o
}

// --- Covenant fulfillment ---

func (o *OpenAICompat) Name() string { return o.name }

// subject names this oracle as it appears in the text of its errors.
func (o *OpenAICompat) subject() string { return "the " + o.name + " oracle" }

func (o *OpenAICompat) Awaken(_ context.Context) error {
	if o.sigil == "" {
		return fmt.Errorf("the %s oracle cannot awaken without a sigil", o.name)
	}
	if err := checkResponseLimit(o.maxResponseBytes); err != nil {
		return fmt.Errorf("%s cannot awaken: %w", o.subject(), err)
	}
	return nil
}

func (o *OpenAICompat) Silence(_ context.Context) error { return nil }

// Commune sends a petition and awaits the whole revelation.
//
// A petition that cannot be inscribed, and a response bound that cannot be
// honoured, are refused before any request is made. At most the bound plus one
// byte of decoded reply is read, whatever the status; a longer reply fails with
// ErrResponseTooLarge and no revelation, whole or partial, is returned.
// An OpenAI-compatible reply must finish with stop and text without tool calls
// or a refusal. An error envelope or unusable finish returns no revelation and
// an ErrCompletionRefused cause. The call does not retry.
func (o *OpenAICompat) Commune(ctx context.Context, petition *Petition) (*Revelation, error) {
	return o.commune(ctx, petition, nil)
}

// CommuneWithReceipt sends a petition as Commune does and returns, beside the
// revelation and the error, a receipt of how far this invocation got. Apart
// from the two differences below, the revelation and the error are the ones
// Commune would have returned for the same exchange; the receipt is additional,
// and is returned on every normal return, refusals included.
//
// The receipt is a local observation, not a proof about the network: see
// ExchangeReceipt for what each field covers, and this file's package comment
// for what a receipt can never mean. It carries no petition text, no provider
// text, no header value and no URL, only fixed-size values derived from what
// this process built and read.
//
// Two things differ from Commune, both deliberately. First, the id: a receipt
// needs a correlation value, so the zero id is refused before any request is
// built, with ErrReceiptInvocationID. Second, redirects: this call dispatches
// through a per-call copy of the oracle's client whose redirect policy stops
// before following, so the first response — a 3xx included — is what the
// receipt describes and no second request is made. The copy shares the oracle's
// transport, timeout and jar; the oracle itself is not modified, and Commune
// and CommuneStream keep the behavior they always had.
func (o *OpenAICompat) CommuneWithReceipt(ctx context.Context, petition *Petition, id InvocationID) (*Revelation, ExchangeReceipt, error) {
	observation := newExchangeObservation(FamilyOpenAI, o.model, o.endpoint, id, o.maxResponseBytes)
	revelation, err := o.commune(ctx, petition, observation)
	return revelation, observation.receipt(err), err
}

// commune is the whole OpenAI exchange, shared by Commune and
// CommuneWithReceipt. Both enforce the same reply policy; only the receipted
// path wraps the response body or copies the client.
func (o *OpenAICompat) commune(ctx context.Context, petition *Petition, observation *exchangeObservation) (*Revelation, error) {
	if observation != nil && observation.id.isZero() {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s refuses an empty invocation id: %w", o.subject(), ErrReceiptInvocationID)
	}
	if err := checkResponseLimit(o.maxResponseBytes); err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s will not listen: %w", o.subject(), err)
	}
	if err := validatePetition(petition); err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s refuses the petition: %w", o.subject(), err)
	}
	if o.reasoningEffort != "" && o.reasoningEffort != "xhigh" && o.reasoningEffort != "max" || o.reasoningEffort != "" && (petition.MaxTokens < 0 || petition.Temperature > 0) {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("%s refuses the explicit reasoning profile", o.subject())
	}

	payload, err := json.Marshal(o.buildRequest(petition))
	if err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("the petition could not be inscribed: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(payload))
	if err != nil {
		observation.record(OutcomePreflightRefused)
		return nil, fmt.Errorf("the petition could not be inscribed: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+o.sigil)
	for k, v := range o.headers {
		req.Header.Set(k, v)
	}

	observation.prepared(payload)
	client := observation.client(o.client)
	observation.dispatch()
	resp, err := client.Do(req)
	if err != nil {
		observation.record(OutcomeTransportFailed)
		return nil, fmt.Errorf("communion was severed: %w", err)
	}
	observation.observe(resp)
	defer resp.Body.Close()

	respBody, readErr := readBounded(resp.Body, o.maxResponseBytes)
	observation.read()

	if resp.StatusCode != http.StatusOK {
		observation.record(OutcomeStatusRefused)
		return nil, silenceError(o.subject(), resp.StatusCode, respBody, readErr)
	}
	if readErr != nil {
		observation.record(OutcomeBodyRefused)
		return nil, revelationError(o.subject(), readErr)
	}

	completion := inspectOpenAICompletion(respBody)
	if observation != nil {
		observation.completion = completion
	}
	completionErr := completion.replyError()
	// A declared cutoff, filter or error envelope wins over a decode error in
	// the accompanying text. A refused reply need not contain decodable text.
	if completionErr != nil && (completion.FinishPresent || completion.EnvelopeError == FactPresent) {
		observation.record(OutcomeCompletionRefused)
		return nil, completionErr
	}
	var result oaiResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		observation.record(OutcomeJSONRefused)
		return nil, fmt.Errorf("the revelation could not be interpreted: %w", err)
	}

	if len(result.Choices) == 0 {
		observation.record(OutcomeEmptyChoiceRefused)
		return nil, fmt.Errorf("the %s oracle spoke nothing", o.name)
	}
	if completionErr != nil {
		observation.record(OutcomeCompletionRefused)
		return nil, completionErr
	}

	observation.record(OutcomeRevelationReturned)
	observation.returnedOpenAIContent(result.Choices[0].Message.Content)
	return &Revelation{
		Content: result.Choices[0].Message.Content,
	}, nil
}

// CommuneStream carries the result of one Commune over a channel. It is not
// SSE: the whole revelation is gathered first, then sent as a single Fragment
// with Done set, or the failure is sent as a single Fragment bearing Err, and
// the channel is closed. Every refusal Commune can raise arrives that way.
func (o *OpenAICompat) CommuneStream(ctx context.Context, petition *Petition) (<-chan Fragment, error) {
	ch := make(chan Fragment, 1)
	go func() {
		defer close(ch)
		rev, err := o.Commune(ctx, petition)
		if err != nil {
			ch <- Fragment{Err: err}
			return
		}
		ch <- Fragment{Content: rev.Content, Done: true}
	}()
	return ch, nil
}

// buildRequest translates a Petition into the OpenAI wire format.
// All providers that speak this tongue accept the same shape.
func (o *OpenAICompat) buildRequest(p *Petition) oaiRequest {
	messages := make([]oaiMessage, 0, len(p.Dialogue))
	for _, u := range p.Dialogue {
		var role string
		switch u.Voice {
		case VoiceSystem:
			role = "system"
		case VoiceSoul:
			role = "user"
		case VoiceOracle:
			role = "assistant"
		}
		messages = append(messages, oaiMessage{Role: role, Content: u.Content})
	}

	maxTokens := p.MaxTokens
	if maxTokens == 0 {
		maxTokens = 256
	}

	req := oaiRequest{
		Model:    o.model,
		Messages: messages,
	}
	if o.reasoningEffort != "" {
		req.MaxCompletionTokens = maxTokens
		req.ReasoningEffort = o.reasoningEffort
		return req
	}
	if maxTokens > 0 {
		req.MaxTokens = maxTokens
	}
	if p.Temperature > 0 {
		req.Temperature = p.Temperature
	}
	return req
}

// --- Wire types (OpenAI Chat Completions) ---

type oaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type oaiRequest struct {
	Model               string       `json:"model"`
	Messages            []oaiMessage `json:"messages"`
	MaxTokens           int          `json:"max_tokens,omitempty"`
	Temperature         float64      `json:"temperature,omitempty"`
	MaxCompletionTokens int          `json:"max_completion_tokens,omitempty"`
	ReasoningEffort     string       `json:"reasoning_effort,omitempty"`
}

type oaiResponse struct {
	Choices []struct {
		Message oaiMessage `json:"message"`
	} `json:"choices"`
	Usage struct {
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// A bounded JSON entity can be locally readable without proving a normal
// provider stop. Collect the same facts for the return policy and the receipt.
func inspectOpenAICompletion(raw []byte) (note CompletionObservation) {
	note.Inspected = true
	if !utf8.Valid(raw) {
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if !uniqueCompletionValue(decoder, 0) {
		return
	}
	if _, err := decoder.Token(); err != io.EOF {
		return
	}
	root, ok := completionObject(raw, "choices", "error")
	if !ok {
		return
	}
	if value, present := root["error"]; !present {
		note.EnvelopeError = FactAbsent
	} else if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		note.EnvelopeError = FactNull
	} else {
		note.EnvelopeError = FactPresent
		return
	}
	choicesRaw, present := root["choices"]
	note.ChoicesPresent = present
	if !present || len(bytes.TrimSpace(choicesRaw)) == 0 || bytes.TrimSpace(choicesRaw)[0] != '[' {
		return
	}
	var choices []json.RawMessage
	if json.Unmarshal(choicesRaw, &choices) != nil {
		return
	}
	note.ChoiceCount = uint32(len(choices))
	if len(choices) == 0 {
		return
	}
	choice, ok := completionObject(choices[0], "index", "finish_reason", "message")
	if !ok {
		return
	}
	index, present := choice["index"]
	note.ChoiceIndexPresent = present
	var indexErr error
	if present {
		note.ChoiceIndex, indexErr = strconv.ParseInt(string(bytes.TrimSpace(index)), 10, 64)
	}
	finishRaw, present := choice["finish_reason"]
	note.FinishPresent = present
	finish, ok := completionString(finishRaw)
	if !present || !ok {
		return
	}
	switch finish {
	case "stop":
		note.Finish = FinishStop
	case "length":
		note.Finish = FinishLength
	case "tool_calls":
		note.Finish = FinishToolCalls
	case "function_call":
		note.Finish = FinishFunctionCall
	case "content_filter":
		note.Finish = FinishContentFilter
	default:
		note.Finish = FinishUnknown
	}
	message, ok := completionObject(choice["message"], "role", "content", "tool_calls", "function_call", "refusal")
	if !ok {
		return
	}
	content, ok := completionString(message["content"])
	if !ok {
		return
	}
	note.ContentPresent = true
	note.ContentSHA256 = sha256.Sum256([]byte(content))
	note.ToolCalls = completionSideField(message, "tool_calls", '[')
	note.FunctionCall = completionSideField(message, "function_call", '{')
	note.Refusal = completionSideField(message, "refusal", '"')
	// This HTTP reader records a JSON null refusal as FactNull; textOnly
	// treats it as no refusal. When present, tool_calls and function_call
	// must be an array and an object, respectively. A null value in either
	// of those fields invalidates the observation.
	role, _ := completionString(message["role"])
	note.Valid = note.ChoiceIndexPresent && indexErr == nil && note.ChoiceIndex >= 0 && role == "assistant" &&
		note.ToolCalls != FactNull && note.ToolCalls != FactMalformed && note.FunctionCall != FactNull &&
		note.FunctionCall != FactMalformed && note.Refusal != FactMalformed
	return
}

// replyError gates the ordinary text return. It does not impose the stricter
// receipt binding and single-choice requirements of AcceptAnswer.
func (c CompletionObservation) replyError() error {
	if c.EnvelopeError == FactPresent {
		return ErrCompletionProviderError
	}
	switch c.Finish {
	case FinishLength:
		return ErrCompletionIncomplete
	case FinishContentFilter:
		return ErrCompletionFiltered
	case FinishStop:
		if c.ContentPresent && c.textOnly() {
			return nil
		}
	}
	return ErrCompletionUnknown
}

func (ob *exchangeObservation) returnedOpenAIContent(content string) {
	if ob != nil {
		ob.completion.ResultReturned = true
		ob.completion.ResultContentSHA256 = sha256.Sum256([]byte(content))
	}
}

func completionString(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var value string
	err := json.Unmarshal(raw, &value)
	return value, err == nil
}

func completionObject(raw json.RawMessage, known ...string) (map[string]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, false
	}
	for key := range fields {
		for _, name := range known {
			if strings.EqualFold(key, name) && key != name {
				return nil, false
			}
		}
	}
	return fields, true
}

func completionSideField(fields map[string]json.RawMessage, name string, shape byte) CompletionFact {
	raw, present := fields[name]
	if !present {
		return FactAbsent
	}
	raw = bytes.TrimSpace(raw)
	if bytes.Equal(raw, []byte("null")) {
		return FactNull
	}
	if len(raw) == 0 || raw[0] != shape {
		return FactMalformed
	}
	if shape == '[' {
		var values []json.RawMessage
		if json.Unmarshal(raw, &values) != nil {
			return FactMalformed
		}
		if len(values) == 0 {
			return FactEmpty
		}
	} else if shape == '"' {
		value, ok := completionString(raw)
		if !ok {
			return FactMalformed
		}
		if value == "" {
			return FactEmpty
		}
	}
	return FactPresent
}

// The response bound caps allocation; the independent depth bound caps this
// observational parser's nesting. Ordinary JSON decoding retains its own rules.
func uniqueCompletionValue(decoder *json.Decoder, depth int) bool {
	if depth > 64 {
		return false
	}
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delim, compound := token.(json.Delim)
	if !compound {
		return true
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for decoder.More() {
			token, err := decoder.Token()
			key, ok := token.(string)
			if err != nil || !ok || seen[strings.ToLower(key)] {
				return false
			}
			seen[strings.ToLower(key)] = true
			if !uniqueCompletionValue(decoder, depth+1) {
				return false
			}
		}
		end, err := decoder.Token()
		return err == nil && end == json.Delim('}')
	case '[':
		for decoder.More() {
			if !uniqueCompletionValue(decoder, depth+1) {
				return false
			}
		}
		end, err := decoder.Token()
		return err == nil && end == json.Delim(']')
	default:
		return false
	}
}
