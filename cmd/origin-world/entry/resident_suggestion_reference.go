package entry

import (
	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/worldpack/oh"
)

// ResidentSuggestionReference is the work evidence that can accompany a
// native world action. It carries no task name, material text, or location.
type ResidentSuggestionReference struct {
	OfferRef    oh.Ref `json:"offerRef"`
	ReviewRef   oh.Ref `json:"reviewRef"`
	QuestionRef oh.Ref `json:"questionRef"`
	OriginalRef oh.Ref `json:"originalRef"`
	Submission  oh.Ref `json:"submission"`
	BodyRef     oh.Ref `json:"bodyRef"`
	WorkDigest  string `json:"workDigest"`
}

// Validate checks only the wire shape. It does not establish that the work
// evidence exists or was verified.
func (ref ResidentSuggestionReference) Validate() error {
	if bridge.Digest(ref.WorkDigest).Validate() != nil {
		return bad("The suggestion source must include the complete work-book prefix digest.")
	}
	for _, digest := range []oh.Ref{ref.OfferRef, ref.ReviewRef, ref.QuestionRef, ref.OriginalRef, ref.Submission, ref.BodyRef} {
		if displayRef(digest) == "" {
			return bad("The suggestion source must include the complete question seal, review, original question, original material, submission, and body fingerprints.")
		}
	}
	return nil
}

// Reference omits the task name. Use it only on a source returned by
// ReadResidentSuggestion after checking the current work volume.
func (s ResidentSuggestionSource) Reference() ResidentSuggestionReference {
	return ResidentSuggestionReference{OfferRef: s.offerRef, ReviewRef: s.ReviewRef, QuestionRef: s.QuestionRef,
		OriginalRef: s.OriginalRef, Submission: s.Submission, BodyRef: s.BodyRef, WorkDigest: s.WorkDigest}
}
