package kernel

import (
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// kernelReferee attests a deed's read and write addresses. The realm's
// catalog speaks first. A live kernel also asks the store, so a body an
// admission created can be reached. Restoration does not ask this
// referee; verification replay is what rebuilds the store and judges
// whether a journal is this aion.
type kernelReferee struct {
	realm       *genesis.SummonedRealm
	state       *genesis.State
	prospective *genesis.ProspectiveAdmission
}

// raiseReferee binds a journal for later inscriptions under the realm's
// catalog. It does not accumulate admitted bodies. A raise is storage;
// ResumeRuntime is the authority that the journal belongs to this aion.
func raiseReferee(realm *genesis.SummonedRealm) kernelReferee {
	return kernelReferee{realm: realm}
}

func (r kernelReferee) ContentHash() spec.Hash { return r.realm.ContentHash() }

func (r kernelReferee) AttestAddresses(read, wrote []string) error {
	for _, path := range append(append([]string{}, read...), wrote...) {
		if r.realm.AttestsPath(path) {
			continue
		}
		if r.state != nil && r.state.DeclaresConsidering(path, r.prospective) {
			continue
		}
		return fmt.Errorf("genesis: the aion does not attest this root: the aion declares no field at %s", path)
	}
	return nil
}
