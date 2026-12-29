package catchment

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// MemoryVersion is the catchment's authored memory format.
const MemoryVersion uint32 = 1

// Plan holds the executable declaration and shared moment rules.
// The author still owns journal creation, validation, and recovery.
type Plan struct {
	RunID    spec.RunID
	Bindings kernel.RuntimeBindings
	Host     genesis.HostRegistry

	experiment *ExperimentConfig
	realm      spec.Realm
	legacyRain func(spec.WorldMoment) bool
}

// DefaultPlan creates the original, non-experiment plan.
func DefaultPlan(raining func(spec.WorldMoment) bool) (Plan, error) {
	if raining == nil {
		raining = defaultRain
	}
	host, err := HostRegistry()
	if err != nil {
		return Plan{}, err
	}
	return Plan{realm: Realm(), RunID: RunID, Bindings: BindingsForRain(raining), Host: host, legacyRain: raining}, nil
}

// ExperimentPlan creates the fixed rain and policy plan.
func ExperimentPlan(config ExperimentConfig) (Plan, error) {
	realm, err := ExperimentRealm(config)
	if err != nil {
		return Plan{}, err
	}
	host, err := ExperimentHostRegistry()
	if err != nil {
		return Plan{}, err
	}
	owned := cloneConfig(config)
	return Plan{
		experiment: &owned, realm: realm, RunID: ExperimentRunID,
		Bindings: ExperimentBindings(), Host: host,
	}, nil
}

func cloneConfig(config ExperimentConfig) ExperimentConfig {
	config.RainMoments = append([]spec.WorldMoment(nil), config.RainMoments...)
	if config.Lesson != nil {
		lesson := *config.Lesson
		lesson.Witnesses = append([]collectWitness(nil), lesson.Witnesses...)
		lesson.OmittedCollects = slices.Clone(lesson.OmittedCollects)
		config.Lesson = &lesson
	}
	return config
}

// Config returns a copy of the sealed experiment configuration, or nil
// for the original non-experiment run.
func (plan Plan) Config() *ExperimentConfig {
	if plan.experiment == nil {
		return nil
	}
	config := cloneConfig(*plan.experiment)
	return &config
}

// Scripture renders the declaration for a new runtime or a legacy replay.
func (plan Plan) Scripture() ([]byte, error) { return Scripture(plan.realm) }

// InitialMemory starts the native resident journal at revision zero.
func (plan Plan) InitialMemory() Memory {
	memory := Memory{Version: MemoryVersion, Actions: []ActionMemory{}}
	if plan.experiment != nil {
		memory.Experiment = &ExperimentMemory{
			Policy: plan.experiment.Policy, ConfigSeal: plan.experiment.Seal, Lesson: plan.experiment.Lesson,
		}
	}
	return memory
}

// Request builds the sealed decision request for the next moment.
func (plan Plan) Request(moment spec.WorldMoment, memory Memory) resident.Request {
	if plan.experiment != nil {
		return RequestForExperiment(moment, memory)
	}
	return RequestFor(moment, memory)
}

// Provider supplies the authored deterministic policy for this plan.
func (plan Plan) Provider() *PolicyOracle {
	if plan.experiment != nil {
		return NewExperimentPolicyOracle(plan.experiment.Policy)
	}
	return NewPolicyOracle()
}

func (plan Plan) raining(moment spec.WorldMoment) bool {
	if plan.experiment != nil {
		return experimentRains(*plan.experiment, moment)
	}
	return plan.legacyRain(moment)
}

// ApplyMemory derives the next memory from the actual historic action.
func (plan Plan) ApplyMemory(memory Memory, moment spec.WorldMoment, choice, outcome string, record resident.Record, history []chronos.AionDecree) (Memory, error) {
	if plan.experiment != nil {
		return ApplyExperimentMemory(memory, moment, choice, outcome, record, history)
	}
	return ApplyMemory(memory, moment, choice, outcome, history)
}

