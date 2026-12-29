package oracle

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Exchange receipts
// =================
//
// A receipt is an opt-in eyewitness note about one communion: what this process
// built, what it handed to its own HTTP client, and what it drew back, reduced
// to fixed-size values that can be compared and correlated without carrying
// anything the provider said.
//
// A receipt is a local observation, and it says exactly that much. It is not
// proof about packets: nothing here sees TCP or TLS, HTTP headers, transfer
// framing, compressed bytes, or an acknowledgement from any server. It is not
// proof about effect: this process can know that it asked, and cannot know from
// any response whether a provider executed anything, charged anyone, or kept
// the entity — once a request reaches the client's Do, the external effect is
// unknown, and it stays unknown even when a well-formed revelation comes back.
// And it is not anonymized data: a digest of a model name, a host, a request
// body or a response prefix is derived from content that may be guessed and
// confirmed. A receipt is sensitive metadata, not a redaction.
//
// What a receipt does cover is exact. RequestBodySHA256 covers the bytes of the
// JSON entity the selected engine serialized and handed to the initial
// http.Request — after translation, defaults and escaping, and not the petition
// it came from. ResponseReadSHA256 covers the bytes the engine actually drew
// from the final response body through its bounded reader, including the one
// byte that proves a reply passed its bound. Both are prefix digests of a local
// entity, never a claim that those bytes reached a server or came back whole.
//
// Ownership is unchanged from the covenant. The caller must not mutate a
// petition or an oracle's configuration while an exchange is running, because
// serialization reads them; a caller's own correlation values are its own
// policy. Every call owns its observation, its body wrapper and, when it takes
// a receipt, its own copy of the client, so concurrent calls of one oracle
// share no per-call state, and nothing here retains a caller's map or slice
// after serialization. A receipt is a value: copying it copies all of it, and
// mutating a copy reaches nothing else.

// InvocationID is the caller's correlation value for one observed communion.
//
// The world chooses it; no oracle generates, stores, registers or reuses one.
// The same ID may be given to many calls and that means nothing more than the
// caller makes of it: an ID is not a network request identifier, not a
// deduplication token, and no two calls bearing one ID are the same effect.
// A caller who needs uniqueness owns that policy.
type InvocationID [16]byte

// isZero reports whether no correlation value was given.
func (id InvocationID) isZero() bool { return id == InvocationID{} }

// ErrReceiptInvocationID is raised when a receipt is asked for under the zero
// invocation id, before any request is built. A receipt that cannot be told
// apart from another is refused like any other unusable petition.
var ErrReceiptInvocationID = errors.New("the invocation id is empty")

// Family names the protocol engine that observed one exchange.
type Family uint8

const (
	// FamilyUnspecified is the zero value: no engine observed anything.
	FamilyUnspecified Family = iota

	// FamilyOpenAI is the OpenAI tongue, spoken by OpenAI, DeepSeek, Kimi,
	// MiniMax and Zhipu.
	FamilyOpenAI

	// FamilyAnthropic is the Anthropic rite, spoken only by Claude.
	FamilyAnthropic
)

// ApplicationOutcome names the last thing the application path did, stated
// once for both families.
type ApplicationOutcome uint8

const (
	// OutcomeNotRun is the zero value: the application path never started.
	OutcomeNotRun ApplicationOutcome = iota

	// OutcomePreflightRefused is a refusal before any request existed: an
	// unusable bound, a petition that cannot be inscribed, an empty invocation
	// id, or an endpoint the request constructor will not accept.
	OutcomePreflightRefused

	// OutcomeTransportFailed is a request that was prepared and dispatched,
	// and for which Do returned an error.
	OutcomeTransportFailed

	// OutcomeStatusRefused is a reply whose status was not 200, whatever
	// became of its body.
	OutcomeStatusRefused

	// OutcomeBodyRefused is a 200 whose body could not be drawn whole: it
	// passed the bound, or the read failed, or both.
	OutcomeBodyRefused

	// OutcomeJSONRefused is a 200 whose body was read whole and would not
	// parse as this family's reply shape.
	OutcomeJSONRefused

	// OutcomeEmptyChoiceRefused is an OpenAI reply that parsed but carried no
	// choice. The Anthropic rite has no such outcome: an empty Claude reply is
	// a revelation that says nothing, not a failure.
	OutcomeEmptyChoiceRefused

	// OutcomeRevelationReturned is a revelation returned to the caller. It
	// says nothing about what the provider did, only what this process read.
	OutcomeRevelationReturned

	// OutcomeCompletionRefused is a bounded OpenAI reply rejected for its
	// completion metadata. No revelation was returned; Completion holds the
	// observed finish or error-envelope facts without the provider's text.
	OutcomeCompletionRefused
)

