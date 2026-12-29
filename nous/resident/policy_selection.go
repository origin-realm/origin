package resident

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

// AnswerPolicy answers a selection from its sealed percept and final memory=
// suffix. The caller supplies its existing refusal for a malformed seal and
// interprets its own memory; no other world state is available here. D is the
// consumer's named wire type, kept for the JSON decoder's unwrapped errors.
func AnswerPolicy[D ~PolicyDocument, M any](petition *oracle.Petition, label, badSeal string, decide func(spec.Percept, M) (string, error)) (*oracle.Revelation, error) {
	if petition == nil || len(petition.Dialogue) != 2 {
		return nil, errors.New(badSeal)
	}
	var encoded D
	decoder := json.NewDecoder(strings.NewReader(petition.Dialogue[1].Content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&encoded); err != nil {
		return nil, err
	}
	document := PolicyDocument(encoded)
	const marker = "memory="
	at := strings.LastIndex(document.Instruction, marker)
	if at < 0 {
		return nil, errors.New(label + ": policy received no explicit memory")
	}
	var memory M
	if err := json.Unmarshal([]byte(document.Instruction[at+len(marker):]), &memory); err != nil {
		return nil, err
	}
	choice, err := decide(document.Percept, memory)
	if err != nil {
		return nil, err
	}
	for _, offered := range document.Choices {
		if offered.ID == choice {
			return &oracle.Revelation{Content: choice}, nil
		}
	}
	return nil, errors.New(label + ": policy chose an unoffered action")
}

// StreamPolicyReply carries a synchronous policy result as one buffered
// fragment. A refusal is reported on the stream, not as a setup failure.
// If err is nil, reply must be non-nil, as it is on success from AnswerPolicy.
func StreamPolicyReply(reply *oracle.Revelation, err error) (<-chan oracle.Fragment, error) {
	stream := make(chan oracle.Fragment, 1)
	if err != nil {
		stream <- oracle.Fragment{Err: err}
	} else {
		stream <- oracle.Fragment{Content: reply.Content, Done: true}
	}
	close(stream)
	return stream, nil
}
