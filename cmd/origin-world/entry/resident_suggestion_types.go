package entry

import (
	"encoding/json"

	"github.com/origin-realm/origin/worldpack/oh"
)

// LocalSuggestion names one action at one verified head of a world history.
// It is a proposal, never evidence of adoption or authority to write.
type LocalSuggestion struct {
	World   string `json:"world"`
	History string `json:"history"`
	At      int    `json:"at"`
	Digest  string `json:"digest"`
	Law     string `json:"law"`
	Action  string `json:"action"`
}

// ResidentSuggestionQuestion carries the host-only binding and the public offer.
// View and Actions are the same limited choice offered to a local model.
type ResidentSuggestionQuestion struct {
	World   string          `json:"world"`
	History string          `json:"history"`
	At      int             `json:"at"`
	Digest  string          `json:"digest"`
	Law     string          `json:"law"`
	View    json.RawMessage `json:"view"`
	Actions []string        `json:"actions"`
}

// ResidentSuggestionSource identifies the ledger facts checked during
// resolution. It is not a credential and never enters the world action.
type ResidentSuggestionSource struct {
	Question    string `json:"question"`
	QuestionRef oh.Ref `json:"questionRef"`
	OriginalRef oh.Ref `json:"originalRef"`
	Submission  oh.Ref `json:"submission"`
	BodyRef     oh.Ref `json:"bodyRef"`
	ReviewRef   oh.Ref `json:"reviewRef"`
	WorkDigest  string `json:"workDigest"`

	offerRef oh.Ref
}
