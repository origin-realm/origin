package reservoirwork

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/chronos"
	life "github.com/origin-realm/origin/worldpack/reservoir"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

type EffectWitness struct {
	Writer      spec.EventID `json:"writer"`
	Cause       spec.EventID `json:"cause"`
	Verb        spec.VerbID  `json:"verb"`
	Phase       string       `json:"phase"`
	PlanDigest  spec.Hash    `json:"plan_digest"`
	Request     string       `json:"request"`
	InputHash   spec.Hash    `json:"input_hash"`
	GrantID     string       `json:"grant_id,omitempty"`
	GrantDigest spec.Hash    `json:"grant_digest,omitempty"`
}

type BodyGoal struct {
	Self          spec.SelfID        `json:"self"`
	Incarnation   spec.IncarnationID `json:"incarnation"`
	Body          spec.BodyID        `json:"body"`
	Level         int64              `json:"level"`
	Target        int64              `json:"target"`
	Capacity      int64              `json:"capacity"`
	LevelWriter   spec.EventID       `json:"level_writer"`
	NoteWriter    spec.EventID       `json:"note_writer"`
	TargetReached bool               `json:"target_reached"`
	MinimumPhases int                `json:"minimum_phases"`
	NoteEffect    *EffectWitness     `json:"note_effect,omitempty"`
	LevelEffect   *EffectWitness     `json:"level_effect,omitempty"`
}

type Goal struct {
	Schema                string                   `json:"schema"`
	ID                    string                   `json:"id"`
	State                 string                   `json:"state"`
	Reason                string                   `json:"reason,omitempty"`
	Cut                   *supervision.OperatorCut `json:"cut,omitempty"`
	Members               []BodyGoal               `json:"members,omitempty"`
	RemainingPairedPhases int                      `json:"remaining_paired_phases"`
	RemainingWorldSlots   int                      `json:"remaining_world_slots"`
	ConfiguredRemaining   int                      `json:"configured_remaining_phases"`
	ProviderEntryLimit    uint64                   `json:"provider_entry_limit"`
	ProviderCharged       uint64                   `json:"provider_charged"`
	InFlight              bool                     `json:"phase_in_flight"`
	FreshWorkFeasible     *bool                    `json:"fresh_work_feasible,omitempty"`
}

func Unavailable(reason string) Goal {
	return Goal{Schema: GoalSchema, ID: GoalID, State: "unavailable", Reason: reason}
}

// capture owns the fresh inspection used by a trusted operation. Only the
// operation's access policy decides what portion of this evidence to return.
func (binding *Binding) capture(ctx context.Context, directory string) (Goal, supervision.Inspection, error) {
	view, err := binding.operator.Inspect(ctx, directory, supervision.OperatorAccess{TrustedOperator: true, IncludePrivate: true})
	if err != nil {
		return Unavailable(err.Error()), view, err
	}
	goal, err := binding.project(view)
	if err != nil {
		return Unavailable(err.Error()), view, err
	}
	return goal, view, nil
}

func equal(a, b any) bool {
	x, ex := spec.CanonicalBytes(a)
	y, ey := spec.CanonicalBytes(b)
	return ex == nil && ey == nil && bytes.Equal(x, y)
}

func Cut(view supervision.Inspection) supervision.OperatorCut {
	cut := supervision.OperatorCut{OperationalRevision: view.Revision, History: view.StoredWorldPrefix}
	if view.Services != nil {
		cut.ServiceRevision = view.Services.Revision
	}
	return cut
}

