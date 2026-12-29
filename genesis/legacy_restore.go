package genesis

import (
	"fmt"

	"github.com/origin-realm/origin"
)

// EnthroneFromLegacyState places detached, previously reconstructed beings at
// the supplied legacy world moment. It writes no genesis decrees and does not
// restore the host, its scheduled wills or its rules. The caller must audit
// the old history and bind the laws used for any new act. It is not a Realm
// admission or resume operation.
func EnthroneFromLegacyState(moment origin.Moment, beings []*origin.Being, ledger Inscriber) (*Sovereign, error) {
	s := Enthrone(ledger)
	s.moment = moment
	for _, being := range beings {
		if being == nil || being.Sigil == "" || being.Dissolved != nil || being.Manifested > moment {
			return nil, fmt.Errorf("genesis: invalid living being in legacy state")
		}
		if _, exists := s.firmament.beings[being.Sigil]; exists {
			return nil, fmt.Errorf("genesis: duplicate being in legacy state")
		}
		s.firmament.manifestAs(being.Manifested, being.Sigil, being.Archetype, ownedComponents(being.Components))
	}
	return s, nil
}
