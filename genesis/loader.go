// The loader in this file is the legacy manifest line, not the Realm path.
//
// This file is the awakening — the ritual by which a world stirs from dormancy.
// A world at rest is merely a directory of JSON declarations: inert, silent,
// waiting. The loader reads the manifest (the world's true name and shape),
// follows the paths it declares (each pointing to one organ of reality), and
// assembles them into a living WorldPackage that the Sovereign may rule.
//
// The sequence is always the same:
//
//	read the manifest  — learn who this world is
//	follow the paths   — gather its laws, scales, constants, terrain
//	assemble the whole — return a world ready to breathe
//
// LoadWorldPackage is the legacy entry point. Use SummonRealm for Realm worlds.
package genesis

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin"
)

// ─── The World Package ───────────────────────────────────────────────────────

// WorldPackage is the fully loaded, in-memory representation of a world.
// It contains everything the Sovereign needs to operate.
//
// This is the legacy world-package format. Do not add new consumers or
// fields here. Any change to the format requires compatibility review.
type WorldPackage struct {
	Manifest   Manifest
	Constants  ConstantsSet
	Laws       LawRegistry
	Scales     ScaleRegistry
	Drivers    []DriverDecl
	Epochs     []EpochDecl
	Components ComponentRegistry
	Embodiment EmbodimentSpec
	Terrain    *TerrainSpec
	Events     *EventSpec
}

// VerbsRequired returns all verbs that laws declare governance over.
// Canons must cover these verbs for the world to be fully operational.
//
// It answers nil by design: the legacy format keeps no loaded verb
// registry, and nothing has ever called for one. It shares the family's
// rule — no new consumers, and any change moves through a proposal.
func (pkg *WorldPackage) VerbsRequired() []string {
	return nil
}

// ─── Manifest ────────────────────────────────────────────────────────────────
// The manifest is the world's birth certificate: its name, its address in the
// cosmos, and the paths to every organ that gives it life.

type Manifest struct {
	Schema          string                 `json:"$schema"`
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	Version         string                 `json:"version"`
	ProtocolVersion string                 `json:"protocol_version"`
	Address         map[string]interface{} `json:"address,omitempty"`
	Description     string                 `json:"description,omitempty"`
	TimeRange       map[string]interface{} `json:"time_range,omitempty"`
	EntryPoints     EntryPoints            `json:"entry_points"`
	Materialization MaterializationSpec    `json:"materialization"`
	Determinism     DeterminismSpec        `json:"determinism"`
}

type EntryPoints struct {
	Constants  string `json:"constants"`
	Laws       string `json:"laws"`
	Scales     string `json:"scales"`
	Drivers    string `json:"drivers,omitempty"`
	Epochs     string `json:"epochs,omitempty"`
	Components string `json:"components"`
	Embodiment string `json:"embodiment"`
	Terrain    string `json:"terrain,omitempty"`
	Events     string `json:"events,omitempty"`
}

type MaterializationSpec struct {
	Strategy         string `json:"strategy"`
	DefaultPrecision string `json:"default_precision"`
	MinPrecision     string `json:"min_precision,omitempty"`
	MaxPrecision     string `json:"max_precision,omitempty"`
}

type DeterminismSpec struct {
	Guarantee             string   `json:"guarantee"`
	RNGSource             string   `json:"rng_source,omitempty"`
	NonDeterminismSources []string `json:"non_determinism_sources,omitempty"`
}

// ─── Constants ───────────────────────────────────────────────────────────────
// The fundamental numbers that shape reality — gravitational constants,
// speed limits, thresholds below which nothing can exist.

type ConstantsSet struct {
	Fundamental map[string]ConstantDecl `json:"constants"`
	Thresholds  json.RawMessage         // kept raw for flexible access
}

type ConstantDecl struct {
	Name             string  `json:"name"`
	Value            float64 `json:"value"`
	Unit             string  `json:"unit"`
	Role             string  `json:"role"`
	ProtocolFunction string  `json:"protocol_function"`
}

// ─── Laws ────────────────────────────────────────────────────────────────────
// Laws are inviolable. They constrain what may happen and forbid what must not.
// The registry indexes them; each law's detail lives in its own file.

type LawRegistry struct {
	Laws []LawEntry `json:"laws"`
}

type LawEntry struct {
	ID           string   `json:"id"`
	File         string   `json:"file"`
	Priority     int      `json:"priority"`
	AppliesAt    []string `json:"applies_at"`
	Dependencies []string `json:"dependencies"`
	Inviolable   bool     `json:"inviolable"`
	Summary      string   `json:"summary"`
}

// LawDetail is a fully loaded law declaration.
type LawDetail struct {
	Schema       string       `json:"$schema"`
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Summary      string       `json:"summary"`
	Axioms       []AxiomDecl  `json:"axioms"`
	DerivedRules []RuleDecl   `json:"derived_rules"`
	Verbs        []string     `json:"verbs_governed"`
	Interface    LawInterface `json:"interface"`
}

