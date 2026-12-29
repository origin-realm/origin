package kernel

// This file carves the world's answer when the world itself breaks. A failure
// that falls after a prayer's cause is committed is not a denial — the law was
// never given the chance to speak its verdict — and it is not silence: the
// history must answer what happened there, or the orphaned cause reads as the
// world simply stopping.
//
// The answer is the error event: the closed classification of what broke and
// where, the echo of the prayer being answered, nothing else. A failure's
// message text never enters the payload — free text carries nondeterministic
// content (paths, depths, versions) and would weld it into the hash, making
// the failure itself irreproducible on replay. Only the class enters history;
// the text belongs to the process log.
//
// An error event is the run's voiced termination. The run still seals — the
// event explains the seal, it does not lift it — and the world heals forward:
// a descendant run stands up with the error event named as its reset_by, and
// history continues, never rolled back.

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// failureClassification maps a failure to the closed reason-and-stage
// vocabulary. Two defect classes are named by their own sentinels; every
// other failure is an evaluation defect at the stage the caller names.
func failureClassification(err error, site spec.FailureStage) (spec.FailureReason, spec.FailureStage) {
	switch {
	case errors.Is(err, spec.ErrHostValueReader):
		return spec.FailureImplementation, site
	case errors.Is(err, genesis.ErrLawImplementation):
		return spec.FailureImplementation, spec.StageExecution
	case errors.Is(err, genesis.ErrMaterializer):
		return spec.FailureMaterializer, spec.StageMaterialization
	default:
		return spec.FailureEvaluationDefect, site
	}
}

// failPrayer inscribes the error event for a prayer the world began and could
// not finish, and returns the failure that sealed the run.
func (r *Runtime) failPrayer(prayer spec.Prayer, cause spec.EventID, lawID string, site spec.FailureStage, err error) error {
	reason, stage := failureClassification(err, site)
	if cerr := r.inscribeErrorEvent(&prayer, cause, reason, stage, lawID, prayer.RequestedAt, prayer.IntentID); cerr != nil {
		return cerr
	}
	return err
}

// failTerminal inscribes the error event for a terminal the world could not
// evaluate. No prayer governs that stage; the event names the stage alone.
func (r *Runtime) failTerminal(moment spec.WorldMoment, err error) error {
	reason, stage := failureClassification(err, spec.StageTerminal)
	if cerr := r.inscribeErrorEvent(nil, "", reason, stage, "", moment, "terminal"); cerr != nil {
		return cerr
	}
	return err
}

// inscribeErrorEvent stages the error event — and commits it on the live run.
// A replay run only stages: the comparison is the replay's to make, and the
// verified deed is applied by its own Commit.
func (r *Runtime) inscribeErrorEvent(
	prayer *spec.Prayer,
	cause spec.EventID,
	reason spec.FailureReason,
	stage spec.FailureStage,
	lawID string,
	moment spec.WorldMoment,
	intentID spec.PrayerID,
) error {
	// A failure consumes nothing: whatever stood staged stands down
	// uncommitted, and nothing half-drawn is carried forward. The error
	// event stands on committed ground alone.
	r.pending = nil
	r.held = nil
	r.materialization = nil

	var offered []spec.EventID
	if prayer != nil {
		offered = append(offered, prayer.CausalParents...)
	}
	offered = appendCause(offered, cause)
	// An error stands where the world stood, and its parent and its previous
	// state must come from the same standing.
	deeds := r.kernel.stone.Deeds()
	if len(offered) == 0 {
		// A terminal failure stands where the world stood: its parent is the
		// last deed the stone holds.
		if len(deeds) > 0 {
			offered = []spec.EventID{deeds[len(deeds)-1].Event.EventID}
		}
	}
	parents := r.groundedParents(offered)
	eventID, err := DeriveEventID(r.run, parents, intentID, "error", string(reason), moment)
	if err != nil {
		return err
	}
	origin := spec.OriginWorldLaw
	var standing *genesis.SubjectBinding
	if prayer != nil {
		origin = prayer.Origin
		standing, err = r.prayerStanding(*prayer)
		if err != nil {
			return err
		}
		owned := prayer.Clone()
		prayer = &owned
	}
	pending, err := r.prepareDeedFrom(deeds, deedInput{
		EventID: eventID, Cause: cause, Parents: parents, Moment: moment,
		Type: "error", Origin: origin,
		Payload: spec.ErrorEvent{Reason: reason, Stage: stage, LawID: lawID, Prayer: prayer},
		Writes:  map[string]any{}, Standing: standing,
	})
	if err != nil {
		return err
	}
	r.pending = pending
	if !r.replay {
		if _, err := r.commitPending(); err != nil {
			return err
		}
		r.failedEvent = eventID
	}
	return nil
}

// lawIDFor answers the law a prayer is governed by, or nothing.
func (r *Runtime) lawIDFor(prayer spec.Prayer) string {
	law, governed := r.lawsByVerb[prayer.VerbID]
	if !governed {
		return ""
	}
	return string(law.LawID)
}

