package sensory

import (
	"context"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

// ChoiceCounts separates granted from refused activity per offered action, so
// a policy that survives by never acting cannot be confused with one that acts
// successfully.
type ChoiceCounts struct {
	RunGranted    int `json:"run_granted"`
	RunDenied     int `json:"run_denied"`
	TumbleGranted int `json:"tumble_granted"`
	TumbleDenied  int `json:"tumble_denied"`
	FeedGranted   int `json:"feed_granted"`
	FeedDenied    int `json:"feed_denied"`
	HoldGranted   int `json:"hold_granted"`
	HoldDenied    int `json:"hold_denied"`
}

// Summary is the predeclared measurement set. Displacement, approach, uptake,
// energy and survival are separate columns on purpose: a policy that merely
// slows down cannot borrow credit from one of the others.
type Summary struct {
	Body            BodyKind     `json:"body,omitempty"`
	Scenario        Scenario     `json:"scenario"`
	Policy          Policy       `json:"policy"`
	Sensor          SensorMode   `json:"sensor"`
	Motor           bool         `json:"motor"`
	Adaptation      bool         `json:"adaptation"`
	StartSite       int64        `json:"start_site"`
	FinalSite       int64        `json:"final_site"`
	NetDisplacement int64        `json:"net_displacement"`
	PathLength      int64        `json:"path_length"`
	StartDistance   int64        `json:"start_distance_to_substrate"`
	ClosestApproach int64        `json:"closest_approach_to_substrate"`
	Drawn           int64        `json:"substrate_drawn"`
	IntakeEnergy    int64        `json:"intake_energy"`
	FinalEnergy     int64        `json:"final_energy"`
	EnergyIntegral  int64        `json:"energy_integral"`
	MomentsSurvived int          `json:"moments_survived"`
	Collapsed       bool         `json:"collapsed"`
	Counts          ChoiceCounts `json:"counts"`
	DistinctSignals int          `json:"distinct_signals"`
	ProviderCalls   int          `json:"provider_calls"`
}

// Trial is one complete in-memory execution: the sealed inputs, the ordered
// permitted deliveries, the trace, the final world truth and the measurements.
type Trial struct {
	Config   Config         `json:"config"`
	Field    Field          `json:"field"`
	Percepts []spec.Percept `json:"-"`
	Actions  []string       `json:"actions"`
	Receipts []Receipt      `json:"-"`
	Memory   Memory         `json:"-"`
	State    State          `json:"state"`
	Summary  Summary        `json:"summary"`
}

// NewMemoryRuntime admits one sealed execution into a fresh, non-persistent
// runtime. It is the shared route for trials and for controlled variants.
func NewMemoryRuntime(execution Execution) (*kernel.Runtime, error) {
	scripture, err := execution.Scripture()
	if err != nil {
		return nil, err
	}
	aion, err := genesis.SummonRealm(scripture, execution.host)
	if err != nil {
		return nil, err
	}
	world, err := kernel.NewRuntime(aion, RunID, CellSelf, execution.bindings)
	if err != nil {
		return nil, err
	}
	if _, err = world.Begin(); err != nil {
		return nil, err
	}
	return world, nil
}

// revisionCheckpoint is the smallest honest Checkpoint: it enforces the same
// compare-and-replace discipline as the on-disk journal without a file.
type revisionCheckpoint struct {
	current  *resident.Record
	revision uint64
}

func (checkpoint *revisionCheckpoint) save(expected uint64, next resident.Record) error {
	if expected != checkpoint.revision || next.Revision != expected+1 {
		return fmt.Errorf("sensory: stale checkpoint has=%d expected=%d next=%d",
			checkpoint.revision, expected, next.Revision)
	}
	owned := next
	checkpoint.current, checkpoint.revision = &owned, next.Revision
	return nil
}

// Simulate runs one sealed execution to the moment budget on a fresh runtime.
// It uses the same resident attempt route, the same laws and the same
// deterministic oracle as the persistent command path.
func Simulate(ctx context.Context, execution Execution) (Trial, error) {
	return SimulatePrefix(ctx, execution, MomentBudget)
}

// SimulatePrefix runs exactly the requested number of moments, including zero
// for the initial facts. It never creates a persistent journal.
func SimulatePrefix(ctx context.Context, execution Execution, moments int) (Trial, error) {
	if moments < 0 || moments > MomentBudget {
		return Trial{}, fmt.Errorf("sensory: moment count %d outside 0..%d", moments, MomentBudget)
	}
	return simulate(ctx, execution, NewPolicyOracle(execution.config), nil, moments)
}

// SimulateScript runs a fixed action script instead of a policy. It exists so
// a test can pin world mechanics and delivery timing without a controller in
// the way.
func SimulateScript(ctx context.Context, execution Execution, script []string) (Trial, error) {
	return simulate(ctx, execution, nil, script, MomentBudget)
}

// CellRun owns the runtime, policy and private memory of a single in-memory
// cell. A writer and an independent replay each start their own at genesis.
type CellRun struct {
	execution Execution
	world     *kernel.Runtime
	provider  *PolicyOracle
	memory    Memory
	moment    spec.WorldMoment
}

// StartTrial prepares one policy-driven cell without a persistent journal.
func StartTrial(execution Execution) (*CellRun, error) {
	return startTrial(execution, NewPolicyOracle(execution.config))
}

func startTrial(execution Execution, provider *PolicyOracle) (*CellRun, error) {
	world, err := NewMemoryRuntime(execution)
	if err != nil {
		return nil, err
	}
	return &CellRun{execution: execution, world: world, provider: provider, memory: InitialMemory(execution.config)}, nil
}

// Advance runs only the next authorized moment. The owner must discard the
// cell if this step or its enclosing native commit fails.
func (run *CellRun) Advance(ctx context.Context, step int) (Receipt, error) {
	return run.advance(ctx, step, nil)
}

func simulate(ctx context.Context, execution Execution, provider *PolicyOracle, script []string, moments int) (Trial, error) {
	trial := Trial{Config: execution.config, Field: execution.field}
	run, err := startTrial(execution, provider)
	if err != nil {
		return trial, err
	}
	energyIntegral := int64(0)
	pathLength := int64(0)
	collapseAt := -1
	signals := map[int64]struct{}{}
	start, err := execution.Facts(run.world)
	if err != nil {
		return trial, err
	}
	closest := distanceToSubstrate(start.Site, execution.field)
	startDistance := closest

	for moment := spec.WorldMoment(0); moment < spec.WorldMoment(moments); moment++ {
		receipt, percept, err := run.execute(ctx, script, nil)
		if err != nil {
			return trial, err
		}
		after := receipt.World
		trial.Receipts = append(trial.Receipts, receipt)
		trial.Percepts = append(trial.Percepts, percept)
		trial.Actions = append(trial.Actions, receipt.Choice)
		trial.Summary.Counts.record(receipt.Choice, receipt.Outcome)
		signals[receipt.Sensed.Signal] = struct{}{}
		energyIntegral += after.Energy
		if receipt.Displacement < 0 {
			pathLength -= receipt.Displacement
		} else {
			pathLength += receipt.Displacement
		}
		if reach := distanceToSubstrate(after.Site, execution.field); reach < closest {
			closest = reach
		}
		if after.Collapsed != 0 && collapseAt < 0 {
			collapseAt = int(moment)
		}
	}

	final, err := execution.Facts(run.world)
	if err != nil {
		return trial, err
	}
	if err = final.ConservedForBody(execution.field, execution.config.Body); err != nil {
		return trial, err
	}
	trial.Memory, trial.State = run.memory, final
	trial.Memory.Actions = slices.Clip(trial.Memory.Actions)
	survived := moments
	if collapseAt >= 0 {
		survived = collapseAt
	}
	trial.Summary.Body = execution.config.Body
	trial.Summary.Scenario = execution.config.Scenario
	trial.Summary.Policy = execution.config.Policy
	trial.Summary.Sensor = execution.config.Sensor
	trial.Summary.Motor = execution.config.Motor
	trial.Summary.Adaptation = execution.config.Adaptation
	trial.Summary.StartSite = start.Site
	trial.Summary.FinalSite = final.Site
	trial.Summary.NetDisplacement = final.Site - start.Site
	trial.Summary.PathLength = pathLength
	trial.Summary.StartDistance = startDistance
	trial.Summary.ClosestApproach = closest
	trial.Summary.Drawn = final.Drawn
	trial.Summary.IntakeEnergy = final.Intake
	trial.Summary.FinalEnergy = final.Energy
	trial.Summary.EnergyIntegral = energyIntegral
	trial.Summary.MomentsSurvived = survived
	trial.Summary.Collapsed = final.Collapsed != 0
	trial.Summary.DistinctSignals = len(signals)
	if provider != nil {
		trial.Summary.ProviderCalls = provider.Calls()
	}
	return trial, nil
}

func (run *CellRun) prepare() (*resident.Attempt, error) {
	checkpoint := &revisionCheckpoint{}
	return resident.New(run.world, RequestFor(run.moment, run.memory), checkpoint.save)
}

// execute is the same delivery, resident attempt and adjudication for both
// the complete trial and an incremental writer. Only the trial measures the
// over-time summaries above.
func (run *CellRun) execute(ctx context.Context, script []string, local *ResidentAnswer) (Receipt, spec.Percept, error) {
	moment := run.moment
	attempt, err := run.prepare()
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	var answer oracle.Oracle = run.provider
	if local != nil {
		if err := local.check(attempt.Snapshot()); err != nil {
			return Receipt{}, spec.Percept{}, err
		}
		answer = localAnswerOracle{fixedAnswer{choice: local.Choice}}
	} else if run.provider == nil {
		if int(moment) >= len(script) {
			return Receipt{}, spec.Percept{}, fmt.Errorf("sensory: action script ends at moment %d", moment)
		}
		answer = fixedAnswer{choice: script[moment]}
	}
	if _, err = attempt.Propose(ctx, answer); err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	snapshot := attempt.Snapshot()
	sensed, err := SensedFromPercept(snapshot.Percept)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	before, err := run.execution.Facts(run.world)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	channel := kernel.NewSubmissionChannel(run.world)
	queued, err := attempt.Submit(ctx, channel)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	prayers := channel.Drain(moment)
	if len(prayers) != 1 {
		return Receipt{}, spec.Percept{}, fmt.Errorf("sensory: drained %d resident prayers", len(prayers))
	}
	deeds, err := run.world.ProcessMoment(moment, prayers)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	prayer, err := ProposalPrayer(queued.Record.Proposal)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	outcome, err := resident.OutcomeFor(deeds, prayer)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	after, err := run.execution.Facts(run.world)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	action, err := completedAction(run.memory, moment, queued.Record.Answer, outcome.Type, queued.Record)
	if err != nil {
		return Receipt{}, spec.Percept{}, err
	}
	receipt := MomentReceipt(moment, sensed, queued.Record.Answer, outcome, before, after)
	// Each action was detached when it entered this private run. Unlike
	// ApplyMemory, no earlier revision leaves the owner while it can advance.
	run.memory.Actions = append(run.memory.Actions, action)
	run.moment = moment + 1
	return receipt, snapshot.Percept, nil
}

func (counts *ChoiceCounts) record(choice, outcome string) {
	granted := outcome == "granted"
	switch choice {
	case ChoiceRun:
		if granted {
			counts.RunGranted++
		} else {
			counts.RunDenied++
		}
	case ChoiceTumble:
		if granted {
			counts.TumbleGranted++
		} else {
			counts.TumbleDenied++
		}
	case ChoiceFeed:
		if granted {
			counts.FeedGranted++
		} else {
			counts.FeedDenied++
		}
	case ChoiceHold:
		if granted {
			counts.HoldGranted++
		} else {
			counts.HoldDenied++
		}
	}
}

// distanceToSubstrate measures the lane separation to the nearest source that
// held substrate at genesis. It is a measurement over world truth, never an
// input to a controller.
func distanceToSubstrate(site int64, field Field) int64 {
	reach := int64(-1)
	consider := func(present bool, at int64) {
		if !present {
			return
		}
		separation := site - at
		if separation < 0 {
			separation = -separation
		}
		if reach < 0 || separation < reach {
			reach = separation
		}
	}
	consider(field.AlphaSubstrate > 0, field.AlphaSite)
	consider(field.BetaSubstrate > 0, field.BetaSite)
	if reach < 0 {
		return SiteMax + 1
	}
	return reach
}

// fixedAnswer replays one authored action without consulting any policy.
type fixedAnswer struct{ choice string }

func (fixedAnswer) Name() string                  { return "sensory-fixed-script" }
func (fixedAnswer) Awaken(context.Context) error  { return nil }
func (fixedAnswer) Silence(context.Context) error { return nil }
func (answer fixedAnswer) Commune(context.Context, *oracle.Petition) (*oracle.Revelation, error) {
	return &oracle.Revelation{Content: answer.choice}, nil
}
func (answer fixedAnswer) CommuneStream(ctx context.Context, petition *oracle.Petition) (<-chan oracle.Fragment, error) {
	stream := make(chan oracle.Fragment, 1)
	reply, err := answer.Commune(ctx, petition)
	if err != nil {
		stream <- oracle.Fragment{Err: err}
	} else {
		stream <- oracle.Fragment{Content: reply.Content, Done: true}
	}
	close(stream)
	return stream, nil
}