type AxiomDecl struct {
	ID             string `json:"id"`
	Statement      string `json:"statement"`
	ConstraintType string `json:"constraint_type"`
	Check          string `json:"check,omitempty"`
	OnViolation    string `json:"on_violation,omitempty"`
}

type RuleDecl struct {
	ID           string `json:"id"`
	Precondition string `json:"precondition,omitempty"`
	Statement    string `json:"statement"`
	Consequence  string `json:"consequence"`
}

type LawInterface struct {
	Inputs    []string `json:"inputs"`
	Outputs   []string `json:"outputs"`
	RejectsIf []string `json:"rejects_if"`
}

// ─── Scales ──────────────────────────────────────────────────────────────────
// Scales define the lenses through which reality is observed — from quantum
// to cosmic, each with its own resolution, entities, and active laws.

type ScaleRegistry struct {
	Scales      []ScaleDecl     `json:"scales"`
	Transitions json.RawMessage `json:"transitions,omitempty"`
}

type ScaleDecl struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	SpatialRange       string   `json:"spatial_range"`
	TemporalResolution string   `json:"temporal_resolution"`
	Description        string   `json:"description"`
	Entities           []string `json:"entities"`
	ActiveLaws         []string `json:"active_laws"`
	Cost               string   `json:"materialization_cost"`
	WhenToActivate     string   `json:"when_to_activate"`
}

// ─── Drivers ─────────────────────────────────────────────────────────────────
// Drivers are the forces that push the world forward — entropy, selection,
// emergence. Each names a mechanism that shapes change.

type DriverDecl struct {
	ID   string `json:"id"`
	File string `json:"file"`
	Type string `json:"type"`
	Role string `json:"role"`
}

// ─── Epochs ──────────────────────────────────────────────────────────────────
// Epochs are the ages of the world — named eras with their own dominant
// forces, active scales, and rhythms of time.

type EpochDecl struct {
	ID                  string       `json:"id"`
	Name                string       `json:"name"`
	TimeRange           string       `json:"time_range,omitempty"`
	File                string       `json:"file,omitempty"`
	ActiveScales        []string     `json:"active_scales,omitempty"`
	DominantDrivers     []string     `json:"dominant_drivers,omitempty"`
	AvailableTiers      []string     `json:"available_tiers,omitempty"`
	DefaultTickDuration TickDuration `json:"default_tick_duration,omitempty"`
}

// TickDuration names how long a single moment truly is in an epoch — the
// world's own reckoning of time, declared by its official template.
// The Holocene's moment is a century; the Hadean's is ten million years.
type TickDuration struct {
	Value    uint64 `json:"value"`
	Unit     string `json:"unit"`
	Notation string `json:"notation,omitempty"`
}

// ─── Components ──────────────────────────────────────────────────────────────
// Components are the building blocks of beings — the facets from which
// all entities are composed.

type ComponentRegistry struct {
	Categories []ComponentCategory `json:"categories"`
}

type ComponentCategory struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	File string `json:"file"`
}

// ─── Embodiment ──────────────────────────────────────────────────────────────
// Embodiment defines the tiers of physical form — from particle to organism —
// and the contracts that govern how agents inhabit them.

type EmbodimentSpec struct {
	Tiers     []TierRef    `json:"tiers"`
	Contracts ContractsRef `json:"contracts"`
}

type TierRef struct {
	ID           string `json:"id"`
	File         string `json:"file"`
	Name         string `json:"name"`
	AgentCapable bool   `json:"agent_capable"`
}

type ContractsRef struct {
	InputSchema        string `json:"input_schema"`
	OutputSchema       string `json:"output_schema"`
	ConstraintEnvelope string `json:"constraint_envelope"`
}

// ─── Terrain & Events ────────────────────────────────────────────────────────
// These subsystems are loaded as raw JSON — their internal structure is
// interpreted later by the simulation layer, not by the loader.

type TerrainSpec struct {
	Raw json.RawMessage
}

type EventSpec struct {
	Raw json.RawMessage
}

// ─── The Awakening ───────────────────────────────────────────────────────────

