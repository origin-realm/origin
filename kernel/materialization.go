package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	materializationDemanded  = "materialization.causal-demanded"
	materializationDetailed  = "materialization.detail-committed"
	materializationProved    = "materialization.refinement-proved"
	materializationActivated = "materialization.activated"
)

type materializationSequence struct {
	prayer  spec.Prayer
	cause   spec.EventID
	plan    genesis.MaterializationPlan
	parents []spec.EventID
	reads   []string
	ids     [5]spec.EventID
	phase   int
}

func (r *Runtime) ensureMaterialized(prayer spec.Prayer, cause spec.EventID) error {
	for {
		path, demanded, err := r.causallyDemandedMissing(prayer)
		if err != nil {
			return err
		}
		if !demanded {
			return nil
		}
		if err := r.stageMaterializationStart(prayer, path, cause); err != nil {
			return err
		}
		for r.materialization != nil {
			if r.pending == nil {
				if err := r.stageMaterializationPhase(); err != nil {
					return err
				}
			}
			if _, err := r.commitPending(); err != nil {
				return err
			}
		}
	}
}

func (r *Runtime) causallyDemandedMissing(prayer spec.Prayer) (string, bool, error) {
	law, governed := r.lawsByVerb[prayer.VerbID]
	if !governed {
		return "", false, nil
	}
	standing, err := r.prayerStanding(prayer)
	if err != nil {
		return "", false, err
	}
	state := r.executionStateFor(standing, prayer.RequestedAt, nil)
	missing := ""
	holds, err := genesis.EvaluateClause(law.Precondition, func(path string) (any, error) {
		resolved, readErr := state.ResolveRead(path)
		if errors.Is(readErr, genesis.ErrNoSuchFact) {
			missing = path
		}
		return resolved.Fact.Value, readErr
	}, r.declaration.Identity.Rulebook)
	if err != nil {
		if missing != "" {
			if _, declared := r.material.RegionFor(missing); declared {
				return missing, true, nil
			}
			return "", false, nil
		}
		return "", false, err
	}
	if !holds {
		return "", false, nil
	}
	for _, path := range law.Reads {
		if _, err := state.ResolveRead(path); err == nil {
			continue
		} else if !errors.Is(err, genesis.ErrNoSuchFact) {
			return "", false, err
		}
		if _, declared := r.material.RegionFor(path); declared {
			return path, true, nil
		}
	}
	return "", false, nil
}

