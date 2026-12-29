package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

const authoritativeCheckpointVersion = "kernel-authoritative-checkpoint-v1"

type authoritativeCheckpointEnvelope struct {
	Version         string                              `json:"version"`
	FactualState    json.RawMessage                     `json:"factual_state"`
	Subjects        json.RawMessage                     `json:"subjects"`
	ContentHash     spec.Hash                           `json:"content_hash"`
	RunID           spec.RunID                          `json:"run_id"`
	WorldMoment     spec.WorldMoment                    `json:"world_moment"`
	EntropyPosition uint64                              `json:"entropy_position"`
	Lifecycle       authoritativeLifecycleCheckpoint    `json:"lifecycle"`
	Materialization []authoritativeMaterializationState `json:"materialization"`
}

type authoritativeLifecycleCheckpoint struct {
	Status       string           `json:"status"`
	OutcomeID    spec.OutcomeID   `json:"outcome_id"`
	Disposition  spec.Disposition `json:"disposition"`
	WorldPolicy  string           `json:"world_policy"`
	BodyPolicy   string           `json:"body_policy"`
	MemoryPolicy string           `json:"memory_policy"`
	ExportPolicy string           `json:"export_policy"`
}

type authoritativeMaterializationState struct {
	RegionID        spec.RegionID      `json:"region_id"`
	Tier            spec.SubstanceTier `json:"tier"`
	SummaryHash     spec.Hash          `json:"summary_hash"`
	DetailHash      spec.Hash          `json:"detail_hash"`
	RefinementProof spec.Hash          `json:"refinement_proof"`
}

// checkpointRules holds only the admitted scalar declarations the checkpoint
// fold reads, in scripture order. Each Kernel projects them once at mount.
// A fold owns its working state and never writes the declarations.
type checkpointRules struct {
	outcomes []authoritativeLifecycleCheckpoint
	regions  []authoritativeMaterializationState
}

func checkpointRulesFromRealm(realm spec.Realm) checkpointRules {
	rules := checkpointRules{
		outcomes: make([]authoritativeLifecycleCheckpoint, 0, len(realm.Lifecycle.Outcomes)),
		regions:  make([]authoritativeMaterializationState, 0, len(realm.Materialization.Regions)),
	}
	for _, outcome := range realm.Lifecycle.Outcomes {
		rules.outcomes = append(rules.outcomes, authoritativeLifecycleCheckpoint{
			Status: "terminal", OutcomeID: outcome.OutcomeID, Disposition: outcome.Disposition,
			WorldPolicy: outcome.WorldPolicy, BodyPolicy: outcome.BodyPolicy,
			MemoryPolicy: outcome.MemoryPolicy, ExportPolicy: outcome.ExportPolicy,
		})
	}
	for _, region := range realm.Materialization.Regions {
		rules.regions = append(rules.regions, authoritativeMaterializationState{
			RegionID: region.RegionID, Tier: region.InitialTier, SummaryHash: region.SummaryHash,
		})
	}
	return rules
}

type materializationCheckpointPayload struct {
	RegionID        spec.RegionID      `json:"region_id"`
	From            spec.SubstanceTier `json:"from"`
	To              spec.SubstanceTier `json:"to"`
	DetailHash      spec.Hash          `json:"detail_hash"`
	RefinementProof spec.Hash          `json:"refinement_proof"`
}

type terminalCheckpointPayload struct {
	OutcomeID spec.OutcomeID `json:"outcome_id"`
	Policies  struct {
		Disposition spec.Disposition `json:"disposition"`
		World       string           `json:"world"`
		Body        string           `json:"body"`
		Memory      string           `json:"memory"`
		Export      string           `json:"export"`
	} `json:"policies"`
}

// The checkpoint fold needs the run's terminal and materialization records.
// Entropy only contributes a count across the stone, including other runs.
var checkpointProjection = chronos.CheckpointSelection{
	Records: []string{
		"terminal",
		materializationDemanded, materializationDetailed, materializationProved, materializationActivated,
	},
	CountOnly: []string{"entropy.drawn"},
}

