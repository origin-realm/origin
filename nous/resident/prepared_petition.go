package resident

import (
	"fmt"

	"github.com/origin-realm/origin/nous/oracle"
)

// PreparedPetition returns an owned copy of the provider-visible input that
// this attempt froze at PhasePrepared. It re-renders the petition with the
// same private renderer New used and compares the recomputed immutable input
// seal with the saved InputHash, so a record whose request, percept, or
// petition was substituted is refused instead of rendered.
//
// It takes the attempt's operation lock and touches nothing else: no
// checkpoint, no phase transition, no new authorization, no provider call,
// no runtime advance, no saved-hash rewrite. The returned bytes describe the
// input the attempt was prepared with; they are not a promise that the
// attempt is still executable. Propose and Restore remain the only deciders
// of whether an effect, including a provider entry, is still allowed.
//
// Refusals keep the families Propose uses: nil or non-prepared input is
// ErrInvalidRequest, a recorded uncertainty is an ErrUnknown refusal, and a
// seal mismatch is ErrConflict.
func (a *Attempt) PreparedPetition() (oracle.Petition, error) {
	if a == nil {
		return oracle.Petition{}, fmt.Errorf("%w: attempt is nil", ErrInvalidRequest)
	}
	a.seal.Lock()
	defer a.seal.Unlock()
	if a.uncertain != nil {
		return oracle.Petition{}, a.uncertain
	}
	if a.record.Phase != PhasePrepared {
		return oracle.Petition{}, fmt.Errorf("%w: phase %q holds no prepared input", ErrInvalidRequest, a.record.Phase)
	}
	petition, err := petitionFor(a.record)
	if err != nil {
		return oracle.Petition{}, err
	}
	digest, err := hashInput(a.record, petition)
	if err != nil {
		return oracle.Petition{}, fmt.Errorf("%w: seal prepared input: %v", ErrInvalidRequest, err)
	}
	if digest != a.record.InputHash {
		return oracle.Petition{}, fmt.Errorf("%w: immutable input hash differs", ErrConflict)
	}
	return ownPetition(petition), nil
}