// Cancellation classifies a returned error by its membership, so that a severed
// communion is named without quoting anything the provider said.
type Cancellation uint8

const (
	// CancellationNone is the zero value: the error, if any, was neither.
	CancellationNone Cancellation = iota

	// CancellationCanceled means the returned error carries context.Canceled.
	CancellationCanceled

	// CancellationDeadline means the returned error carries
	// context.DeadlineExceeded, the client's own timeout included.
	CancellationDeadline
)

// ExternalEffect is what this process can say about the world beyond it. There
// are only two honest answers, and the stronger one is never available.
type ExternalEffect uint8

const (
	// EffectNotDispatched is the zero value: no request ever reached the
	// client's Do, so this process asked nothing of anyone.
	EffectNotDispatched ExternalEffect = iota

	// EffectUnknown means Do was invoked. Whatever happened next — success,
	// refusal, cancellation, a parse failure — the effect outside this process
	// is unknown, and a transport may have made more physical attempts than
	// this process counted.
	EffectUnknown
)

// Representation names exactly what the two digests cover, so that a receipt
// cannot be read as covering anything else.
type Representation uint8

const (
	// RepresentationUnspecified is the zero value of a receipt no method
	// produced.
	RepresentationUnspecified Representation = iota

	// RepresentationJSONRequestDecodedResponse is the fixed representation of
	// every receipt these methods return: the JSON request entity this process
	// serialized, and the decoded response body this process read.
	RepresentationJSONRequestDecodedResponse
)

// RedirectPolicy names what one receipted call does about a redirect. It is a
// deliberate policy of the receipt methods; Commune and CommuneStream keep the
// transport's own behavior.
type RedirectPolicy uint8

const (
	// RedirectUnspecified is the zero value of a receipt no method produced.
	RedirectUnspecified RedirectPolicy = iota

	// RedirectStopBeforeFollow returns the first response, redirect or not,
	// without asking the Location it names for anything. A 3xx reply is then
	// refused as a failing status and no second hop is made.
	RedirectStopBeforeFollow
)

// CompletionFinish is the provider's declared finish category, not a statement
// that local decoding, the external effect or resident admission completed.
type CompletionFinish uint8

const (
	FinishUnobserved CompletionFinish = iota
	FinishStop
	FinishLength
	FinishToolCalls
	FinishFunctionCall
	FinishContentFilter
	FinishUnknown
)

// CompletionFact distinguishes an unobserved field from observed absence,
// null, empty, present and malformed values. Null is never inferred as absent.
type CompletionFact uint8

const (
	FactUnobserved CompletionFact = iota
	FactAbsent
	FactNull
	FactEmpty
	FactPresent
	FactMalformed
)

// CompletionObservation holds only bounded, value-copy facts from an OpenAI
// response. Valid describes canonical, unambiguous metadata. JudgeCompletion
// checks whether those facts establish a complete reply.
// Unknown finish strings are reduced to FinishUnknown; no provider text stays.
// ResultReturned describes the ordinary local return independently of Finish.
type CompletionObservation struct {
	Inspected bool
	Valid     bool
	// EnvelopeError records only whether the root error is absent, null or
	// non-null; the provider's error value never remains in the receipt.
	EnvelopeError       CompletionFact
	ChoicesPresent      bool
	ChoiceCount         uint32
	ChoiceIndexPresent  bool
	ChoiceIndex         int64
	FinishPresent       bool
	Finish              CompletionFinish
	ToolCalls           CompletionFact
	FunctionCall        CompletionFact
	Refusal             CompletionFact
	ContentPresent      bool
	ContentSHA256       [32]byte
	ResultReturned      bool
	ResultContentSHA256 [32]byte
}