func (binding *Binding) project(view supervision.Inspection) (Goal, error) {
	if view.Private == nil || !view.OperationsConsistent || !view.WorldPrefixVerified || len(view.Unknowns) != 0 || len(view.Issues) != 0 {
		return Goal{}, errors.New("reservoirwork: full bound inspection is unavailable or uncertain")
	}
	state, history := view.Private.State, view.Private.History
	identity := binding.operator.Identity()
	if view.RunID != identity.RunID || view.Scripture != identity.Scripture || state.RunID != identity.RunID || state.Scripture != identity.Scripture || state.ConfigDigest != identity.ConfigDigest || state.Revision != view.Revision || !equal(state.Config, binding.config) {
		return Goal{}, errors.New("reservoirwork: captured identity or configuration differs")
	}
	if len(history) == 0 || len(history) != view.StoredWorldPrefix.Count {
		return Goal{}, errors.New("reservoirwork: full history was not captured")
	}
	envelope, err := ServiceEnvelope()
	if err != nil || state.Services == nil || view.Services == nil || state.Services.Config != envelope || state.Services.BasePhases != 0 || state.Services.ProviderBase != 0 {
		return Goal{}, errors.New("reservoirwork: the configured services-before-content envelope is not installed")
	}
	digest, err := spec.CanonicalDigest(history)
	if err != nil || digest != view.StoredWorldPrefix.Digest || history[len(history)-1].Event.EventID != view.StoredWorldPrefix.LastEventID {
		return Goal{}, errors.New("reservoirwork: history mark differs")
	}
	if view.Services != nil && (view.Services.Pending != 0 || view.Services.Revoked) {
		return Goal{}, errors.New("reservoirwork: service liability is held")
	}
	for _, phase := range state.Phases {
		if phase.Hold != nil || phase.Status == supervision.PhaseHeld {
			return Goal{}, errors.New("reservoirwork: phase is held")
		}
	}
	if state.WorkAuthority != nil {
		for _, grant := range state.WorkAuthority.Grants {
			if err := binding.ValidateRequest(grant.Request); err != nil {
				return Goal{}, err
			}
		}
	}
	runtime, err := binding.replay(history)
	if err != nil {
		return Goal{}, err
	}
	cut := Cut(view)
	goal := Goal{Schema: GoalSchema, ID: GoalID, State: "incomplete", Cut: &cut, Members: []BodyGoal{}}
	head, ok := runtime.HeadDeed()
	if !ok {
		return Goal{}, errors.New("reservoirwork: replay has no head")
	}
	goal.RemainingWorldSlots = int(binding.hosted.Realm().Realm().Time.Clock.End - head.Event.WorldTime)
	completed := 0
	for _, phase := range state.Phases {
		if phase.Status == supervision.PhaseComplete {
			completed++
		} else {
			goal.InFlight = true
		}
	}
	goal.ConfiguredRemaining = state.Config.PhaseLimit - completed
	if state.Services != nil {
		goal.ProviderEntryLimit = state.Services.Config.ProviderCalls
	}
	if view.Services != nil {
		goal.ProviderCharged = view.Services.ProviderCharged
	}
	keeper, err := runtime.Subjects().Incarnation(life.KeeperIncarnation)
	if err != nil {
		return Goal{}, err
	}
	lease, err := runtime.Subjects().LeaseForRoot(state.Config.Ark.ContinuityRoot)
	if err != nil {
		return Goal{}, err
	}
	guest, err := runtime.Subjects().Incarnation(lease.IncarnationID)
	if err != nil {
		return Goal{}, err
	}
	if len(view.Phases) != len(state.Phases) {
		return Goal{}, errors.New("reservoirwork: phase inspection is incomplete")
	}
	all := view.RecordedPhasesDone && len(state.Phases) > 0 && completed == len(state.Phases)
	for _, phase := range view.Phases {
		all = all && phase.Completion && phase.Correspondence && phase.Hold == ""
	}
	for index, member := range []spec.Incarnation{keeper, guest} {
		if member.SelfID != state.Config.Residents[index].SelfID {
			return Goal{}, errors.New("reservoirwork: resolved body is outside the configured roster")
		}
		prefix := "entities." + string(member.BodyID) + "."
		level, err := runtime.Behold(prefix + "level")
		if err != nil {
			return Goal{}, err
		}
		target, err := runtime.Behold(prefix + "target")
		if err != nil {
			return Goal{}, err
		}
		capacity, err := runtime.Behold(prefix + "capacity")
		if err != nil {
			return Goal{}, err
		}
		plan, err := runtime.Behold(prefix + "note")
		if err != nil {
			return Goal{}, err
		}
		body := BodyGoal{Self: member.SelfID, Incarnation: member.IncarnationID, Body: member.BodyID, LevelWriter: level.Writer, NoteWriter: plan.Writer}
		if err := number(level.Value, &body.Level); err != nil {
			return Goal{}, err
		}
		if err := number(target.Value, &body.Target); err != nil {
			return Goal{}, err
		}
		if err := number(capacity.Value, &body.Capacity); err != nil {
			return Goal{}, err
		}
		if body.Target != life.Target || body.Capacity != life.Capacity {
			return Goal{}, errors.New("reservoirwork: actual target/capacity differs from sealed objective")
		}
		body.TargetReached = body.Level == life.Target
		body.MinimumPhases = distance(body.Level, body.Target, body.Capacity)
		if body.MinimumPhases < 0 {
			return Goal{}, errors.New("reservoirwork: actual level outside finite action graph")
		}
		goal.RemainingPairedPhases = max(goal.RemainingPairedPhases, body.MinimumPhases)
		if text, ok := plan.Value.(string); ok && text != "" {
			body.NoteEffect, _, err = effect(state, history, member, plan, prefix+"note", true)
			if err != nil && !goal.InFlight {
				return Goal{}, err
			}
		}
		if body.TargetReached && view.RecordedPhasesDone {
			var attempt resident.Record
			body.LevelEffect, attempt, err = effect(state, history, member, level, prefix+"level", false)
			if err != nil {
				return Goal{}, err
			}
			var observed struct {
				Note string `json:"note"`
			}
			if json.Unmarshal(attempt.Percept.Observation, &observed) != nil || body.NoteEffect == nil || !equal(observed.Note, plan.Value) || !slices.Contains(attempt.Percept.SourceEvents, plan.Writer) {
				return Goal{}, errors.New("reservoirwork: final work did not consume the retained lawful note")
			}
		}
		all = all && body.TargetReached && body.LevelEffect != nil && body.NoteEffect != nil
		goal.Members = append(goal.Members, body)
	}
	if all {
		goal.State = "complete"
		goal.Reason = "both actual reservoirs reached the sealed target through acknowledged granted work"
	} else {
		goal.Reason = "the fixed paired objective remains incomplete"
	}
	if !goal.InFlight {
		available := min(goal.ConfiguredRemaining, goal.RemainingWorldSlots)
		if view.Services == nil || goal.ProviderCharged > goal.ProviderEntryLimit {
			available = 0
		} else {
			available = min(available, int((goal.ProviderEntryLimit-goal.ProviderCharged)/uint64(len(state.Config.Residents))))
		}
		feasible := goal.RemainingPairedPhases <= available
		goal.FreshWorkFeasible = &feasible
		if !feasible {
			goal.Reason = "incomplete: the finite world/configuration/service envelope cannot reach both targets"
		}
	}
	return goal, nil
}

