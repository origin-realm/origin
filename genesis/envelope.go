// The envelope is the cage the world builds around each tier of mind.
// An oracle may be capable of anything, but a soul that inhabits a low tier
// may not reach beyond it: token limits bound its words, temperature limits
// bound its fire, and forbidden verbs are refused before any canon speaks.
// This is the legacy Sovereign line: LoadEnvelope reads a world root and
// Sovereign.BindEnvelope binds it. It is not on the Realm path.
package genesis

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin"
)

// TierEnvelope is the hard envelope of one embodiment tier.
type TierEnvelope struct {
	MaxOutput int
	TempLo    float64
	TempHi    float64
}

// Envelope holds every tier's limits, and judges wills against them.
type Envelope struct {
	byTier    map[string]TierEnvelope
	forbidden map[string]map[string]bool
	// What each tier may attempt, its inheritance already resolved. A blacklist
	// can never be complete; only a roll of the permitted can bound a soul.
	permitted map[string]map[string]bool
	// Which tiers each tier draws its inheritance from, before resolution.
	inherits map[string][]string
}

// LoadEnvelope reads the constraint envelope of a world package —
// the token and temperature limits from the contract, the forbidden verbs
// from each tier's declaration.
func LoadEnvelope(worldRoot string) (*Envelope, error) {
	envelope := &Envelope{
		byTier:    make(map[string]TierEnvelope),
		forbidden: make(map[string]map[string]bool),
		permitted: make(map[string]map[string]bool),
		inherits:  make(map[string][]string),
	}

	contractPath := filepath.Join(worldRoot, "embodiment", "contracts", "constraint-envelope.json")
	if err := envelope.readContract(contractPath); err != nil {
		return nil, err
	}

	tiersDir := filepath.Join(worldRoot, "embodiment", "tiers")
	if err := envelope.readTiers(tiersDir); err != nil {
		return nil, err
	}

	envelope.resolveInheritance()

	return envelope, nil
}

