package pack

import (
	"bytes"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/origin-realm/origin/proto/spec"
)

// LocalReplyGuide can be implemented by a seat's public question to describe
// its own reply object. It is pure syntax, without choosing an action.
type LocalReplyGuide interface {
	LocalReplyGuide() string
}

// NativeSingleChoiceReplyGuide describes the reply object accepted below.
const NativeSingleChoiceReplyGuide = "Reply with an object containing only choice. Choose one of the options shown in the current question."

// NativeSingleChoice builds a LocalChoice for a compiled seat that accepts one
// listed action. The author provides the next step, an offer that returns the
// public question and its private prepared-input hash together, and a function
// that projects the offered IDs from that question. The public question is
// returned unchanged.
//
// A reply must be exactly one JSON object of the form {"choice":"<offered ID>"}.
// Record returns a native JSON envelope of the form {"residentAnswer":{...}}.
// The value at LocalAnswerKey is a NativeChoiceAnswer with the step, prepared-
// input hash, and digest of the original reply bytes, including whitespace.
// An invalid reply returns invalidReply as-is; nil selects a default
// InvalidLocalReply.
//
// This is a recorder for single-choice seats, not an admission or replay rule.
// The caller's existing law must still verify the step and prepared-input hash.
func NativeSingleChoice[Question any](
	step int,
	offer func() (Question, spec.Hash, error),
	choiceIDs func(Question) []string,
	invalidReply error,
) (LocalChoice, error) {
	question, inputHash, err := offer()
	if err != nil {
		return LocalChoice{}, err
	}
	choices := slices.Clone(choiceIDs(question))
	if invalidReply == nil {
		invalidReply = InvalidLocalReply("reply must select exactly one action listed in the current question")
	}
	record := func(reply, frame []byte) ([]byte, error) {
		choice, ok := singleChoice(reply)
		if !ok || !slices.Contains(choices, choice) {
			return nil, invalidReply
		}
		return NativeChoiceAnswer{
			Step: step, Choice: choice, InputHash: inputHash, ReplyDigest: spec.DigestOf(frame),
		}.Encode()
	}
	return LocalChoice{
		Question: question,
		Record: func(reply []byte) ([]byte, error) {
			return record(reply, reply)
		},
		RecordBound: record,
	}, nil
}

func singleChoice(reply []byte) (string, bool) {
	if !utf8.Valid(reply) || !json.Valid(reply) {
		return "", false
	}
	decoder := json.NewDecoder(bytes.NewReader(reply))
	if open, err := decoder.Token(); err != nil || open != json.Delim('{') {
		return "", false
	}
	key, err := decoder.Token()
	var choice *string
	if err != nil || key != "choice" || decoder.Decode(&choice) != nil || choice == nil || decoder.More() {
		return "", false
	}
	return *choice, true
}

// NativeChoiceAnswer is the value inside the native envelope at LocalAnswerKey,
// not the envelope itself. A law checks its own decoded answer against the
// prepared step before applying it.
type NativeChoiceAnswer struct {
	Step        int       `json:"step"`
	Choice      string    `json:"choice"`
	InputHash   spec.Hash `json:"input_hash"`
	ReplyDigest spec.Hash `json:"reply_digest"`
}

// Encode wraps the answer at LocalAnswerKey in a canonical native JSON object.
// The result is a native envelope, not an ordinary control.
func (answer NativeChoiceAnswer) Encode() ([]byte, error) {
	return json.Marshal(map[string]NativeChoiceAnswer{LocalAnswerKey: answer})
}
