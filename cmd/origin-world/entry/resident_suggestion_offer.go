package entry

import (
	"encoding/json"
	"slices"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/worldpack/oh"
)

// ResidentOffer is the original filed in the work volume. The resident
// needs the public view and choices, not the host's history identifiers.
type ResidentOffer struct {
	Version  string          `json:"version,omitempty"`
	View     json.RawMessage `json:"view"`
	Actions  []string        `json:"actions"`
	OfferRef oh.Ref          `json:"offerRef"`
}

const residentOfferDataVersion = "resident-offer/v2"

// NewResidentOffer projects a verified host question into its resident
// original. The versioned reference covers all seven fields, including the
// exact JSON numbers in the view and the order of the offered actions.
func NewResidentOffer(q ResidentSuggestionQuestion) (ResidentOffer, error) {
	return NewResidentOfferForData(q, false)
}

// NewResidentOfferForData selects the reviewed data protocol, not a task ABI.
func NewResidentOfferForData(q ResidentSuggestionQuestion, data bool) (ResidentOffer, error) {
	if !valid(q.World) || !valid(q.History) || q.At < 0 || bridge.Digest(q.Digest).Validate() != nil ||
		!valid(q.Law) || object(q.View) != nil || len(q.Actions) == 0 {
		return ResidentOffer{}, bad("Create a resident's original question from a verified ledger head that has available actions.")
	}
	wire, err := json.Marshal(q)
	if err != nil {
		return ResidentOffer{}, err
	}
	domain, version := "origin-world/resident-offer/v1\x00", ""
	if data {
		domain, version = "origin-world/resident-offer/v2\x00", residentOfferDataVersion
	}
	return ResidentOffer{Version: version, View: slices.Clone(q.View), Actions: slices.Clone(q.Actions),
		OfferRef: oh.BytesDigest(append([]byte(domain), wire...))}, nil
}