// readContract draws the token and temperature limits from the envelope contract.
func (e *Envelope) readContract(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("the constraint envelope at %s cannot be read", path)).Wrap(err)
	}

	var file struct {
		Envelopes map[string]struct {
			MaxInputTokens   int       `json:"max_input_tokens"`
			MaxOutputTokens  int       `json:"max_output_tokens"`
			TemperatureRange []float64 `json:"temperature_range"`
		} `json:"envelopes"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return origin.NewLament(origin.LamentInvalid,
			"the constraint envelope is defaced beyond reading").Wrap(err)
	}

	for tier, spec := range file.Envelopes {
		e.byTier[tier] = TierEnvelope{
			MaxOutput: spec.MaxOutputTokens,
			TempLo:    atOr(spec.TemperatureRange, 0, 0),
			TempHi:    atOr(spec.TemperatureRange, 1, 1),
		}
	}
	return nil
}

// readTiers gathers, from each tier's declaration, what it may attempt, what it
// is forbidden, and whose reach it inherits.
func (e *Envelope) readTiers(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("the tiers at %s cannot be read", dir)).Wrap(err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		tier := tierIDFromName(entry.Name())
		if tier == "" {
			continue
		}

		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return origin.NewLament(origin.LamentNotFound,
				fmt.Sprintf("the tier %s cannot be read", entry.Name())).Wrap(err)
		}

		var file struct {
			Actions struct {
				Available []struct {
					Verb string `json:"verb"`
				} `json:"available"`
				Forbidden []string `json:"forbidden"`
				// A tier may declare whose reach it inherits, that the verbs of
				// a lesser tier remain within its grasp.
				InheritsFrom []string `json:"inherits_from"`
			} `json:"actions"`
			// Some declarations name their inheritance beside the actions rather
			// than within them. Both hands are read.
			InheritsFrom []string `json:"inherits_from"`
		}
		if err := json.Unmarshal(data, &file); err != nil {
			return origin.NewLament(origin.LamentInvalid,
				fmt.Sprintf("the tier %s is defaced beyond reading", entry.Name())).Wrap(err)
		}

		if len(file.Actions.Forbidden) > 0 {
			banned := make(map[string]bool, len(file.Actions.Forbidden))
			for _, verb := range file.Actions.Forbidden {
				banned[verb] = true
			}
			e.forbidden[tier] = banned
		}

		// A tier that declares no roll of the permitted binds no soul by it.
		// Fail-open is the law here: an undeclared world must not be a cage.
		if len(file.Actions.Available) > 0 {
			allowed := make(map[string]bool, len(file.Actions.Available))
			for _, action := range file.Actions.Available {
				if action.Verb == "" {
					continue
				}
				// An inheritance placeholder is a promise, not a verb.
				if strings.HasPrefix(action.Verb, "all_") && strings.HasSuffix(action.Verb, "_actions") {
					if borrowed := tierFromPlaceholder(action.Verb); borrowed != "" {
						e.inherits[tier] = append(e.inherits[tier], borrowed)
					}
					continue
				}
				allowed[action.Verb] = true
			}
			e.permitted[tier] = allowed
		}

		e.inherits[tier] = append(e.inherits[tier], file.Actions.InheritsFrom...)
		e.inherits[tier] = append(e.inherits[tier], file.InheritsFrom...)
	}
	return nil
}

// resolveInheritance folds every inherited reach into the inheritor's own roll,
// following the chain as far as it leads. A tier that names itself, however
// circuitously, is followed only once — a lineage may not be its own ancestor.
func (e *Envelope) resolveInheritance() {
	for tier := range e.permitted {
		beheld := map[string]bool{tier: true}
		horizon := append([]string(nil), e.inherits[tier]...)

		for len(horizon) > 0 {
			forebear := horizon[0]
			horizon = horizon[1:]
			if beheld[forebear] {
				continue
			}
			beheld[forebear] = true

			for verb := range e.permitted[forebear] {
				e.permitted[tier][verb] = true
			}
			horizon = append(horizon, e.inherits[forebear]...)
		}
	}
}

// tierFromPlaceholder draws the inherited tier out of a placeholder's name:
// "all_tier_7_actions" points to "tier-7".
func tierFromPlaceholder(verb string) string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(verb, "all_"), "_actions")
	parts := strings.Split(trimmed, "_")
	if len(parts) != 2 || parts[0] != "tier" {
		return ""
	}
	return "tier-" + parts[1]
}

// Enforce judges a will against its petitioner's tier envelope, before any
// canon speaks. A verb the tier forbids is refused; so is a verb it was never
// granted, for a soul may attempt only what its nature affords.
//
// The legacy envelope does not yet check two additional conditions:
// whether every target lies within the petitioner's senses, and whether the
// act's cost can be paid. They await a world that declares reach and price in
// terms the kernel can weigh. They are named rather than stubbed, because a
// check that always passes is a lie told in the shape of a safeguard.
func (e *Envelope) Enforce(being *origin.Being, verb string) error {
	if being == nil {
		return nil
	}
	comp, present := being.Components["tier"]
	if !present {
		return nil // no tier declared; no envelope binds
	}
	declaration, speaks := comp.Value.(string)
	if !speaks {
		return nil
	}
	tier := e.tierNamed(declaration)

	// A name the envelope never learned names no nature at all. It is refused
	// rather than weighed against a roll it cannot meet: a tier key written
	// wrong would otherwise pass every check the roll holds, and a soul would
	// claim a nature the world never declared.
	if !e.registered(tier) {
		return origin.NewLament(origin.LamentForbidden,
			fmt.Sprintf("the tier %q names no tier this world declared — no soul may claim a nature that is not in the roll", tier))
	}

	// An explicit prohibition speaks first, that its lament may be the clearer.
	if banned, declared := e.forbidden[tier]; declared && banned[verb] {
		return origin.NewLament(origin.LamentForbidden,
			fmt.Sprintf("the %s tier forbids the verb %q — this soul may not reach so far", tier, verb))
	}

	// A tier that declared no roll of the permitted binds no soul by it.
	allowed, declared := e.permitted[tier]
	if !declared || len(allowed) == 0 {
		return nil
	}
	if !allowed[verb] {
		return origin.NewLament(origin.LamentForbidden,
			fmt.Sprintf("the verb %q lies beyond the nature of the %s tier — "+
				"it was never among the things such a soul may attempt", verb, tier))
	}

	return nil
}

// Permits tells whether a tier may attempt a verb, its inheritance resolved.
// A tier that declares no roll of the permitted permits everything.
func (e *Envelope) Permits(tier, verb string) bool {
	named := e.tierNamed(tier)
	if banned, declared := e.forbidden[named]; declared && banned[verb] {
		return false
	}
	allowed, declared := e.permitted[named]
	if !declared || len(allowed) == 0 {
		return true
	}
	return allowed[verb]
}

// ForTier reveals the envelope of one tier, if any was declared.
func (e *Envelope) ForTier(tier string) (TierEnvelope, bool) {
	envelope, ok := e.byTier[e.tierNamed(tier)]
	return envelope, ok
}

// tierNamed reduces a tier's spoken name to the name the envelope knows it by.
// A world may call a tier by its full description — "tier-1-prokaryote" — where
// the roll was gathered under "tier-1"; both name one nature, and one nature
// binds one way. A name the envelope never learned is returned unchanged, that
// it may meet the roll and be found wanting rather than pass unweighed.
func (e *Envelope) tierNamed(declaration string) string {
	if _, known := e.byTier[declaration]; known {
		return declaration
	}
	if short := tierIDFromName(declaration); short != "" {
		if _, known := e.byTier[short]; known {
			return short
		}
	}
	return declaration
}

// registered answers whether the envelope knows a tier under any of its
// rolls — limits, prohibitions, permissions, or lineage. A tier known to
// none of them is no tier of this world.
func (e *Envelope) registered(tier string) bool {
	if _, known := e.byTier[tier]; known {
		return true
	}
	if _, known := e.forbidden[tier]; known {
		return true
	}
	if _, known := e.permitted[tier]; known {
		return true
	}
	_, known := e.inherits[tier]
	return known
}

// tierIDFromName draws the tier's id from its file's name:
// "tier-8-civilized.json" names the tier "tier-8".
func tierIDFromName(filename string) string {
	stem := strings.TrimSuffix(filename, filepath.Ext(filename))
	parts := strings.SplitN(stem, "-", 3)
	if len(parts) < 2 || parts[0] != "tier" {
		return ""
	}
	return parts[0] + "-" + parts[1]
}

// atOr reaches for one member of a range, or settles for the fallback.
func atOr(values []float64, index int, fallback float64) float64 {
	if index < len(values) {
		return values[index]
	}
	return fallback
}