// checkpointInput is one retained prefix as the staging fold consumes it:
// how many deeds stand, how many entropy audits they hold, and the ordered
// records the fold derives from. Both counts are global, over every run on
// the stone, and exclude the inherited bases and the pending deed. The
// records are sufficient rather than complete: the whole handed history, or
// the owned selected history of one run. A folded input replaces the records.
type checkpointInput struct {
	retainedCount uint64
	entropyCount  uint64
	records       []chronos.AionDecree
	folded        *checkpointSnapshot
}

type checkpointSnapshot struct {
	stone      *chronos.Ledger
	seal       spec.Hash
	deeds      int
	entropy    uint64
	lastMoment spec.WorldMoment
	fold       checkpointFold
	err        error
}

func (snapshot *checkpointSnapshot) input() checkpointInput {
	return checkpointInput{
		retainedCount: uint64(snapshot.deeds),
		entropyCount:  snapshot.entropy,
		folded:        snapshot,
	}
}

// stageResolvedCheckpoint seals the complete state that would stand after
// one executor-resolved deed. It is a staging step, not a mutation: a
// granted admission's body is visible to the preview overlay, the live
// catalog is not changed, and the stone is never advanced. It takes the one
// reading of the stone the staging body consumes. The three-part guarantee
// that a pending deed's previous state, checkpoint and percepts name one
// history belongs to the supplied-history preparation path, which is handed
// its reading; this adapter only supplies one.
func (k *Kernel) stageResolvedCheckpoint(
	deed chronos.AionDecree,
	writes map[string]any,
	effects *subjectEffects,
) ([]byte, spec.Hash, uint64, error) {
	snapshot := k.checkpointSnapshot()
	return k.stageResolvedCheckpointWith(snapshot.input(), deed, writes, effects)
}

// stageResolvedCheckpointFrom seals the same prospective state against a
// handed journal slice, so a caller that already holds one reading does not
// take another. It copies no projection of that slice: the counts it needs
// are a pure scan, and the slice itself is the fold's input.
func (k *Kernel) stageResolvedCheckpointFrom(
	deeds []chronos.AionDecree,
	deed chronos.AionDecree,
	writes map[string]any,
	effects *subjectEffects,
) ([]byte, spec.Hash, uint64, error) {
	return k.stageResolvedCheckpointWith(checkpointInput{
		retainedCount: uint64(len(deeds)),
		entropyCount:  entropyPositionOf(deeds),
		records:       deeds,
	}, deed, writes, effects)
}

// stageResolvedCheckpointWith is the one staging algorithm both adapters
// drive: preview the factual state, preview the subject records at the
// position this prefix earns, add the inherited base and the pending
// entropy once, and fold. It reads no ledger; each adapter has already
// acquired and counted its own input, which is a pure scan that cannot
// refuse. The observable precedence is therefore the factual preview's
// error before the subject preview's and the fold's, and the subject
// position is the inherited base plus the global retained count plus one —
// the place the resolved apply will record.
func (k *Kernel) stageResolvedCheckpointWith(
	input checkpointInput,
	deed chronos.AionDecree,
	writes map[string]any,
	effects *subjectEffects,
) ([]byte, spec.Hash, uint64, error) {
	facts, _, err := k.state.PreviewCheckpointConsidering(
		deed.Event.EventID, deed.Event.WorldTime, writes, prospectiveAdmission(effects),
	)
	if err != nil {
		return nil, "", 0, err
	}
	position := spec.LedgerPosition(k.positionBase + input.retainedCount + 1)
	subjects, err := k.subjectsCheckpointWith(effects, deed.Event.EventID, position)
	if err != nil {
		return nil, "", 0, err
	}
	entropyPosition := k.entropyBase + input.entropyCount
	if deed.Event.Type == "entropy.drawn" {
		entropyPosition++
	}
	if snapshot := input.folded; snapshot != nil {
		if snapshot.err != nil {
			return nil, "", entropyPosition, snapshot.err
		}
		fold := snapshot.fold.clone()
		if err := fold.advance(deed); err != nil {
			return nil, "", entropyPosition, err
		}
		bytes, seal, err := renderCheckpointState(k.checkpointEnvelope.encodeStateFacts,
			facts, subjects, snapshot.seal, k.run, deed.Event.WorldTime, entropyPosition,
			fold.lifecycle, fold.orderedRegions(),
		)
		return bytes, seal, entropyPosition, err
	}
	// The pending deed is appended into a fresh exact-fit array. A handed
	// slice with spare capacity is never written into, so an input a caller
	// still owns survives a successful or a refused preview unchanged. The
	// copy is shallow because the fold reads the records and retains none.
	records := make([]chronos.AionDecree, len(input.records), len(input.records)+1)
	copy(records, input.records)
	records = append(records, deed)
	rules, realmSeal := k.checkpointRulesAndSeal()
	checkpoint, seal, err := renderAuthoritativeCheckpoint(k.checkpointEnvelope.encodeStateFacts,
		facts, subjects, rules, realmSeal, k.run,
		deed.Event.WorldTime, entropyPosition, records,
	)
	return checkpoint, seal, entropyPosition, err
}

