package supervision

import (
	"fmt"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
	"reflect"
)

const (
	MaximumPhases              = 64
	LegacyMaximumPhases        = 32
	DeltaJournalVersion uint32 = 2
	// PopulationJournalVersion opts a new static population into a delta
	// journal that stores each memory record beside its acknowledgement.
	PopulationJournalVersion uint32 = 3
	// ResidentJournalVersion is an explicit choice at creation. Each static
	// resident has its own MaximumMemoryRecords allowance (including corrections).
	// The full state and file still share the same byte limits.
	ResidentJournalVersion uint32 = 4
)

// Config is trusted static Host material, copied and pinned for the lifetime
// of an installation. Task and choice text must not be generated from retained
// experience. Dynamic cognition enters only through the eligibility gate.
type Config struct {
	RunID       spec.RunID       `json:"run_id"`
	GenesisSelf spec.SelfID      `json:"genesis_self"`
	AdmissionID string           `json:"admission_id"`
	Ark         spec.Ark         `json:"ark"`
	Residents   []ResidentConfig `json:"residents"`
	PhaseLimit  int              `json:"phase_limit"`
	// Zero retains the original v1 carrier and its configuration digest.
	// Changing this field never converts an existing installation.
	StoreFormat uint32 `json:"store_format,omitempty"`
	// Zero retains exactly the original pair profile: two configured
	// identities, the genesis self and the one Ark. An omitted field is not
	// emitted, so every existing configuration keeps its bytes and digest.
	PopulationVersion uint32 `json:"population_version,omitempty"`
}

type ResidentConfig struct {
	SelfID       spec.SelfID                  `json:"self_id"`
	Task         Task                         `json:"task"`
	Choices      []resident.Choice            `json:"choices"`
	Content      *resident.ContentInstruction `json:"content,omitempty"`
	ContentPhase string                       `json:"content_phase,omitempty"`
	Programs     *DeliveredPrograms           `json:"delivered_programs,omitempty"`
	Limits       SelectionLimits              `json:"limits"`
}

type HistoryMark struct {
	Count       int          `json:"count"`
	Digest      spec.Hash    `json:"digest"`
	LastEventID spec.EventID `json:"last_event_id,omitempty"`
}

// Boundary records a successful Begin or admission return separately from
// the admission decision. A decision alone cannot prove the whole operation.
type Boundary struct {
	Kind         string                  `json:"kind"`
	Before       HistoryMark             `json:"before"`
	After        *HistoryMark            `json:"after,omitempty"`
	ResultDigest spec.Hash               `json:"result_digest,omitempty"`
	Decision     *spec.AdmissionDecision `json:"decision,omitempty"`
}