func (r *Runtime) stageMaterializationStart(
	prayer spec.Prayer,
	demanded string,
	cause spec.EventID,
) error {
	if r.pending != nil || r.materialization != nil {
		return errors.New("kernel: materialization refuses an overlapping transition")
	}
	// The declaration decides before the region index does. A world whose
	// creation left nothing latent must never carve a materialization deed,
	// even if some later index came to claim a path.
	if r.declaration.Materialization.DeclaresGenesisComplete() {
		return fmt.Errorf(
			`kernel: %q was demanded in a world declaring substance "genesis-complete"; `+
				`such a world carves no materialization deed`, demanded)
	}
	region, declared := r.material.RegionFor(demanded)
	if !declared {
		return fmt.Errorf("kernel: no latent region declares %q", demanded)
	}
	law := r.lawsByVerb[prayer.VerbID]
	standing, err := r.prayerStanding(prayer)
	if err != nil {
		return err
	}
	state := r.executionStateFor(standing, prayer.RequestedAt, nil)
	parents := appendCause(prayer.CausalParents, cause)
	reads := make([]string, 0, len(law.Reads)-1)
	writers := make([]spec.EventID, 0, len(law.Reads)-1)
	for _, path := range law.Reads {
		canonicalDemand, _ := spec.CanonicalAddress(demanded)
		resolved, err := state.ResolveRead(path)
		if err != nil {
			if errors.Is(err, genesis.ErrNoSuchFact) {
				canonicalPath, _ := spec.CanonicalAddress(path)
				if canonicalPath == canonicalDemand {
					continue
				}
			}
			return fmt.Errorf("kernel: materialization input %q: %w", path, err)
		}
		if resolved.Path != "" {
			reads = append(reads, resolved.Path)
		}
		if resolved.Fact.Writer != "" {
			parents = append(parents, resolved.Fact.Writer)
			writers = append(writers, resolved.Fact.Writer)
		}
	}
	parents = r.groundedParents(parents)
	sort.Strings(reads)
	demandCause := r.latestWriter(writers)
	if demandCause == "" {
		demandCause = parents[len(parents)-1]
	}
	_, stateHash, err := r.kernel.Checkpoint()
	if err != nil {
		return err
	}
	inputCommitments := []spec.Hash{r.realm.ContentHash(), region.SummaryHash, stateHash}

	// The chain gains the draw's own inscription: demand, audit, detail,
	// proof, activation. The audit stands between the demand and the detail
	// that consumes it, and the detail descends from the audit alone.
	var ids [5]spec.EventID
	types := [5]string{
		materializationDemanded, "entropy.drawn",
		materializationDetailed, materializationProved, materializationActivated,
	}
	for index, eventType := range types {
		eventParents := parents
		if index > 0 {
			eventParents = []spec.EventID{ids[index-1]}
		}
		ids[index], err = DeriveEventID(
			r.run, eventParents, prayer.IntentID, eventType, string(region.RegionID), prayer.RequestedAt,
		)
		if err != nil {
			return err
		}
	}
	stream, present := r.streams[region.EntropyStream]
	if !present {
		return fmt.Errorf("kernel: region %q names undeclared stream %q", region.RegionID, region.EntropyStream)
	}
	lot, err := r.draw(stream, prayer.IntentID, []spec.EventID{ids[0]}, ids[2])
	if err != nil {
		return err
	}
	plan, err := r.material.Demand(
		demanded, demandCause, prayer.RequestedAt, inputCommitments, lot,
	)
	if err != nil {
		return err
	}
	r.materialization = &materializationSequence{
		prayer: prayer.Clone(), cause: cause, plan: plan, parents: parents, reads: reads,
		ids: ids, phase: 0,
	}
	return r.stageMaterializationPhase()
}

func (r *Runtime) stageMaterializationPhase() error {
	sequence := r.materialization
	if sequence == nil || sequence.phase < 0 || sequence.phase > 4 {
		return errors.New("kernel: materialization has no adjacent phase to stage")
	}
	if r.pending != nil {
		return errors.New("kernel: materialization refuses to replace a pending phase")
	}
	plan := sequence.plan
	phase := sequence.phase
	parents := sequence.parents
	if phase > 0 {
		parents = []spec.EventID{sequence.ids[phase-1]}
	}
	input := deedInput{
		EventID: sequence.ids[phase], Parents: parents, Moment: plan.Moment,
		Origin: spec.OriginWorldLaw, Writes: map[string]any{},
	}
	if phase == 0 {
		input.Cause = sequence.cause
	} else {
		input.Cause = sequence.ids[phase-1]
	}
	switch phase {
	case 0:
		input.Type = materializationDemanded
		input.Reads = sequence.reads
		input.Payload = map[string]any{
			"prayer":    sequence.prayer.Clone(),
			"region_id": string(plan.Region.RegionID), "demand_path": plan.DemandPath,
			"demand_cause": string(plan.DemandCause), "input_commitments": plan.InputCommitments,
			"from": string(spec.TierLatent), "to": string(spec.TierCausallyDemandable),
			"materializer": plan.Region.Materializer, "version": plan.Region.Version,
		}
	case 1:
		// The draw's own inscription: the complete lot, the detail that will
		// consume it, no writes. It stands between the demand and the detail.
		input.Type = "entropy.drawn"
		input.Payload = spec.EntropyDrawnEvent{Lot: plan.Lot, ConsumedBy: sequence.ids[2]}
	case 2:
		input.Type = materializationDetailed
		audit := sequence.ids[1]
		input.Entropy = &audit
		input.Payload = map[string]any{
			"region_id": string(plan.Region.RegionID), "demand_path": plan.DemandPath,
			"demand_cause": string(plan.DemandCause), "input_commitments": plan.InputCommitments,
			"from": string(spec.TierCausallyDemandable), "to": string(spec.TierGeneratedInert),
			"detail": plan.Detail, "detail_hash": string(plan.DetailHash),
		}
	case 3:
		input.Type = materializationProved
		input.Payload = map[string]any{
			"region_id": string(plan.Region.RegionID), "detail_hash": string(plan.DetailHash),
			"refinement_proof": string(plan.RefinementProof),
			"invariant":        plan.Refinement.Invariant, "projection": plan.Refinement.Projection,
			"projection_version": plan.Refinement.ProjectionVersion,
		}
	case 4:
		input.Type = materializationActivated
		input.Writes = plan.Detail
		input.Payload = map[string]any{
			"region_id": string(plan.Region.RegionID), "demand_path": plan.DemandPath,
			"from": string(spec.TierGeneratedInert), "to": string(spec.TierSimulated),
			"detail_hash": string(plan.DetailHash), "refinement_proof": string(plan.RefinementProof),
			"catch_up_law": plan.Region.CatchUpLaw,
		}
	}
	pending, err := r.prepareDeed(input)
	if err != nil {
		return err
	}
	r.pending = pending
	return nil
}