// replay validates original order before making owned drafts. Position zero is
// used only for reinscription, and the complete reconstructed bytes must agree.
func (binding *Binding) replay(history []chronos.AionDecree) (*kernel.Runtime, error) {
	raw, err := spec.CanonicalBytes(history)
	if err != nil {
		return nil, err
	}
	var owned []chronos.AionDecree
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&owned); err != nil {
		return nil, err
	}
	ledger := chronos.NewLedger()
	for i, deed := range owned {
		position := spec.LedgerPosition(i + 1)
		if deed.Event.LedgerPosition != position || (deed.Checkpoint != nil && deed.Checkpoint.LedgerPosition != position) {
			return nil, errors.New("reservoirwork: captured history positions are not sequential")
		}
		deed.Event.LedgerPosition = 0
		if deed.Checkpoint != nil {
			checkpoint := *deed.Checkpoint
			checkpoint.LedgerPosition = 0
			deed.Checkpoint = &checkpoint
		}
		got, err := ledger.InscribeDeed(deed)
		if err != nil {
			return nil, err
		}
		if got != position {
			return nil, errors.New("reservoirwork: reinscription position differs")
		}
	}
	if !equal(ledger.DeedsFrom(0), history) {
		return nil, errors.New("reservoirwork: full reconstructed history differs")
	}
	return binding.hosted.ResumeRuntime(binding.config.RunID, binding.config.GenesisSelf, ledger)
}