// The names of the enumerated fields, used when a receipt is rendered.
var (
	familyNames = []string{"unspecified", "openai", "anthropic"}

	applicationOutcomeNames = []string{
		"not-run",
		"preflight-refused",
		"transport-failed",
		"status-refused",
		"body-refused",
		"json-refused",
		"empty-choice-refused",
		"revelation-returned",
		"completion-refused",
	}

	cancellationNames = []string{"none", "canceled", "deadline"}

	externalEffectNames = []string{"not-dispatched", "unknown"}

	representationNames = []string{
		"unspecified",
		"json-request-body_and_client-decoded-response-body",
	}

	redirectPolicyNames = []string{"unspecified", "stop-before-follow"}

	completionFinishNames = []string{"unobserved", "stop", "length", "tool_calls", "function_call", "content_filter", "unknown"}
	completionFactNames   = []string{"unobserved", "absent", "null", "empty", "present", "malformed"}
)

// enumerated names one enumerated receipt field, falling back to its number so
// that a value this build does not know still renders without lying.
func enumerated[E ~uint8](names []string, value E) string {
	if int(value) < len(names) {
		return names[value]
	}
	return fmt.Sprintf("%d", uint8(value))
}

func (f Family) String() string { return enumerated(familyNames, f) }

func (o ApplicationOutcome) String() string { return enumerated(applicationOutcomeNames, o) }

func (c Cancellation) String() string { return enumerated(cancellationNames, c) }

func (e ExternalEffect) String() string { return enumerated(externalEffectNames, e) }

func (r Representation) String() string { return enumerated(representationNames, r) }

func (p RedirectPolicy) String() string { return enumerated(redirectPolicyNames, p) }

func (f CompletionFinish) String() string { return enumerated(completionFinishNames, f) }

func (f CompletionFact) String() string { return enumerated(completionFactNames, f) }

// ExchangeReceipt is the fixed-size eyewitness note of one observed communion.
//
// Every field is a scalar, a small enumeration, or a SHA256 digest held in a
// fixed array. A receipt holds no slice, map, pointer, error or raw provider
// text, and it is returned by value, so no caller can reach another's note
// through it and a copy of one is the whole of it. Its memory cost is fixed
// whatever the reply weighed.
//
// A zero receipt is the note of nothing: no engine observed, no request was
// prepared, no dispatch reached the client. Every field that describes an
// exchange that did not happen is left at its zero value, and each such field
// below says what it means. Fields are meaningful together: a digest without
// the boolean that says the thing it covers existed means nothing.
type ExchangeReceipt struct {
	// InvocationID is the caller's correlation value for this exchange, never
	// generated here.
	InvocationID InvocationID

	// Family names the protocol engine that observed the exchange.
	Family Family

	// ConfiguredModelSHA256 is the SHA256 of the model string the oracle was
	// configured with. It identifies a configured name, not a revision a
	// provider served.
	ConfiguredModelSHA256 [32]byte

	// EndpointIdentitySHA256 is the SHA256 of the configured endpoint's origin
	// alone: its lowercased scheme, its lowercased hostname and its explicit
	// port, each length-prefixed as its own field. Path, query, userinfo and
	// fragment are excluded entirely.
	//
	// This identifies a destination host, not a route. Which API revision was
	// addressed remains the caller's own deployment evidence. It is the zero
	// digest when the endpoint could not be parsed or names no origin — no
	// scheme, or no hostname — and no URL text is hashed in its place. A
	// receipt may then still show a prepared request that the transport later
	// refused, because the request constructor is the one that judges the
	// endpoint.
	EndpointIdentitySHA256 [32]byte

	// RequestPrepared is true once the engine had built the exact request it
	// was about to dispatch. It can be true when the dispatch then failed, or
	// when the context was already canceled: preparing is local.
	RequestPrepared bool

	// RequestBodyBytes is the length of the serialized JSON entity, and
	// RequestBodySHA256 is its digest, taken from the same buffer the request
	// body was built from. Zero values mean no request was prepared. This is a
	// complete local representation of the entity, and it does not prove that
	// any transport read it or any server received it.
	RequestBodyBytes  int64
	RequestBodySHA256 [32]byte

	// ClientDoInvocations counts this process's calls to the client's Do: 0 or
	// 1, never more. It is not a count of TCP connections, TLS handshakes,
	// server invocations or physical attempts: a transport may replay or retry
	// an entity internally under a single Do, so 1 does not certify one
	// attempt, and 0 is the only value that certifies nothing was asked.
	ClientDoInvocations uint8

	// HTTPStatus is the status of the response Do returned, or 0 when no
	// response arrived. A response with no body still has a status.
	HTTPStatus int

	// ResponseObserved is true once a response arrived, whatever its status
	// and whatever became of its body. It is what distinguishes an observed
	// empty body — zero bytes with the digest of the empty string — from no
	// response at all, where the read fields stay at zero.
	ResponseObserved bool

	// ResponseReadBytes is how many bytes the engine drew from the final
	// response body, and ResponseReadSHA256 is the digest of exactly those
	// bytes, in order. The count includes the one byte that proves a reply
	// passed its bound.
	//
	// Both cover the decoded body only, as the engine saw it: compressed byte
	// totals and chunk framing are not available here, and a prefix digest
	// taken from a body that failed or passed its bound is never a
	// whole-response digest.
	ResponseReadBytes  int64
	ResponseReadSHA256 [32]byte

	// ResponseEOF is true when the underlying body reported the end of the
	// wire to the engine's own reads. It is a report about the reader, not
	// about the provider, and it stays false whenever the read was cut short
	// instead: a reply that passed its bound, or one whose read failed, can
	// end without the reader ever saying the wire ended.
	ResponseEOF bool

	// ResponseLimitExceeded is true when the reply passed its configured
	// bound: the engine drew more bytes than that bound allowed, which only the
	// one extra byte can prove. It is decided by the count actually drawn under
	// the bound this invocation was given, and never by an error that mentions
	// a size, so a reply that carries such an error while staying inside its
	// bound is not called oversized. It can stand beside ResponseEOF when the
	// body handed back its last byte and the end of the wire in the same read,
	// and beside ResponseReadFailed when it also failed.
	ResponseLimitExceeded bool

	// ResponseReadFailed is true when a read of the body returned an error
	// other than the end of the wire, whether or not bytes came with it. Those
	// bytes are still counted and hashed above. A reply that only passed its
	// bound is not a read failure, and a read failure is not a bound failure,
	// though one read can produce both.
	ResponseReadFailed bool

	// BodyCloseAttempted is true once the response body was closed, and
	// BodyCloseFailed reports whether that close returned an error. The close
	// happens before this receipt is returned, and exactly once.
	//
	// A close-only error is recorded here and changes nothing else: it does
	// not replace a revelation, does not join the application's error chain,
	// and adds no membership to it.
	BodyCloseAttempted bool
	BodyCloseFailed    bool

	// ApplicationOutcome names how the application path ended. The returned
	// error is the ordinary method's own chain, unchanged; its text is not
	// part of this receipt.
	ApplicationOutcome ApplicationOutcome

	// Cancellation classifies the returned error by membership: canceled,
	// deadline, or neither. It is read from the returned error, never from the
	// context afterward, so a communion that completed despite a canceled
	// context is not called canceled.
	Cancellation Cancellation

	// ExternalEffect is not-dispatched when no request reached Do, and unknown
	// from the moment one does. There is no value that certifies what a
	// provider did.
	ExternalEffect ExternalEffect

	// Representation names what the digests cover, and RedirectPolicy names
	// what this call does about a redirect.
	Representation Representation
	RedirectPolicy RedirectPolicy

	// Completion is zero when no bounded OpenAI response was inspected. It
	// never promotes local EOF or a returned revelation into provider stop.
	Completion CompletionObservation
}

