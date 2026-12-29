package oracle

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"slices"
)

// CompletionState is the judgment of an OpenAI reply as a complete answer.
type CompletionState uint8

const (
	// CompletionUnknown means the receipt cannot establish completion.
	CompletionUnknown CompletionState = iota
	// CompletionIncomplete means the provider reported a length cutoff.
	CompletionIncomplete
	// CompletionComplete means the provider stopped with a complete text choice.
	CompletionComplete
)

var (
	// ErrCompletionRefused matches the specific completion errors below. A
	// reply was observed but cannot be used; this does not say whether the
	// provider executed or charged for the request.
	ErrCompletionRefused = errors.New("oracle: reply completion refused")
	// ErrCompletionIncomplete reports a reply cut off by the provider's length limit.
	ErrCompletionIncomplete error = completionRefusal("incomplete reply")
	// ErrCompletionFiltered reports the provider's content filter stop.
	ErrCompletionFiltered error = completionRefusal("reply was filtered")
	// ErrCompletionProviderError reports a non-null error in an HTTP 200 reply.
	ErrCompletionProviderError error = completionRefusal("provider reported an error in the reply")
	// ErrCompletionUnknown reports a reply whose completion cannot be established.
	ErrCompletionUnknown error = completionRefusal("reply completion is unknown")
	// ErrAnswerNotOffered reports that the complete reply matches no offered ID.
	ErrAnswerNotOffered = errors.New("oracle: reply is not an offered answer")
)

type completionRefusal string

func (e completionRefusal) Error() string { return "oracle: " + string(e) }
func (e completionRefusal) Unwrap() error { return ErrCompletionRefused }

// JudgeCompletion checks a locally observed OpenAI-compatible exchange. It
// binds successful receipts to the exact content returned by
// CommuneWithReceipt; a refused length cutoff needs no returned text.
// ExchangeReceipt is a value, not a proof of provenance: a constructed or
// decoded receipt is judged as supplied. The caller checks the expected
// invocation ID and configured model, and screens content for secrets before
// retaining it. Completion does not make content safe to store.
func JudgeCompletion(r ExchangeReceipt, content string) CompletionState {
	c := r.Completion
	if r.Family != FamilyOpenAI ||
		r.Representation != RepresentationJSONRequestDecodedResponse ||
		r.RedirectPolicy != RedirectStopBeforeFollow || r.ExternalEffect != EffectUnknown ||
		!r.RequestPrepared || r.ClientDoInvocations != 1 ||
		r.RequestBodyBytes <= 0 || r.RequestBodySHA256 == ([32]byte{}) {
		return CompletionUnknown
	}
	if r.Cancellation != CancellationNone ||
		r.HTTPStatus != http.StatusOK || !r.ResponseObserved || !r.ResponseEOF ||
		r.ResponseReadBytes <= 0 || r.ResponseReadSHA256 == ([32]byte{}) ||
		r.ResponseReadFailed || r.ResponseLimitExceeded || !r.BodyCloseAttempted || r.BodyCloseFailed {
		return CompletionUnknown
	}
	if !c.Inspected || (c.EnvelopeError != FactAbsent && c.EnvelopeError != FactNull) {
		return CompletionUnknown
	}
	if r.ApplicationOutcome == OutcomeCompletionRefused && c.FinishPresent && c.Finish == FinishLength && !c.ResultReturned {
		return CompletionIncomplete
	}
	if r.ApplicationOutcome != OutcomeRevelationReturned || !c.Valid ||
		!c.ChoicesPresent || c.ChoiceCount != 1 || !c.ChoiceIndexPresent || c.ChoiceIndex != 0 ||
		!c.FinishPresent || !c.ContentPresent || !c.ResultReturned ||
		c.ContentSHA256 != sha256.Sum256([]byte(content)) || c.ResultContentSHA256 != c.ContentSHA256 {
		return CompletionUnknown
	}
	if c.Finish == FinishLength {
		return CompletionIncomplete
	}
	if c.Finish == FinishStop && c.textOnly() {
		return CompletionComplete
	}
	return CompletionUnknown
}

func (c CompletionObservation) textOnly() bool {
	return (c.ToolCalls == FactAbsent || c.ToolCalls == FactEmpty) && c.FunctionCall == FactAbsent &&
		(c.Refusal == FactAbsent || c.Refusal == FactEmpty || c.Refusal == FactNull)
}

// IsOfferedAnswer reports whether content equals a nonempty offered ID byte for byte.
func IsOfferedAnswer(content string, offeredIDs []string) bool {
	return content != "" && slices.Contains(offeredIDs, content)
}

// AcceptAnswer is for OpenAI-compatible receipts only. It returns unchanged
// content only when JudgeCompletion finds a complete reply and the content
// exactly matches a nonempty offered ID. Handle the communion error first.
// Check receipt provenance and use the menu of the same invocation: a
// different invocation's receipt and content can pass if both menus contain
// the same answer ID.
func AcceptAnswer(receipt ExchangeReceipt, content string, offeredIDs []string) (string, error) {
	switch JudgeCompletion(receipt, content) {
	case CompletionComplete:
		if IsOfferedAnswer(content, offeredIDs) {
			return content, nil
		}
		return "", ErrAnswerNotOffered
	case CompletionIncomplete:
		return "", ErrCompletionIncomplete
	default:
		return "", ErrCompletionUnknown
	}
}