// committedCheckpoint seals the complete state already held by both
// authority components. The first checkpoint remains the declared genesis:
// a one-deed stone answers the factual state itself, bypassing the subject
// checkpoint and the fold rather than the reading that already stands, and
// a stone without a deed keeps the refusal that names it. The head is the
// last retained deed's moment and the entropy position adds the audits
// every run drew.
func (k *Kernel) committedCheckpoint() ([]byte, spec.Hash, error) {
	facts, factSeal, err := k.state.Checkpoint()
	if err != nil {
		return nil, "", err
	}
	snapshot := k.checkpointSnapshot()
	if snapshot.deeds == 1 {
		return facts, factSeal, nil
	}
	if snapshot.deeds == 0 {
		return nil, "", errors.New("kernel: consecrated state bears no genesis deed")
	}
	subjects, err := k.subjects.Checkpoint()
	if err != nil {
		return nil, "", err
	}
	if snapshot.err != nil {
		return nil, "", snapshot.err
	}
	return renderCheckpointState(k.checkpointEnvelope.encodeStateFacts,
		facts, subjects, snapshot.seal, k.run,
		snapshot.lastMoment, k.entropyBase+snapshot.entropy,
		snapshot.fold.lifecycle, snapshot.fold.orderedRegions(),
	)
}

// checkpointRulesAndSeal pairs the rules with the realm that admitted them.
// A caller of the low-level constructors can replace the outer realm handle.
// That case still uses the current realm for both halves of the checkpoint,
// through one snapshot and without changing the rules captured at mount.
func (k *Kernel) checkpointRulesAndSeal() (checkpointRules, spec.Hash) {
	if seal := k.realm.ContentHash(); seal == k.checkpointRulesSeal {
		return k.checkpointRules, seal
	}
	realm := *k.realm
	return checkpointRulesFromRealm(realm.Realm()), realm.ContentHash()
}

func authoritativeCheckpoint(
	facts []byte,
	subjects []byte,
	rules checkpointRules,
	contentHash spec.Hash,
	run spec.RunID,
	moment spec.WorldMoment,
	entropyPosition uint64,
	deeds []chronos.AionDecree,
) ([]byte, spec.Hash, error) {
	return authoritativeCheckpointWithEncoder(nil, facts, subjects, rules, contentHash, run, moment, entropyPosition, deeds)
}

func authoritativeCheckpointWithEncoder(
	encoder *checkpointEnvelopeEncoder,
	facts []byte,
	subjects []byte,
	rules checkpointRules,
	contentHash spec.Hash,
	run spec.RunID,
	moment spec.WorldMoment,
	entropyPosition uint64,
	deeds []chronos.AionDecree,
) ([]byte, spec.Hash, error) {
	return renderAuthoritativeCheckpoint(encoder.encode, facts, subjects, rules, contentHash, run, moment, entropyPosition, deeds)
}

