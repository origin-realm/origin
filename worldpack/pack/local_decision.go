package pack

import "errors"

// ErrNoLocalDecision tells the host that there is no pending choice at this cut.
var ErrNoLocalDecision = errors.New("no action is awaiting a choice at this point in the history")

// InvalidLocalReply reports a reply outside the seat's documented format.
type InvalidLocalReply string

func (reply InvalidLocalReply) Error() string { return string(reply) }

// LocalDecisionSeat belongs to a trusted compiled program, not to World or a
// package declaration. It supplies projections of the law selected with it;
// only the host verifies the book, accepts a reply and commits a step.
type LocalDecisionSeat struct {
	Question func(step int, previous []byte) (LocalChoice, error)
	// Prior receives the verified native input at this exact step, never the
	// current display state. It returns a public description of an explicit
	// choice, or an empty string when this input does not confirm one.
	Prior func(step int, input []byte) string
	// ReplyEvidence projects a trusted explicit decision (not an autonomous
	// state). The host compares these fields; it never prints them in the
	// optional resident receipt.
	ReplyEvidence func(step int, input []byte) LocalReplyEvidence
	// Binding versions the public question/answer protocol. Empty disables
	// delayed local replies for this seat.
	Binding string
	// NativeRecord asks the host to admit an empty ordinary control, then
	// commit the seat's encoded input at the verified root. Otherwise Record
	// supplies an ordinary input subject to the normal control admission.
	NativeRecord bool
	// Handoff is an optional capability of the ordinary local wired seat.
	// Delayed answers, continuous seats and ordinary replay do not use it.
	Handoff *LocalDecisionHandoff
}

// LocalDecisionHandoff describes a native opt-in to a few facts already in
// the predecessor's ordinary public question. The host owns the cut and book
// binding, verifies the native event and sends only explicitly opted-in facts.
type LocalDecisionHandoff struct {
	Kind string
	// Facts receives the public question, never the private world state.
	// Zero means the question has no preceding facts that can be left.
	Facts func(question any) (actionStep int, values map[string]string)
	// Permit names only the fields explicitly left in a verified native input.
	Permit func(step int, input []byte) (binding string, fields []string)
	// Record decorates an already validated native choice. The reply is
	// the actual user line; binding names the exact host cut and book.
	Record func(native, reply []byte, binding string, fields []string) ([]byte, error)
}

// LocalReplyEvidence describes the same action in the native input and, only
// for seats whose old law actually records it, the original reply digest.
type LocalReplyEvidence struct {
	Action      string
	ReplyDigest string
}