// String renders a receipt for a report or a log that the caller keeps. It
// carries the fixed fields above and nothing else: no petition text, provider
// text, header value or URL can appear here because no receipt field holds one.
func (r ExchangeReceipt) String() string {
	c := r.Completion
	return fmt.Sprintf(
		"receipt{id=%s family=%s model=%s endpoint=%s request=%t/%d/%s do=%d status=%d "+
			"observed=%t read=%d/%s eof=%t limit=%t readFailed=%t close=%t/%t "+
			"outcome=%s cancellation=%s effect=%s representation=%s redirect=%s "+
			"completion={inspected=%t valid=%t envelopeError=%s choices=%t/%d choiceIndex=%t/%d "+
			"finish=%t/%s toolCalls=%s functionCall=%s refusal=%s content=%t/%s result=%t/%s}}",
		hex.EncodeToString(r.InvocationID[:]),
		r.Family,
		hex.EncodeToString(r.ConfiguredModelSHA256[:]),
		hex.EncodeToString(r.EndpointIdentitySHA256[:]),
		r.RequestPrepared, r.RequestBodyBytes, hex.EncodeToString(r.RequestBodySHA256[:]),
		r.ClientDoInvocations,
		r.HTTPStatus,
		r.ResponseObserved,
		r.ResponseReadBytes, hex.EncodeToString(r.ResponseReadSHA256[:]),
		r.ResponseEOF, r.ResponseLimitExceeded, r.ResponseReadFailed,
		r.BodyCloseAttempted, r.BodyCloseFailed,
		r.ApplicationOutcome, r.Cancellation, r.ExternalEffect, r.Representation, r.RedirectPolicy,
		c.Inspected, c.Valid, c.EnvelopeError, c.ChoicesPresent, c.ChoiceCount, c.ChoiceIndexPresent, c.ChoiceIndex,
		c.FinishPresent, c.Finish, c.ToolCalls, c.FunctionCall, c.Refusal,
		c.ContentPresent, hex.EncodeToString(c.ContentSHA256[:]), c.ResultReturned, hex.EncodeToString(c.ResultContentSHA256[:]),
	)
}