func renderAuthoritativeCheckpoint(
	render func(authoritativeCheckpointEnvelope) ([]byte, error),
	facts []byte,
	subjects []byte,
	rules checkpointRules,
	contentHash spec.Hash,
	run spec.RunID,
	moment spec.WorldMoment,
	entropyPosition uint64,
	deeds []chronos.AionDecree,
) ([]byte, spec.Hash, error) {
	lifecycle, materialization, err := checkpointDerivedState(rules, run, deeds)
	if err != nil {
		return nil, "", err
	}
	return renderCheckpointState(render, facts, subjects, contentHash, run, moment, entropyPosition, lifecycle, materialization)
}

func renderCheckpointState(
	render func(authoritativeCheckpointEnvelope) ([]byte, error),
	facts []byte,
	subjects []byte,
	contentHash spec.Hash,
	run spec.RunID,
	moment spec.WorldMoment,
	entropyPosition uint64,
	lifecycle authoritativeLifecycleCheckpoint,
	materialization []authoritativeMaterializationState,
) ([]byte, spec.Hash, error) {
	envelope := authoritativeCheckpointEnvelope{
		Version:         authoritativeCheckpointVersion,
		FactualState:    json.RawMessage(append([]byte(nil), facts...)),
		Subjects:        json.RawMessage(append([]byte(nil), subjects...)),
		ContentHash:     contentHash,
		RunID:           run,
		WorldMoment:     moment,
		EntropyPosition: entropyPosition,
		Lifecycle:       lifecycle,
		Materialization: materialization,
	}

	canonical, err := render(envelope)
	if err != nil {
		return nil, "", fmt.Errorf("kernel: authoritative checkpoint cannot be rendered: %w", err)
	}
	return canonical, spec.DigestOf(canonical), nil
}

func checkpointDerivedState(
	rules checkpointRules,
	run spec.RunID,
	deeds []chronos.AionDecree,
) (authoritativeLifecycleCheckpoint, []authoritativeMaterializationState, error) {
	fold := newCheckpointFold(rules, run)
	for _, deed := range deeds {
		if err := fold.advance(deed); err != nil {
			return authoritativeLifecycleCheckpoint{}, nil, err
		}
	}
	return fold.lifecycle, fold.orderedRegions(), nil
}

type checkpointFold struct {
	run       spec.RunID
	outcomes  []authoritativeLifecycleCheckpoint
	lifecycle authoritativeLifecycleCheckpoint
	regions   map[spec.RegionID]authoritativeMaterializationState
}

func newCheckpointFold(rules checkpointRules, run spec.RunID) checkpointFold {
	fold := checkpointFold{
		run: run, outcomes: rules.outcomes,
		lifecycle: authoritativeLifecycleCheckpoint{Status: "active"},
	}
	if len(rules.regions) != 0 {
		fold.regions = make(map[spec.RegionID]authoritativeMaterializationState, len(rules.regions))
		for _, region := range rules.regions {
			fold.regions[region.RegionID] = region
		}
	}
	return fold
}

func (fold checkpointFold) clone() checkpointFold {
	fold.regions = maps.Clone(fold.regions)
	return fold
}

func (fold *checkpointFold) advance(deed chronos.AionDecree) error {
	// A descendant shares the stone, not its parent's lifecycle or
	// materialization. Its segment replay has only the child's deeds.
	if deed.Event.RunID != fold.run {
		return nil
	}
	if deed.Event.Type == "terminal" {
		if fold.lifecycle.Status != "active" {
			return errors.New("kernel: authoritative checkpoint refuses a second terminal state")
		}
		terminal, err := deriveTerminalCheckpoint(fold.outcomes, deed)
		if err != nil {
			return err
		}
		fold.lifecycle = terminal
	}
	return advanceMaterializationCheckpoint(fold.regions, deed)
}

