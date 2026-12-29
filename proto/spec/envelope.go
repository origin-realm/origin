package spec

import "encoding/json"

// This file declares version 1 of the submission envelope: the byte-stable
// wrapper a resident's submission channel carries between the outside and
// the ordered phase. The schema is declared now, before the channel lands,
// because the channel's callers — model pipelines among them — build
// prompts against bytes, and a schema that drifts after the fact is a
// broken prompt cache wearing a version number.
//
// Byte stability is the field order, and nothing else about the rendering:
// json.Marshal renders struct fields in declaration order, so the fields
// below are ordered deliberately and must not be reordered or renamed
// without a version bump. Keys are stable; the covenant's canonical
// encoder remains the authority for every value that crosses the boundary.
//
// A submission claims nothing on its own authority. The kernel adjudicates
// synchronously: the envelope arrives, the ordered phase validates it
// against the expected moment and the declared standing, and the answer is
// a ledger event — granted or denied. There is no persistent proposal
// object between the channel and the stone; the proposal's whole life is
// this envelope and the event that answers it.

// SubmissionEnvelope is the one wrapper a resident's submission travels in.
type SubmissionEnvelope struct {
	// Version pins the schema this envelope speaks. The only admitted
	// value is SubmissionEnvelopeV1.
	Version string `json:"version"`

	// RequestID is the caller-chosen idempotency key. A request already
	// adjudicated is answered with its recorded decision, never carved
	// twice. An identity is one or more characters and no longer than
	// MaxRequestIDBytes, and every character must be an ASCII letter
	// (A-Z, a-z), an ASCII digit (0-9), a hyphen, or an underscore.
	// Nothing else is admitted, and no position is reserved: a digit, a
	// hyphen, or an underscore may lead. "negative-lower-m1" is a lawful
	// identity; "negative.lower.m1" is refused for its dots. The
	// submission channel and admission both refuse an identity that
	// breaks this grammar. A PrayerID is a different name under its own
	// rules; spelling one into this field does not make it a lawful
	// request identity.
	RequestID string `json:"request_id"`

	// ExpectedMoment is the moment the submitter believes the world is
	// about to resolve — the generation baseline check. A submission
	// whose expected moment is not the world's next moment is refused,
	// because the world moved while the submitter was thinking.
	ExpectedMoment WorldMoment `json:"expected_moment"`

	// Prayer is the resident-will prayer the envelope carries, sealed and
	// canonical exactly as the ordered phase will receive it.
	Prayer json.RawMessage `json:"prayer"`
}

// SubmissionEnvelopeV1 is the only admitted envelope version.
const SubmissionEnvelopeV1 = "origin-submission/0.1.0"

// MaxRequestIDBytes is the door's length bound for a request identity,
// counted in bytes not runes. The submission channel and admission refuse
// any identity longer than this. The characters an identity may spell are
// stated on SubmissionEnvelope.RequestID; every admitted character is one
// byte, so a lawful identity is also at most this many characters.
const MaxRequestIDBytes = 256
