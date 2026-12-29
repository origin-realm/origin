package genesis

import (
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/proto/spec"
)

// SealAuthoredScripture renders an original author declaration. It attributes
// the initial entity facts to the declared checkpoint reference and moment,
// seals that checkpoint, then seals the declaration and renders its JSON.
// It does not admit the declaration or verify runtime, descendant, or replayed state.
func SealAuthoredScripture(realm spec.Realm) ([]byte, error) {
	facts, err := initialFactsOfRealm(realm)
	if err != nil {
		// Summoning annotates canonical-value errors with the fact path; keep
		// the canonical error itself at the existing authoring boundary.
		if cause := errors.Unwrap(err); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	checkpoint := realm.Genesis.Checkpoint
	rendered := make(map[string]any, len(facts))
	for path, value := range facts {
		rendered[path] = checkpointEntry(Fact{
			Value: value, Writer: spec.EventID(checkpoint.Ref), Moment: checkpoint.At,
		})
	}
	checkpoint.StateHash, err = spec.CanonicalDigest(rendered)
	if err != nil {
		return nil, err
	}
	realm.Genesis.Checkpoint = checkpoint
	realm.Identity.ContentHash, err = spec.ComputeContentHash(realm)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(realm, "", "  ")
}