func (fold checkpointFold) orderedRegions() []authoritativeMaterializationState {
	ordered := make([]authoritativeMaterializationState, 0, len(fold.regions))
	for _, region := range fold.regions {
		ordered = append(ordered, region)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].RegionID < ordered[j].RegionID })
	return ordered
}

func deriveTerminalCheckpoint(
	outcomes []authoritativeLifecycleCheckpoint,
	deed chronos.AionDecree,
) (authoritativeLifecycleCheckpoint, error) {
	var payload terminalCheckpointPayload
	if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
		return authoritativeLifecycleCheckpoint{}, fmt.Errorf(
			"kernel: terminal checkpoint payload cannot be read: %w", err)
	}
	for _, outcome := range outcomes {
		if outcome.OutcomeID != payload.OutcomeID {
			continue
		}
		if payload.Policies.Disposition != outcome.Disposition ||
			payload.Policies.World != outcome.WorldPolicy ||
			payload.Policies.Body != outcome.BodyPolicy ||
			payload.Policies.Memory != outcome.MemoryPolicy ||
			payload.Policies.Export != outcome.ExportPolicy {
			return authoritativeLifecycleCheckpoint{}, fmt.Errorf(
				"kernel: terminal checkpoint refuses policies outside outcome %q", outcome.OutcomeID)
		}
		return outcome, nil
	}
	return authoritativeLifecycleCheckpoint{}, fmt.Errorf(
		"kernel: terminal checkpoint names undeclared outcome %q", payload.OutcomeID)
}

func advanceMaterializationCheckpoint(
	regions map[spec.RegionID]authoritativeMaterializationState,
	deed chronos.AionDecree,
) error {
	switch deed.Event.Type {
	case materializationDemanded, materializationDetailed,
		materializationProved, materializationActivated:
	default:
		return nil
	}
	var payload materializationCheckpointPayload
	if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
		return fmt.Errorf("kernel: materialization checkpoint payload cannot be read: %w", err)
	}
	region, declared := regions[payload.RegionID]
	if !declared {
		return fmt.Errorf("kernel: materialization checkpoint names undeclared region %q", payload.RegionID)
	}
	switch deed.Event.Type {
	case materializationDemanded:
		if region.Tier != spec.TierLatent || payload.From != spec.TierLatent ||
			payload.To != spec.TierCausallyDemandable {
			return fmt.Errorf("kernel: causal demand refuses region %q outside its latent transition", payload.RegionID)
		}
		region.Tier = spec.TierCausallyDemandable
	case materializationDetailed:
		if region.Tier != spec.TierCausallyDemandable ||
			payload.From != spec.TierCausallyDemandable || payload.To != spec.TierGeneratedInert ||
			payload.DetailHash == "" {
			return fmt.Errorf("kernel: detail commitment refuses region %q outside its generated transition", payload.RegionID)
		}
		region.Tier = spec.TierGeneratedInert
		region.DetailHash = payload.DetailHash
	case materializationProved:
		if region.Tier != spec.TierGeneratedInert || payload.DetailHash == "" ||
			payload.DetailHash != region.DetailHash || payload.RefinementProof == "" {
			return fmt.Errorf("kernel: refinement proof refuses uncommitted detail for region %q", payload.RegionID)
		}
		region.RefinementProof = payload.RefinementProof
	case materializationActivated:
		if region.Tier != spec.TierGeneratedInert ||
			payload.From != spec.TierGeneratedInert || payload.To != spec.TierSimulated ||
			payload.DetailHash != region.DetailHash || payload.DetailHash == "" ||
			payload.RefinementProof != region.RefinementProof || payload.RefinementProof == "" {
			return fmt.Errorf("kernel: activation refuses unproved detail for region %q", payload.RegionID)
		}
		region.Tier = spec.TierSimulated
	}
	regions[payload.RegionID] = region
	return nil
}

func entropyPositionOf(deeds []chronos.AionDecree) uint64 {
	var position uint64
	for _, deed := range deeds {
		if deed.Event.Type == "entropy.drawn" {
			position++
		}
	}
	return position
}