type Receipt struct {
	Moment            spec.WorldMoment `json:"moment"`
	Proposed          string           `json:"proposed"`
	Outcome           string           `json:"outcome"`
	Reason            string           `json:"reason,omitempty"`
	Public            PublicState      `json:"public"`
	World             State            `json:"world"`
	Memory            MemorySummary    `json:"memory"`
	DriverConsumption int64            `json:"driver_consumption"`
	RainInput         int64            `json:"rain_input"`
	Overflow          int64            `json:"overflow"`
	Transfer          int64            `json:"transfer"`
}

type RunResult struct {
	ProviderCalls           int
	RestoredWithoutProvider bool
	Receipts                []Receipt
	Memory                  Memory
	State                   State
	History                 []chronos.AionDecree
	Intervention            *InterventionWitness `json:"intervention,omitempty"`
}

// ExperimentPrefix runs the original experiment in memory. The callback
// fulfills the attempt's checkpoint contract for this invocation only;
// callers that need a durable history store the resulting step themselves.
func ExperimentPrefix(ctx context.Context, config ExperimentConfig, moments int) (RunResult, error) {
	return ExperimentPrefixWithIntervention(ctx, config, moments, nil)
}

// ExperimentPrefixWithIntervention runs the same experiment with at most one
// external selection. The supplied intervention must occur inside this prefix.
func ExperimentPrefixWithIntervention(ctx context.Context, config ExperimentConfig, moments int, intervention *Intervention) (RunResult, error) {
	result, err := experimentPrefix(ctx, config, moments, intervention, false)
	return result.RunResult, err
}

// ExperimentStepIntent replays the prefix, then resolves the last step's
// proposal without submitting it or running the laws for that step.
func ExperimentStepIntent(ctx context.Context, config ExperimentConfig, step int, intervention *Intervention) (string, error) {
	if step < 1 {
		return "", errors.New("catchment: a step intent needs a positive step")
	}
	result, err := experimentPrefix(ctx, config, step, intervention, true)
	return result.pendingChoice, err
}

type experimentResult struct {
	RunResult
	pendingChoice string
}

func experimentPrefix(ctx context.Context, config ExperimentConfig, moments int, intervention *Intervention, resolveLast bool) (experimentResult, error) {
	var result experimentResult
	if moments < 0 || moments > MomentBudget {
		return result, fmt.Errorf("catchment: moment count %d outside 0..%d", moments, MomentBudget)
	}
	if intervention != nil {
		if err := intervention.validate(config, moments); err != nil {
			return result, err
		}
	}
	run, err := StartExperiment(config)
	if err != nil {
		return result, err
	}
	result.Memory = run.memory
	for step := 1; step <= moments; step++ {
		var input *Intervention
		if intervention != nil && intervention.Step == step {
			input = intervention
		}
		resolve := resolveLast && step == moments
		next, err := run.execute(ctx, input, nil, resolve)
		if err != nil {
			return result, err
		}
		if resolve {
			result.pendingChoice = next.choice
			return result, nil
		}
		if next.witness != nil {
			result.Intervention = next.witness
		}
		result.Receipts = append(result.Receipts, next.receipt)
		result.Memory = run.memory
	}
	result.ProviderCalls = run.provider.Calls()
	result.State, err = Facts(run.world)
	return result, err
}

// ExperimentRun owns one uninterrupted experiment's runtime, oracle and full
// resident memory. It is not a checkpoint and has only one caller at a time.
type ExperimentRun struct {
	plan       Plan
	world      *kernel.Runtime
	provider   *PolicyOracle
	memory     Memory
	moment     spec.WorldMoment
	intervened bool
}

// StartExperiment begins a new, fileless experiment at genesis.
func StartExperiment(config ExperimentConfig) (*ExperimentRun, error) {
	plan, err := ExperimentPlan(config)
	if err != nil {
		return nil, err
	}
	scripture, err := plan.Scripture()
	if err != nil {
		return nil, err
	}
	aion, err := genesis.SummonRealm(scripture, plan.Host)
	if err != nil {
		return nil, err
	}
	world, err := kernel.NewRuntime(aion, plan.RunID, KeeperSelf, plan.Bindings)
	if err != nil {
		return nil, err
	}
	if _, err := world.Begin(); err != nil {
		return nil, err
	}
	return &ExperimentRun{plan: plan, world: world, provider: plan.Provider(), memory: plan.InitialMemory()}, nil
}