func (r *Runtime) advanceMaterialization(event spec.EventID) {
	if r.materialization == nil || r.materialization.phase > 4 ||
		r.materialization.ids[r.materialization.phase] != event {
		return
	}
	r.materialization.phase++
	if r.materialization.phase == 5 {
		r.materialization = nil
	}
}

func (r *Runtime) reexecuteMaterialization(carved chronos.AionDecree) error {
	switch carved.Event.Type {
	case materializationDemanded:
		var echo struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(carved.Event.Payload, &echo); err != nil {
			return fmt.Errorf("kernel: replay materialization demand: %w", err)
		}
		prayer, err := r.replayCausePrayer(carved, echo.Prayer)
		if err != nil {
			return err
		}
		path, err := r.firstMissingDemand(prayer)
		if err != nil {
			return err
		}
		return r.stageMaterializationStart(prayer, path, carved.Cause)
	case "entropy.drawn", materializationDetailed, materializationProved, materializationActivated:
		if r.materialization == nil {
			return errors.New("kernel: replay materialization phase lacks its verified causal demand")
		}
		expected := [5]string{
			materializationDemanded, "entropy.drawn",
			materializationDetailed, materializationProved, materializationActivated,
		}
		if r.materialization.phase > 4 || expected[r.materialization.phase] != carved.Event.Type {
			return fmt.Errorf("kernel: replay materialization expected adjacent phase %d, not %q",
				r.materialization.phase, carved.Event.Type)
		}
		return r.stageMaterializationPhase()
	default:
		return fmt.Errorf("kernel: replay refuses unknown event type %q", carved.Event.Type)
	}
}

func (r *Runtime) firstMissingDemand(prayer spec.Prayer) (string, error) {
	path, demanded, err := r.causallyDemandedMissing(prayer)
	if err != nil {
		return "", err
	}
	if demanded {
		return path, nil
	}
	return "", errors.New("kernel: replay materialization finds no causally demanded missing read")
}

func (r *Runtime) latestWriter(writers []spec.EventID) spec.EventID {
	wanted := make(map[spec.EventID]struct{}, len(writers))
	for _, writer := range writers {
		wanted[writer] = struct{}{}
	}
	var latest spec.EventID
	for _, deed := range r.kernel.stone.Deeds() {
		if _, present := wanted[deed.Event.EventID]; present {
			latest = deed.Event.EventID
		}
	}
	return latest
}