// stopBeforeFollow is the redirect policy of one receipted call: the client
// returns the first response, redirect or not, rather than asking the Location
// it names for anything. It is a policy of the new methods only; Commune and
// CommuneStream keep the transport's own behavior.
func stopBeforeFollow(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// exchangeObservation accumulates the receipt of one observed communion.
//
// The zero value is not usable; newExchangeObservation builds it. Every method
// tolerates a nil receiver, so the shared communion path can call it while
// carrying no receipt at all, and the ordinary path of Commune keeps the
// behavior it always had.
type exchangeObservation struct {
	id     InvocationID
	family Family

	modelHash    [32]byte
	endpointHash [32]byte

	requestPrepared bool
	requestBytes    int64
	requestHash     [32]byte

	doInvocations uint8
	effect        ExternalEffect

	observed bool
	status   int
	body     *observedBody

	// limit is the bound this invocation reads its reply under. The bound
	// belongs to the engine instance, so it is carried in here when the note
	// begins; the receipt can then say whether the bytes actually drawn passed
	// it, instead of letting an error mean it.
	limit int64

	limitExceeded bool

	outcome    ApplicationOutcome
	completion CompletionObservation
}

// newExchangeObservation starts the note of one communion: the correlation
// value, the engine that will observe, the two identities that are known before
// any request exists, and the bound this invocation will read its reply under.
func newExchangeObservation(family Family, model, endpoint string, id InvocationID, limit int64) *exchangeObservation {
	return &exchangeObservation{
		id:           id,
		family:       family,
		limit:        limit,
		modelHash:    sha256.Sum256([]byte(model)),
		endpointHash: endpointIdentity(endpoint),
	}
}

// record notes how the application path ended. It is called on every return of
// the shared path, with the outcome that return represents.
func (ob *exchangeObservation) record(outcome ApplicationOutcome) {
	if ob == nil {
		return
	}
	ob.outcome = outcome
}

// prepared notes the serialized entity the engine is about to dispatch. It is
// called once the request object exists, so a request that is prepared and
// then never dispatched is still a prepared request.
func (ob *exchangeObservation) prepared(payload []byte) {
	if ob == nil {
		return
	}
	ob.requestPrepared = true
	ob.requestBytes = int64(len(payload))
	ob.requestHash = sha256.Sum256(payload)
}

// dispatch notes the local Do that is about to happen: one invocation counted,
// and an external effect that is unknown from here on, whatever the outcome.
func (ob *exchangeObservation) dispatch() {
	if ob == nil {
		return
	}
	ob.doInvocations = 1
	ob.effect = EffectUnknown
}

// client returns the client this exchange must dispatch with: the oracle's own
// on the ordinary path, or a per-call copy that stops before following a
// redirect. The copy is shallow, so the oracle's transport, timeout and jar are
// shared as they were, and the oracle itself is never modified. Only what the
// receipted method needs is overridden, and only for this one call.
func (ob *exchangeObservation) client(base *http.Client) *http.Client {
	if ob == nil {
		return base
	}
	client := *base
	client.CheckRedirect = stopBeforeFollow
	return &client
}

// observe notes the response that arrived and wraps its body so that every
// byte the engine draws is counted and hashed as it is drawn. The wrapper adds
// no read of its own: it sees exactly the reads the engine asks for.
func (ob *exchangeObservation) observe(resp *http.Response) {
	if ob == nil {
		return
	}
	ob.observed = true
	ob.status = resp.StatusCode
	ob.body = &observedBody{ReadCloser: resp.Body, digest: sha256.New()}
	resp.Body = ob.body
}

// read notes how the bounded read of the reply ended, once it has ended: the
// bound was passed exactly when the bytes actually drawn outnumbered it. The
// count comes from the body wrapper, which sees every read the engine makes,
// and the bound is the one this invocation was given. An error that carries
// ErrResponseTooLarge is not evidence of the extra byte, so no error is
// consulted: a reply inside its bound can fail for its own reasons, and it must
// still be said to be inside its bound.
func (ob *exchangeObservation) read() {
	if ob == nil {
		return
	}
	ob.limitExceeded = ob.body != nil && ob.body.read > ob.limit
}

// receipt renders the accumulated note. It is called after the shared path has
// returned, so the response body has been closed and the close result is final.
func (ob *exchangeObservation) receipt(err error) ExchangeReceipt {
	r := ExchangeReceipt{
		InvocationID:           ob.id,
		Family:                 ob.family,
		ConfiguredModelSHA256:  ob.modelHash,
		EndpointIdentitySHA256: ob.endpointHash,
		RequestPrepared:        ob.requestPrepared,
		RequestBodyBytes:       ob.requestBytes,
		RequestBodySHA256:      ob.requestHash,
		ClientDoInvocations:    ob.doInvocations,
		HTTPStatus:             ob.status,
		ResponseObserved:       ob.observed,
		ResponseLimitExceeded:  ob.limitExceeded,
		ApplicationOutcome:     ob.outcome,
		Cancellation:           cancellationOf(err),
		ExternalEffect:         ob.effect,
		Representation:         RepresentationJSONRequestDecodedResponse,
		RedirectPolicy:         RedirectStopBeforeFollow,
		Completion:             ob.completion,
	}
	if body := ob.body; body != nil {
		r.ResponseReadBytes = body.read
		r.ResponseReadSHA256 = body.digest32()
		r.ResponseEOF = body.eof
		r.ResponseReadFailed = body.failed
		r.BodyCloseAttempted = body.closed
		r.BodyCloseFailed = body.closeErr != nil
	}
	return r
}

// cancellationOf classifies a returned error by its membership, so that the
// receipt names a severed communion without quoting it.
func cancellationOf(err error) Cancellation {
	switch {
	case errors.Is(err, context.Canceled):
		return CancellationCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return CancellationDeadline
	}
	return CancellationNone
}

// observedBody watches the reads an engine makes of one response body. It
// counts and hashes what the reads return — including bytes handed back beside
// an error, which are bytes this process really did draw — and records whether
// the underlying reader reported the end of the wire, whether a read failed,
// and whether the body was closed.
//
// It never reads on its own behalf: no drain, no second pass, no retained copy
// of the reply. Its only memory beyond the body it wraps is one running hash.
type observedBody struct {
	io.ReadCloser

	digest   hash.Hash
	read     int64
	eof      bool
	failed   bool
	closed   bool
	closeErr error
}

func (b *observedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.read += int64(n)
		b.digest.Write(p[:n]) // a running SHA256 cannot fail
	}
	switch {
	case errors.Is(err, io.EOF):
		b.eof = true
	case err != nil:
		b.failed = true
	}
	return n, err
}