// LoadWorldPackage performs the awakening ritual: it reads a manifest from disk,
// follows every path the manifest declares, and returns a world ready to live.
//
// The steps are invariant:
//
//  1. Read the manifest — learn this world's identity and structure
//  2. Follow each entry point — load constants, laws, scales, and all organs
//  3. Assemble the package — return a coherent whole to the caller
func LoadWorldPackage(manifestPath string) (*WorldPackage, error) {
	baseDir := filepath.Dir(manifestPath)

	manifest, err := loadJSON[Manifest](manifestPath)
	if err != nil {
		return nil, err
	}
	if manifest.ID == "" {
		return nil, origin.NewLament(origin.LamentInvalid, "manifest missing id")
	}

	pkg := &WorldPackage{Manifest: *manifest}
	ep := manifest.EntryPoints

	if ep.Constants != "" {
		constants, err := loadJSON[ConstantsSet](filepath.Join(baseDir, ep.Constants))
		if err != nil {
			return nil, wrapLoad("constants", ep.Constants, err)
		}
		pkg.Constants = *constants
	}

	if ep.Laws != "" {
		laws, err := loadJSON[LawRegistry](filepath.Join(baseDir, ep.Laws))
		if err != nil {
			return nil, wrapLoad("laws", ep.Laws, err)
		}
		pkg.Laws = *laws
	}

	if ep.Scales != "" {
		scales, err := loadJSON[ScaleRegistry](filepath.Join(baseDir, ep.Scales))
		if err != nil {
			return nil, wrapLoad("scales", ep.Scales, err)
		}
		pkg.Scales = *scales
	}

	if ep.Drivers != "" {
		type driversIndex struct {
			Drivers []DriverDecl `json:"drivers"`
		}
		idx, err := loadJSON[driversIndex](filepath.Join(baseDir, ep.Drivers))
		if err != nil {
			return nil, wrapLoad("drivers", ep.Drivers, err)
		}
		pkg.Drivers = idx.Drivers
	}

	if ep.Epochs != "" {
		type epochsIndex struct {
			Epochs []EpochDecl `json:"epochs"`
		}
		idx, err := loadJSON[epochsIndex](filepath.Join(baseDir, ep.Epochs))
		if err != nil {
			return nil, wrapLoad("epochs", ep.Epochs, err)
		}
		epochs := idx.Epochs
		// The index names each age; each age's own file names the length of
		// its moments. One without the other is a promise half-kept, and a
		// half-kept promise fails the awakening: an age whose detail cannot
		// be read or made sense of is not loaded with a shrug.
		epochsDir := filepath.Dir(filepath.Join(baseDir, ep.Epochs))
		for i := range epochs {
			if epochs[i].File == "" {
				continue
			}
			var detail struct {
				DefaultTickDuration TickDuration `json:"default_tick_duration"`
			}
			raw, err := os.ReadFile(filepath.Join(epochsDir, epochs[i].File))
			if err != nil {
				return nil, wrapLoad("epoch "+epochs[i].ID, filepath.Join(epochsDir, epochs[i].File), err)
			}
			if err := json.Unmarshal(raw, &detail); err != nil {
				return nil, wrapLoad("epoch "+epochs[i].ID, filepath.Join(epochsDir, epochs[i].File), err)
			}
			epochs[i].DefaultTickDuration = detail.DefaultTickDuration
		}
		pkg.Epochs = epochs
	}

	if ep.Components != "" {
		comp, err := loadJSON[ComponentRegistry](filepath.Join(baseDir, ep.Components))
		if err != nil {
			return nil, wrapLoad("components", ep.Components, err)
		}
		pkg.Components = *comp
	}

	if ep.Embodiment != "" {
		emb, err := loadJSON[EmbodimentSpec](filepath.Join(baseDir, ep.Embodiment))
		if err != nil {
			return nil, wrapLoad("embodiment", ep.Embodiment, err)
		}
		pkg.Embodiment = *emb
	}

	// Terrain and events are loaded raw — their shape is the simulation's
	// concern. A manifest that declares them and cannot read them names an
	// organ the world does not possess; the awakening fails rather than
	// quietly waking a world without ground beneath it.
	if ep.Terrain != "" {
		raw, err := os.ReadFile(filepath.Join(baseDir, ep.Terrain))
		if err != nil {
			return nil, wrapLoad("terrain", ep.Terrain, err)
		}
		pkg.Terrain = &TerrainSpec{Raw: raw}
	}
	if ep.Events != "" {
		raw, err := os.ReadFile(filepath.Join(baseDir, ep.Events))
		if err != nil {
			return nil, wrapLoad("events", ep.Events, err)
		}
		pkg.Events = &EventSpec{Raw: raw}
	}

	return pkg, nil
}

// EnthroneFromPackage creates a Sovereign fully configured from a loaded world
// package. This is the bridge between loading (dormancy to memory) and ruling
// (memory to action).
func EnthroneFromPackage(pkg *WorldPackage, ledger Inscriber) *Sovereign {
	return &Sovereign{
		worldID:   origin.Sigil(pkg.Manifest.ID),
		firmament: NewFirmament(),
		canons:    make(map[string]Canon),
		moment:    0,
		ledger:    ledger,
		worldPkg:  pkg,
	}
}

// loadJSON reads a file and unmarshals it into a value of type T.
// It wraps failures in Laments that name what went wrong and where.
func loadJSON[T any](path string) (*T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("cannot read: %s", path)).Wrap(err)
	}
	var result T
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, origin.NewLament(origin.LamentInvalid,
			fmt.Sprintf("malformed JSON: %s", path)).Wrap(err)
	}
	return &result, nil
}

func wrapLoad(section, path string, err error) error {
	return origin.NewLament(origin.LamentInvalid,
		fmt.Sprintf("failed to load %s from %s", section, path)).Wrap(err)
}