// Advance inscribes the next moment. Only this step's external input, if any,
// is submitted; an earlier intervention is already in the resident's memory.
// The owner must discard the run if the step or its surrounding commit fails.
func (run *ExperimentRun) Advance(ctx context.Context, step int, input *Intervention) (Receipt, *InterventionWitness, error) {
	return run.advance(ctx, step, input, nil)
}

// State returns the current physical facts, not a restorable snapshot.
func (run *ExperimentRun) State() (State, error) { return Facts(run.world) }

// StepIntent resolves the next policy or research proposal without moving the world.
func (run *ExperimentRun) StepIntent(ctx context.Context, step int, input *Intervention) (string, error) {
	if err := run.validateStep(step, input); err != nil {
		return "", err
	}
	next, err := run.execute(ctx, input, nil, true)
	return next.choice, err
}

func (run *ExperimentRun) validateStep(step int, input *Intervention) error {
	if step != int(run.moment)+1 || step > MomentBudget {
		return fmt.Errorf("catchment: cannot advance experiment to step %d from step %d", step, run.moment)
	}
	if input == nil {
		return nil
	}
	if run.intervened {
		return errors.New("catchment: research input is single-use")
	}
	if err := input.validate(*run.plan.experiment, step); err != nil {
		return err
	}
	if input.Step != step {
		return fmt.Errorf("catchment: intervention names step %d, not absolute step %d", input.Step, step)
	}
	return nil
}

func (run *ExperimentRun) advance(ctx context.Context, step int, input *Intervention, answer *ResidentAnswer) (Receipt, *InterventionWitness, error) {
	if err := run.validateStep(step, input); err != nil {
		return Receipt{}, nil, err
	}
	next, err := run.execute(ctx, input, answer, false)
	if err != nil {
		return Receipt{}, nil, err
	}
	// Summary owns its action slice, but its percepts still belong to the
	// live memory. Keep those out of the writer's public result.
	for i, action := range next.receipt.Memory.Experiment.Actions {
		if action.Percept != nil {
			percept := *action.Percept
			percept.SourceEvents = slices.Clone(percept.SourceEvents)
			percept.Observation = bytes.Clone(percept.Observation)
			next.receipt.Memory.Experiment.Actions[i].Percept = &percept
		}
	}
	return next.receipt, next.witness, nil
}

type experimentMoment struct {
	choice  string
	receipt Receipt
	witness *InterventionWitness
}

func (run *ExperimentRun) execute(ctx context.Context, input *Intervention, answer *ResidentAnswer, resolveOnly bool) (experimentMoment, error) {
	moment := run.moment
	request := run.plan.Request(moment, run.memory)
	attempt, err := newPrefixAttempt(run.world, request, moment)
	if err != nil {
		return experimentMoment{}, err
	}
	var witness *InterventionWitness
	if answer != nil {
		if err := answer.propose(ctx, attempt); err != nil {
			return experimentMoment{}, err
		}
	} else {
		original, err := attempt.Propose(ctx, run.provider)
		if err != nil {
			return experimentMoment{}, err
		}
		if input != nil {
			attempt, witness, err = input.propose(ctx, run.world, request, original.Record)
			if err != nil {
				return experimentMoment{}, err
			}
		}
	}
	if resolveOnly {
		return experimentMoment{choice: attempt.Snapshot().Answer}, nil
	}
	receipt, memory, err := run.plan.commitAttempt(ctx, run.world, attempt, run.memory, moment, freshExperimentHistory)
	if err != nil {
		return experimentMoment{}, err
	}
	if witness != nil {
		witness.Outcome, witness.Reason = receipt.Outcome, receipt.Reason
		run.intervened = true
	}
	run.memory, run.moment = memory, moment+1
	return experimentMoment{receipt: receipt, witness: witness}, nil
}