func (b *observedBody) Close() error {
	b.closed = true
	b.closeErr = b.ReadCloser.Close()
	return b.closeErr
}

// digest32 renders the running digest as the fixed array a receipt holds. The
// digest is appended into that array's own storage, which is exactly a digest
// wide, so rendering a receipt costs no allocation of its own.
func (b *observedBody) digest32() [32]byte {
	var out [32]byte
	b.digest.Sum(out[:0])
	return out
}

// endpointIdentity hashes the origin of an endpoint: the lowercased scheme, the
// lowercased hostname and the explicit port, each prefixed by its four byte
// big-endian length so that no two field sequences can be read as one.
//
// Path, query, userinfo and fragment are not hashed at all. An endpoint that
// cannot be parsed, or that names neither a scheme nor a host, hashes nothing:
// it is no origin to identify, and a receipt has no field for malformed input.
func endpointIdentity(endpoint string) [32]byte {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return [32]byte{}
	}
	digest := sha256.New()
	writeLengthPrefixed(digest, strings.ToLower(u.Scheme))
	writeLengthPrefixed(digest, strings.ToLower(u.Hostname()))
	writeLengthPrefixed(digest, u.Port())
	var out [32]byte
	digest.Sum(out[:0])
	return out
}

// writeLengthPrefixed adds one field to a digest, prefixed by its length in
// big-endian order.
func writeLengthPrefixed(digest hash.Hash, field string) {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(field)))
	digest.Write(size[:])
	digest.Write([]byte(field))
}