func validateConfig(config Config) error {
	limit := LegacyMaximumPhases
	switch config.StoreFormat {
	case 0:
	case DeltaJournalVersion, PopulationJournalVersion, ResidentJournalVersion:
		if populationJournal(config.StoreFormat) && !staticPopulation(config.PopulationVersion) {
			return fmt.Errorf("%w: the population journal requires a static population", ErrInvalid)
		}
		limit = MaximumPhases
	default:
		return fmt.Errorf("%w: unsupported operational store format", ErrInvalid)
	}
	invalid := config.RunID == "" || config.GenesisSelf == "" || config.PhaseLimit < 1 || config.PhaseLimit > limit
	if config.PopulationVersion == DeclaredPopulationVersion {
		if invalid || config.AdmissionID != "" || !reflect.DeepEqual(config.Ark, spec.Ark{}) {
			return fmt.Errorf("%w: a declared-only population needs a run, genesis self and phase limit, with no admission or Ark", ErrInvalid)
		}
	} else {
		if invalid || config.AdmissionID == "" || config.Ark.SelfID == config.GenesisSelf {
			return fmt.Errorf("%w: this Host requires one genesis resident, one admission and a bounded phase limit", ErrInvalid)
		}
		if err := config.Ark.Sanctify(); err != nil {
			return err
		}
	}
	var err error
	switch config.PopulationVersion {
	case 0:
		err = validatePairRoster(config)
	case StaticPopulationVersion, DeclaredPopulationVersion:
		err = validateStaticPopulationRoster(config)
	default:
		return fmt.Errorf("%w: unsupported operational population version", ErrInvalid)
	}
	if err != nil {
		return err
	}
	for _, member := range config.Residents {
		if member.Limits.Projection == MemoryProjectionV2 && (config.PopulationVersion != DeclaredPopulationVersion || member.Content != nil) {
			return fmt.Errorf("%w: own verdicts require a declared choice seat", ErrInvalid)
		}
		if err := validateResidentContent(member, config.PhaseLimit); err != nil {
			return err
		}
		if menu := member.Programs; menu != nil {
			if config.PopulationVersion != DeclaredPopulationVersion || member.ContentPhase == menu.Phase {
				return fmt.Errorf("%w: delivered programs require a dedicated declared-only choice phase", ErrInvalid)
			}
			if err := menu.validate(config.PhaseLimit); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateResidentContent pins the optional content mode to a real phase that
// can be planned under this installation's finite phase limit. A malformed or
// out-of-range phase would otherwise match no planned phase and silently fall
// back to choices.
func validateResidentContent(member ResidentConfig, phaseLimit int) error {
	if member.Content == nil {
		if member.ContentPhase != "" {
			return fmt.Errorf("%w: content phase without content instruction", ErrInvalid)
		}
		return nil
	}
	if err := member.Content.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	ordinal, ok := contentPhaseOrdinal(member.ContentPhase)
	if !ok || ordinal < 1 || ordinal > phaseLimit {
		return fmt.Errorf("%w: content phase %q is outside 1..%d", ErrInvalid, member.ContentPhase, phaseLimit)
	}
	return nil
}

func contentPhaseOrdinal(identity string) (int, bool) {
	if len(identity) != len("phase-0000") || identity[:6] != "phase-" {
		return 0, false
	}
	ordinal := 0
	for index := 6; index < len(identity); index++ {
		digit := identity[index]
		if digit < '0' || digit > '9' {
			return 0, false
		}
		ordinal = ordinal*10 + int(digit-'0')
	}
	return ordinal, true
}

func contentPhaseConfigured(config Config, phaseID string) bool {
	for _, member := range config.Residents {
		if member.Content != nil && member.ContentPhase == phaseID {
			return true
		}
	}
	return false
}

// validatePairRoster retains the original operational restriction byte for
// byte: exactly two configured identities, each the genesis self or the one
// Ark, with the existing per-member work bounds.
func validatePairRoster(config Config) error {
	if len(config.Residents) != 2 {
		return fmt.Errorf("%w: this Host requires one genesis resident, one admission and a bounded phase limit", ErrInvalid)
	}
	seen := map[spec.SelfID]bool{}
	for _, member := range config.Residents {
		if seen[member.SelfID] || (member.SelfID != config.GenesisSelf && member.SelfID != config.Ark.SelfID) {
			return fmt.Errorf("%w: roster standing", ErrInvalid)
		}
		seen[member.SelfID] = true
		if err := validateResidentWork(member); err != nil {
			return err
		}
	}
	return nil
}

func validateResidentWork(member ResidentConfig) error {
	if err := validateMemoryProjection(member.Limits.Projection); err != nil {
		return err
	}
	if err := validateTask(member.Task); err != nil {
		return err
	}
	if len(member.Task.Material) > 8192 || len(member.Choices) < 1 || len(member.Choices) > 32 || member.Limits.Bytes < 2 || member.Limits.Bytes > 16384 || member.Limits.Records < 1 || member.Limits.Records > 32 {
		return fmt.Errorf("%w: work bounds", ErrInvalid)
	}
	return nil
}