// reexecuteError re-runs the step the carved error event names and expects
// the same failure. Reproducing the error is itself the evidence: the same
// scripture, the same state, the same defect must fail the same way, and the
// recomputed classification is what the comparison holds against the carved
// one. A world whose failure moved or changed kind diverges here; a world
// that no longer fails at all refuses the replay outright.
func (r *Runtime) reexecuteError(carved chronos.AionDecree) error {
	var echo spec.ErrorEvent
	if err := json.Unmarshal(carved.Event.Payload, &echo); err != nil {
		return fmt.Errorf("kernel: replay error event: %w", err)
	}
	if err := echo.Sanctify(); err != nil {
		return fmt.Errorf("kernel: replay error event: %w", err)
	}

	switch echo.Stage {
	case spec.StageTerminal:
		if err := r.stageTerminal(carved.Event.WorldTime); err != nil {
			return r.stageReplayedError(err, spec.StageTerminal, carved)
		}
	case spec.StageAdmission:
		prayer, _, err := r.errorCausePrayer(carved, echo)
		if err != nil {
			return err
		}
		var request admissionRequest
		if err := json.Unmarshal(prayer.Payload, &request); err != nil {
			return fmt.Errorf("kernel: replay error admission carries no request: %w", err)
		}
		if _, _, _, err := r.kernel.adjudicateAdmission(request.RequestID, request.Ark, r.kernel.admissions); err != nil {
			return r.stageReplayedError(err, spec.StageAdmission, carved)
		}
	case spec.StageMaterialization:
		prayer, cause, err := r.errorCausePrayer(carved, echo)
		if err != nil {
			return err
		}
		if r.materialization != nil {
			if err := r.stageMaterializationPhase(); err != nil {
				return r.stageReplayedError(err, spec.StageMaterialization, carved)
			}
		} else {
			path, err := r.firstMissingDemand(prayer)
			if err != nil {
				// The world no longer demands materialization here; the
				// failure cannot be reproduced and the replay refuses.
				return err
			}
			if err := r.stageMaterializationStart(prayer, path, cause); err != nil {
				return r.stageReplayedError(err, spec.StageMaterialization, carved)
			}
		}
	case spec.StageEntropy, spec.StageExecution, spec.StageEvaluation:
		prayer, cause, err := r.errorCausePrayer(carved, echo)
		if err != nil {
			return err
		}
		// The flow is re-run from the draw onward; whichever step failed
		// fails again.
		if err := r.stageEntropyDraw(prayer, cause); err != nil {
			return r.stageReplayedError(err, spec.StageEntropy, carved)
		}
		if err := r.stagePrayer(prayer, cause); err != nil {
			return r.stageReplayedError(err, spec.StageExecution, carved)
		}
	case spec.StageInscription:
		// An inscription failure refuses the apply itself, which a replay
		// cannot re-attempt without applying a deed the history never
		// carved. The staging is re-run to prove the world reaches the
		// inscription step; the carved classification then stands as the
		// only reproducible record of the refusal.
		prayer, cause, err := r.errorCausePrayer(carved, echo)
		if err != nil {
			return err
		}
		if err := r.stageEntropyDraw(prayer, cause); err != nil {
			return r.stageReplayedError(err, spec.StageEntropy, carved)
		}
		if err := r.stagePrayer(prayer, cause); err != nil {
			return r.stageReplayedError(err, spec.StageExecution, carved)
		}
		return r.stageReplayedError(nil, "", carved)
	}
	return fmt.Errorf("kernel: replay expected a %s failure at stage %s, and the world did not fail",
		echo.Reason, echo.Stage)
}

// stageReplayedError stages the recomputed error deed for comparison. When
// the failure was reproduced, its recomputed classification is what the
// compare holds against the carved one; when the stage cannot be re-run
// (inscription), the carved classification stands as the record.
func (r *Runtime) stageReplayedError(err error, site spec.FailureStage, carved chronos.AionDecree) error {
	var echo spec.ErrorEvent
	if json.Unmarshal(carved.Event.Payload, &echo) != nil {
		return errors.New("kernel: replay error event carries no classification")
	}
	reason, stage := failureClassification(err, site)
	if err == nil {
		// The inscription refusal cannot be recomputed; the carved record
		// is the classification.
		reason, stage = echo.Reason, echo.Stage
	}
	var prayer *spec.Prayer
	if echo.Prayer != nil {
		owned, err := r.replayCausePrayer(carved, *echo.Prayer)
		if err != nil {
			return err
		}
		prayer = &owned
	}
	lawID := ""
	if prayer != nil {
		// The law is recomputed from the prayer's own verb, never copied
		// from the carved record — a law_id the stone misstates diverges
		// here instead of being carried along.
		lawID = r.lawIDFor(*prayer)
	}
	intentID := spec.PrayerID("terminal")
	if prayer != nil {
		intentID = prayer.IntentID
	}
	return r.inscribeErrorEvent(prayer, carved.Cause, reason, stage, lawID, carved.Event.WorldTime, intentID)
}

// errorCausePrayer resolves the error's exact committed prayer input.
func (r *Runtime) errorCausePrayer(carved chronos.AionDecree, echo spec.ErrorEvent) (spec.Prayer, spec.EventID, error) {
	if echo.Prayer == nil {
		return spec.Prayer{}, "", errors.New("kernel: replay error stage names no prayer")
	}
	prayer, err := r.replayCausePrayer(carved, *echo.Prayer)
	if err != nil {
		return spec.Prayer{}, "", err
	}
	return prayer, carved.Cause, nil
}
