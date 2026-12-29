package supervision

import (
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// StaticPopulationVersion selects the fixed same-world population profile:
// two to MaximumPopulationResidents residents served by one declaration, one
// Host, one runtime, one world journal and one operational journal. Every
// configured genesis member is a real declared genesis standing and the one
// remaining member is the existing single Ark admission. Zero selects exactly
// the original pair profile, whose bytes and digest are unchanged.
const StaticPopulationVersion uint32 = 1

// DeclaredPopulationVersion selects all and only the existing residents of
// a no-entry world. They receive their own genesis deliveries. No admission
// is attempted, and the fixed roster cannot take pair-oriented work grants.
const DeclaredPopulationVersion uint32 = 2

// MaximumPopulationResidents bounds both static rosters. It is a bounded
// implementation limit, not a capacity claim: the existing finite provider,
// pending, service-entry, memory, store and journal budgets still apply to
// every member, and an exhausted bound is reported rather than dropped.
const MaximumPopulationResidents = 32

func staticPopulation(version uint32) bool {
	return version == StaticPopulationVersion || version == DeclaredPopulationVersion
}

// Both static profiles pin a unique, bounded roster. Only profile one
// includes an admission. Declaration checks precede custody and effects.
func validateStaticPopulationRoster(config Config) error {
	if !deltaFormat(config.StoreFormat) {
		return fmt.Errorf("%w: the static population profile requires the delta journal store", ErrInvalid)
	}
	if len(config.Residents) < 2 || len(config.Residents) > MaximumPopulationResidents {
		return fmt.Errorf("%w: the static population profile admits 2 to %d residents", ErrInvalid, MaximumPopulationResidents)
	}
	seen := map[spec.SelfID]bool{}
	genesis, ark := 0, 0
	for _, member := range config.Residents {
		if member.SelfID == "" || seen[member.SelfID] {
			return fmt.Errorf("%w: roster standing", ErrInvalid)
		}
		seen[member.SelfID] = true
		switch member.SelfID {
		case config.GenesisSelf:
			genesis++
		case config.Ark.SelfID:
			ark++
		}
		if err := validateResidentWork(member); err != nil {
			return err
		}
	}
	if config.PopulationVersion == DeclaredPopulationVersion {
		if genesis != 1 || ark != 0 {
			return fmt.Errorf("%w: declared-only roster must contain its designated genesis self and no guest", ErrInvalid)
		}
	} else if genesis != 1 || ark != 1 {
		return fmt.Errorf("%w: the static population profile requires one genesis self and one Ark in its roster", ErrInvalid)
	}
	return nil
}

// validatePopulationDeclaration pins the configured roster to the actual
// declaration before ownership, journals, bootstrap, memory or provider
// access. Only profile one includes an Ark in addition to the declared
// standings. An omitted, additional, duplicate, undeclared or ambiguous identity
// refuses, and no body, incarnation or epoch is ever inferred from a
// configured name. The Realm's own canonical validation remains responsible
// for the declared bindings themselves.
func validatePopulationDeclaration(config Config, declaration spec.Realm) error {
	if config.PopulationVersion == DeclaredPopulationVersion {
		if !declaration.Boundary.DeclaresNoEntry() {
			return fmt.Errorf("%w: declared-only population requires a no-entry world", ErrInvalid)
		}
	} else if declaration.Boundary.DeclaresNoEntry() {
		return fmt.Errorf("%w: a no-entry world cannot admit an Ark", ErrInvalid)
	}
	if config.PopulationVersion == 0 {
		return nil
	}
	configured := map[spec.SelfID]bool{}
	for _, member := range config.Residents {
		if member.Limits.Projection == MemoryProjectionV2 && !declaration.Observation.MemoryPolicy.Remembers() {
			return fmt.Errorf("%w: own decisions require a remembering world", ErrMemoryPolicy)
		}
		if configured[member.SelfID] {
			return fmt.Errorf("%w: configured identity %q repeats", ErrInvalid, member.SelfID)
		}
		configured[member.SelfID] = true
	}
	declared := map[spec.SelfID]spec.DeclaredResident{}
	for _, resident := range declaration.Genesis.Residents {
		if _, duplicate := declared[resident.SelfID]; duplicate {
			return fmt.Errorf("%w: declared genesis standing %q is ambiguous", ErrInvalid, resident.SelfID)
		}
		declared[resident.SelfID] = resident
	}
	for _, member := range config.Residents {
		if member.SelfID == config.Ark.SelfID {
			if _, stands := declared[member.SelfID]; stands {
				return fmt.Errorf("%w: the Ark identity is also declared genesis standing", ErrInvalid)
			}
			continue
		}
		resident, stands := declared[member.SelfID]
		if !stands {
			return fmt.Errorf("%w: configured resident %q is not declared genesis standing", ErrInvalid, member.SelfID)
		}
		if resident.IncarnationID == "" || resident.MindEpochID == "" || resident.EntityID == "" || resident.ProfileID == "" {
			return fmt.Errorf("%w: declared genesis standing %q is incomplete", ErrInvalid, member.SelfID)
		}
	}
	for _, resident := range declaration.Genesis.Residents {
		if !configured[resident.SelfID] {
			return fmt.Errorf("%w: declared genesis standing %q is omitted from the roster", ErrInvalid, resident.SelfID)
		}
	}
	if len(declared) > 1 && declaration.Observation.GenesisDelivery != spec.GenesisDeliveryAllDeclared {
		return fmt.Errorf("%w: multiple declared genesis residents require all-declared initial delivery", ErrInvalid)
	}
	return nil
}

// populationMember reports whether one configured identity belongs to the
// pinned static roster. Its incarnation and epoch come from the
// declaration alone; membership never manufactures standing.
func (host *Host) populationMember(self spec.SelfID) bool {
	version := host.state.Config.PopulationVersion
	if !staticPopulation(version) {
		return false
	}
	for _, member := range host.state.Config.Residents {
		if member.SelfID == self {
			return true
		}
	}
	return false
}
