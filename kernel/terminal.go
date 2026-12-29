package kernel

import (
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

func (r *Runtime) stageTerminal(moment spec.WorldMoment) error {
	if r.pending != nil {
		return fmt.Errorf("kernel: terminal automaton refuses a pending transition")
	}
	outcomes := append([]spec.TerminalOutcome(nil), r.declaration.Lifecycle.Outcomes...)
	sort.Slice(outcomes, func(i, j int) bool {
		if outcomes[i].Priority != outcomes[j].Priority {
			return outcomes[i].Priority > outcomes[j].Priority
		}
		return outcomes[i].OutcomeID < outcomes[j].OutcomeID
	})
	state := r.executionState(moment, nil)
	for _, outcome := range outcomes {
		reads := make(map[string]genesis.ResolvedFact)
		matched, err := genesis.EvaluateClause(outcome.Predicate, func(path string) (any, error) {
			if held, present := reads[path]; present {
				return held.Fact.Value, nil
			}
			held, err := state.ResolveRead(path)
			if err != nil {
				return nil, err
			}
			reads[path] = held
			return held.Fact.Value, nil
		}, r.declaration.Identity.Rulebook)
		if err != nil {
			// A predicate read that the world cannot answer means the outcome
			// is unsatisfied, never an error: a subjectless run cannot satisfy
			// a subject-dependent outcome, and that is a fact about the world,
			// not a defect in it. Any other failure — a kind the clause cannot
			// compare, a malformed predicate — is a defect, and it must stop
			// the moment rather than silently hand the world to the next
			// outcome.
			if errors.Is(err, genesis.ErrNoSuchFact) {
				continue
			}
			return fmt.Errorf("kernel: terminal outcome %q cannot be evaluated: %w",
				outcome.OutcomeID, err)
		}
		if !matched {
			continue
		}
		parents := make([]spec.EventID, 0, len(reads))
		paths := make([]string, 0, len(reads))
		inputs := make(map[string]any, len(reads))
		for logical, held := range reads {
			inputs[logical] = map[string]any{
				"value": held.Fact.Value, "writer": string(held.Fact.Writer),
			}
			if held.Path != "" {
				paths = append(paths, held.Path)
			}
			if held.Fact.Writer != "" {
				parents = append(parents, held.Fact.Writer)
			}
		}
		parents = r.groundedParents(parents)
		cause := r.latestWriter(parents)
		if cause == "" && len(parents) > 0 {
			cause = parents[len(parents)-1]
		}
		sort.Strings(paths)
		eventID, err := DeriveEventID(
			r.run, parents, "", "terminal", string(outcome.OutcomeID), moment,
		)
		if err != nil {
			return err
		}
		payload := map[string]any{
			"outcome_id":       string(outcome.OutcomeID),
			"priority":         outcome.Priority,
			"predicate_inputs": inputs,
			"policies": map[string]any{
				"disposition": string(outcome.Disposition),
				"world":       outcome.WorldPolicy,
				"body":        outcome.BodyPolicy,
				"memory":      outcome.MemoryPolicy,
				"export":      outcome.ExportPolicy,
			},
			"export_edict": r.declaration.Boundary.Export,
		}
		var effects *subjectEffects
		switch outcome.Disposition {
		case spec.DispositionExit, spec.DispositionSuspend, spec.DispositionDeath:
			// The lease follows the life: an ending releases it, recorded
			// here and applied with the terminal deed.
			if r.subject.ContinuityRoot != "" {
				if lease, err := r.kernel.subjects.LeaseForRoot(r.subject.ContinuityRoot); err == nil {
					releaseID := lease.LeaseID
					effects = &subjectEffects{release: &releaseID}
					payload["released_lease_id"] = string(releaseID)
				}
			}
		}
		pending, err := r.prepareDeed(deedInput{
			EventID: eventID, Cause: cause, Parents: parents, Moment: moment,
			Type: "terminal", Origin: spec.OriginWorldLaw, Payload: payload,
			Reads: paths, Writes: map[string]any{}, Effects: effects,
		})
		if err != nil {
			return err
		}
		r.pending = pending
		return nil
	}
	return nil
}
