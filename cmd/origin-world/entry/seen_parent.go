package entry

import "encoding/json"

// seenParentWitness binds an ordinary fork to the head of a previous read,
// not to the child's target step.
type seenParentWitness struct {
	Through int    `json:"through"`
	Digest  string `json:"digest"`
}

func parseSeenParent(data []byte) (*seenParentWitness, error) {
	var fields map[string]json.RawMessage
	if object(data) != nil || json.Unmarshal(data, &fields) != nil || len(fields) != 2 ||
		fields["through"] == nil || string(fields["through"]) == "null" || fields["digest"] == nil {
		return nil, bad("seen_parent must contain only through and digest, and cannot be empty")
	}
	var seen seenParentWitness
	if strict(data, &seen) != nil || seen.Through < 0 || !nativeRootPattern.MatchString(seen.Digest) {
		return nil, bad("seen_parent must provide a nonnegative integer through and the complete parent-history root")
	}
	return &seen, nil
}

var forkParentChanged = problem{
	"fork-parent-changed",
	"The parent history no longer ends at the step seen then; no fork was created.",
	"Re-read the parent history, then decide whether to fork from that point.",
}