func number(value any, result *int64) error {
	raw, err := spec.CanonicalBytes(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

// Paired phases act on both bodies. Wait allows the shorter path to remain at
// target while the longer path finishes, so the pair needs max, never sum.
func distance(start, target, capacity int64) int {
	if start < 0 || start > capacity {
		return -1
	}
	queue := []int64{start}
	seen := map[int64]int{start: 0}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if current == target {
			return seen[current]
		}
		for _, next := range []int64{current + 3, current - 2} {
			if next >= 0 && next <= capacity {
				if _, ok := seen[next]; !ok {
					seen[next] = seen[current] + 1
					queue = append(queue, next)
				}
			}
		}
	}
	return -1
}

func effect(state supervision.State, history []chronos.AionDecree, member spec.Incarnation, fact genesis.Fact, path string, content bool) (*EffectWitness, resident.Record, error) {
	stage := "writer"
	fail := func() (*EffectWitness, resident.Record, error) {
		return nil, resident.Record{}, fmt.Errorf("reservoirwork: lawful %s proof missing for %s", stage, path)
	}
	var writer, cause *chronos.AionDecree
	for i := range history {
		if history[i].Event.EventID == fact.Writer {
			writer = &history[i]
			break
		}
	}
	if writer == nil || writer.Event.Type != "granted" || writer.Event.Origin != spec.OriginResidentWill || !slices.Contains(writer.Wrote, path) {
		return fail()
	}
	stage = "cause"
	for i := range history {
		if history[i].Event.EventID == writer.Cause {
			cause = &history[i]
			break
		}
	}
	if cause == nil || cause.Event.Type != "prayer.resident-will" || cause.Event.LedgerPosition >= writer.Event.LedgerPosition {
		return fail()
	}
	stage = "payload correspondence"
	var payload struct {
		Prayer spec.Prayer                `json:"prayer"`
		Law    spec.LawID                 `json:"law_id"`
		Writes map[string]json.RawMessage `json:"writes"`
	}
	var caused struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if json.Unmarshal(writer.Event.Payload, &payload) != nil || json.Unmarshal(cause.Event.Payload, &caused) != nil || !equal(payload.Prayer, caused.Prayer) || !equal(payload.Writes[path], fact.Value) {
		return fail()
	}
	prayer := payload.Prayer
	stage = "resident standing"
	if prayer.SelfID == nil || prayer.IncarnationID == nil || prayer.MindEpochID == nil || *prayer.SelfID != member.SelfID || *prayer.IncarnationID != member.IncarnationID || *prayer.MindEpochID != member.MindEpochID {
		return fail()
	}
	stage = "law"
	if content {
		if prayer.VerbID != verbReportNote || payload.Law != lawReportNote {
			return fail()
		}
	} else if !(prayer.VerbID == life.VerbFill && payload.Law == life.LawFill || prayer.VerbID == life.VerbDrain && payload.Law == life.LawDrain) {
		return fail()
	}
	stage = "saved proposal"
	for _, phase := range state.Phases {
		if phase.Status != supervision.PhaseComplete || phase.Completion == nil || phase.Hold != nil {
			continue
		}
		for _, attempt := range phase.Attempts {
			if attempt.Request.PrayerID != prayer.IntentID || attempt.Proposal == nil {
				continue
			}
			var proposed spec.Prayer
			if json.Unmarshal(attempt.Proposal.Prayer, &proposed) != nil || !equal(proposed, prayer) {
				continue
			}
			stage = "phase outcome"
			found := false
			for _, outcome := range phase.Completion.Outcomes {
				if outcome.PrayerID == prayer.IntentID && outcome.EventID == writer.Event.EventID && outcome.CauseID == cause.Event.EventID && outcome.Type == "granted" {
					found = true
				}
			}
			if !found {
				return fail()
			}
			if content {
				stage = "generated content"
				var generated struct {
					Content string `json:"content"`
				}
				if phase.Plan.PhaseID != ContentPhase || phase.Plan.GrantID != "" || attempt.Request.Content == nil || json.Unmarshal(prayer.Payload, &generated) != nil || generated.Content != attempt.Answer || !equal(generated.Content, fact.Value) {
					return fail()
				}
			} else {
				stage = "grant"
				if attempt.Request.Content != nil || phase.Plan.GrantID == "" || state.WorkAuthority == nil {
					return fail()
				}
				matched := false
				for _, grant := range state.WorkAuthority.Grants {
					if grant.GrantID == phase.Plan.GrantID && grant.GrantDigest == phase.Plan.GrantDigest && phase.Plan.GrantPhase == 1 && grant.Request.PhaseAllowance == 1 {
						matched = true
					}
				}
				if !matched {
					return fail()
				}
			}
			return &EffectWitness{Writer: writer.Event.EventID, Cause: cause.Event.EventID, Verb: prayer.VerbID, Phase: phase.Plan.PhaseID, PlanDigest: phase.Plan.PlanDigest, Request: attempt.Request.RequestID, InputHash: attempt.InputHash, GrantID: phase.Plan.GrantID, GrantDigest: phase.Plan.GrantDigest}, attempt, nil
		}
	}
	return fail()
}