// Each attempt owns its own ephemeral checkpoint. Even at the same moment,
// a research selection never advances or overwrites the policy's attempt.
func newPrefixAttempt(world *kernel.Runtime, request resident.Request, moment spec.WorldMoment) (*resident.Attempt, error) {
	var revision uint64
	return resident.New(world, request, func(expected uint64, record resident.Record) error {
		if revision != expected || record.Revision != expected+1 {
			return fmt.Errorf("catchment: stale memory attempt at moment %d", moment)
		}
		revision = record.Revision
		return nil
	})
}

type attemptHistoryMode uint8

const (
	fullAttemptHistory attemptHistoryMode = iota
	freshExperimentHistory
)

// CommitAttempt uses full history to adjudicate and remember an attempt on a
// caller-supplied runtime, including the legacy journal path.
func (plan Plan) CommitAttempt(ctx context.Context, world *kernel.Runtime, attempt *resident.Attempt, memory Memory, moment spec.WorldMoment) (Receipt, Memory, error) {
	return plan.commitAttempt(ctx, world, attempt, memory, moment, fullAttemptHistory)
}

func (plan Plan) commitAttempt(ctx context.Context, world *kernel.Runtime, attempt *resident.Attempt, memory Memory, moment spec.WorldMoment, historyMode attemptHistoryMode) (Receipt, Memory, error) {
	before, readErr := Facts(world)
	if readErr != nil {
		return Receipt{}, memory, readErr
	}
	channel := kernel.NewSubmissionChannel(world)
	queued, submitErr := attempt.Submit(ctx, channel)
	if submitErr != nil {
		return Receipt{}, memory, submitErr
	}
	if queued.Status != resident.StatusSubmitted || queued.Record.Receipt == nil {
		return Receipt{}, memory, errors.New("catchment: submission was not durably acknowledged")
	}
	prayers := channel.Drain(moment)
	if len(prayers) != 1 {
		return Receipt{}, memory, fmt.Errorf("catchment: drained %d resident prayers", len(prayers))
	}
	deeds, err := world.ProcessMoment(moment, prayers)
	if err != nil {
		return Receipt{}, memory, err
	}
	prayer, err := ProposalPrayer(queued.Record.Proposal)
	if err != nil {
		return Receipt{}, memory, err
	}
	// Only the fresh, sequential ExperimentRun has no earlier resident deeds
	// at this moment. A caller-supplied runtime still needs the full check.
	fullHistory := historyMode != freshExperimentHistory
	if fullHistory {
		deeds = world.History()
	}
	outcome, err := resident.OutcomeFor(deeds, prayer)
	if err != nil {
		return Receipt{}, memory, err
	}
	after, err := Facts(world)
	if err != nil {
		return Receipt{}, memory, err
	}
	var memoryHistory []chronos.AionDecree
	// A granted inspection can use a percept delivered before this moment.
	if fullHistory || (queued.Record.Answer == "inspect" && outcome.Type == "granted") {
		memoryHistory = world.History()
	}
	memory, err = plan.ApplyMemory(memory, moment, queued.Record.Answer, outcome.Type, queued.Record, memoryHistory)
	if err != nil {
		return Receipt{}, memory, err
	}
	return receiptFor(moment, queued.Record.Answer, outcome.Type, outcome.Reason, before, after, memory, plan.raining(moment)), memory, nil
}

func receiptFor(moment spec.WorldMoment, choice, outcome, reason string, before, after State, memory Memory, raining bool) Receipt {
	consumption := int64(0)
	if before.Reserve > 0 {
		consumption = 1
	}
	rain := int64(0)
	if raining {
		rain = RainClear
		if before.Obstruction != 0 {
			rain = RainObstructed
		}
	}
	overflow := before.Store + rain - StoreCap
	if overflow < 0 {
		overflow = 0
	}
	transfer := int64(0)
	if choice == "collect" && outcome == "granted" {
		transfer = CollectAmount
	}
	return Receipt{
		Moment:   moment,
		Proposed: choice,
		Outcome:  outcome,
		Reason:   reason,
		Public: PublicState{
			Reserve: after.Reserve,
			Effort:  after.Effort,
			Reading: after.Reading,
		},
		World:             after,
		Memory:            memory.Summary(),
		DriverConsumption: consumption,
		RainInput:         rain,
		Overflow:          overflow,
		Transfer:          transfer,
	}
}
