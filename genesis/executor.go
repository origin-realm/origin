package genesis

// This file executes declared law without holding authority to commit it.
// The executor computes an owned transaction; kernel decides whether that
// transaction is carved and only the kernel may apply it to canonical state.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/origin-realm/origin/proto/spec"
)

// DenialReason is one of the fixed refusal codes for law execution.
type DenialReason string

const (
	DenialPreconditionUnsatisfied DenialReason = "precondition-unsatisfied"
	DenialInvariantViolation      DenialReason = "invariant-violation"
	DenialUnboundRead             DenialReason = "unbound-read"
	DenialUnsupportedEffect       DenialReason = "unsupported-effect"
	DenialOriginNotExecutable     DenialReason = "origin-not-executable"
	DenialUndeclaredTransition    DenialReason = "undeclared-transition"
)

// Sanctify refuses a denial reason the covenant does not name.
func (r DenialReason) Sanctify() error {
	switch r {
	case DenialPreconditionUnsatisfied, DenialInvariantViolation, DenialUnboundRead,
		DenialUnsupportedEffect, DenialOriginNotExecutable, DenialUndeclaredTransition:
		return nil
	default:
		return fmt.Errorf("executor: unknown denial reason %q", r)
	}
}

// ErrLawImplementation marks a failure inside a selected law implementation.
// The kernel classifies such a failure as an implementation defect — the
// world declared the law and the implementation broke while executing it —
// and carves an error event for it rather than a denial.
var ErrLawImplementation = errors.New("executor: law implementation failed")

// ExecutionRefusal lets an exact law implementation refuse through the same
// closed vocabulary as the declaration evaluator.
type ExecutionRefusal struct {
	Reason DenialReason
	Guard  string
}

func (r ExecutionRefusal) Error() string {
	return fmt.Sprintf("executor: %s refuses %s", r.Guard, r.Reason)
}

// Refuse constructs a typed implementation refusal. The guard names the
// declared condition that rejected the attempt.
func Refuse(reason DenialReason, guard string) error {
	return ExecutionRefusal{Reason: reason, Guard: guard}
}

// SubjectBinding is the executing view of one resident: a genesis-declared
// standing or an admitted traveler. The binding grants no authority; it names
// the incarnation the runtime executes for and the continuity root its lease
// answers to.
type SubjectBinding struct {
	SelfID         spec.SelfID
	IncarnationID  spec.IncarnationID
	MindEpochID    spec.MindEpochID
	EntityID       spec.EntityID
	ProfileID      spec.ProfileID
	ContinuityRoot spec.ContinuityRoot
}

// ResolvedFact carries the concrete canonical address behind a declared role,
// together with the immutable fact read there.
type ResolvedFact struct {
	Path string
	Fact Fact
}

// ExecutionState is the executor's read-only view of authority. ResolveWrite
// maps a logical role address to its concrete canonical address, and Validate
// proves a prospective value without committing it.
type ExecutionState interface {
	ResolveRead(path string) (ResolvedFact, error)
	ResolveWrite(path string) (string, error)
	Validate(path string, value any) error
}

// LawInvocation is the complete deterministic input to one pinned
// implementation. Reads contains every declared law read as an owned value.
type LawInvocation struct {
	Prayer  spec.Prayer
	Law     spec.LawDeclaration
	Subject SubjectBinding
	Profile spec.GazeProfile
	Moment  spec.WorldMoment
	Reads   map[string]any
	Entropy map[spec.StreamID]int64
}

// ReadWriters is an opt-in snapshot of declared author reads, not the
// executor, the state or a way to query arbitrary source addresses.
type ReadWriters struct{ entries []lawReadWriter }

type lawReadWriter struct {
	declared string
	writer   spec.EventID
}

// ReadWriter returns the writer of the exact fact resolved for a declared
// read, by its original spelling. The bool indicates membership, not a
// nonempty writer or delivery to any particular resident. This is a snapshot,
// not access to execution state; editing Law or Reads cannot expand it.
func (v ReadWriters) ReadWriter(path string) (spec.EventID, bool) {
	for _, read := range v.entries {
		if read.declared == path {
			return read.writer, true
		}
	}
	return "", false
}

// LawImplementationResult answers implementation-valued effects by their
// declared effect path. One invocation may answer several effects.
type LawImplementationResult struct {
	Values map[string]any
}

// LawImplementation is a deterministic, exact implementation binding.
type LawImplementation func(LawInvocation) (LawImplementationResult, error)

// WithReadWriters opts this binding into writer evidence without changing
// the value or layout of LawInvocation for existing implementations.
// It is a binding adapter, not a callable stand-in: only Execute can supply
// the actual resolution. Calling the adapter alone returns an error.
func WithReadWriters(apply func(LawInvocation, ReadWriters) (LawImplementationResult, error)) LawImplementation {
	if apply == nil {
		return nil
	}
	binding := &readWriterBinding{apply: apply}
	return func(LawInvocation) (LawImplementationResult, error) {
		return LawImplementationResult{}, binding
	}
}

// The original function ABI has a result and an error channel. The adapter
// requests dispatch through an exact private type, carrying only code. It
// never retains an invocation or transports evidence from another call.
type readWriterBinding struct {
	apply func(LawInvocation, ReadWriters) (LawImplementationResult, error)
}

func (*readWriterBinding) Error() string { return "executor: law requires declared read writers" }

// ExecutorResult is a prospective adjudication. A denied result has no writes
// and carries no entropy, but retains every read that actually decided it.
type ExecutorResult struct {
	Prayer spec.Prayer
	Law    spec.LawDeclaration
	Reads  []ResolvedFact
	Writes map[string]any
	Lots   []spec.Lot
	Denied DenialReason
}

// Granted reports whether the declaration admitted the transaction.
func (r ExecutorResult) Granted() bool { return r.Denied == "" }

// Executor binds verbs and laws to exact callable implementations.
type Executor struct {
	uninhabited     bool
	verbs           map[spec.VerbID]spec.VerbDeclaration
	laws            map[spec.LawID]spec.LawDeclaration
	profiles        map[spec.ProfileID]spec.GazeProfile
	implementations map[string]LawImplementation
	transitions     []spec.LifeTransition
	// rulebook is the name the summoned world declared. Omission stays
	// empty; recovery maps that emptiness. This executor does not name a book.
	rulebook string
	values   spec.ValueContext
	catalog  spec.SemanticFieldCatalog
	// declaresNoEntry is the world's own word that nobody arrives. A
	// boundary prayer is then refused here, before the kernel is asked.
	declaresNoEntry bool
	// The sealed declaration, never a deed or caller option, selects the
	// prospective guard-evidence rule.
	completeLifecycleGuardReads bool
}

// NewExecutor binds every selected law to one callable implementation. A
// structural host registration is necessary at summoning; this callable
// binding is necessary before the law may execute.
func NewExecutor(realm *SummonedRealm, implementations map[string]LawImplementation) (*Executor, error) {
	if realm == nil {
		return nil, errors.New("executor: no summoned realm")
	}
	declared := realm.Realm()
	executor := &Executor{
		uninhabited:                 len(declared.Genesis.Residents) == 0,
		verbs:                       make(map[spec.VerbID]spec.VerbDeclaration, len(declared.Verbs.Verbs)),
		laws:                        make(map[spec.LawID]spec.LawDeclaration, len(declared.Laws.Laws)),
		profiles:                    make(map[spec.ProfileID]spec.GazeProfile, len(declared.Observation.Profiles)),
		implementations:             make(map[string]LawImplementation, len(implementations)),
		rulebook:                    declared.Identity.Rulebook,
		values:                      realm.Values(),
		catalog:                     realm.Catalog(),
		declaresNoEntry:             declared.Boundary.DeclaresNoEntry(),
		completeLifecycleGuardReads: declared.Identity.ProtocolVersion == spec.ProtocolVersionLifecycleGuardReads,
	}
	for _, verb := range declared.Verbs.Verbs {
		executor.verbs[verb.VerbID] = verb
	}
	for _, law := range declared.Laws.Laws {
		executor.laws[law.LawID] = law
		implementation, installed := implementations[law.Implementation]
		if !installed || implementation == nil {
			return nil, fmt.Errorf("executor: law %q has no callable implementation %q",
				law.LawID, law.Implementation)
		}
		executor.implementations[law.Implementation] = implementation
	}
	for _, profile := range declared.Observation.Profiles {
		executor.profiles[profile.ProfileID] = profile
	}
	executor.transitions = append([]spec.LifeTransition(nil), declared.Lifecycle.Transitions...)
	return executor, nil
}

// ValidatePrayer refuses malformed or undeclared input before authority begins
// an ordered transition.
func (e *Executor) ValidatePrayer(
	prayer spec.Prayer,
	subject SubjectBinding,
	moment spec.WorldMoment,
) error {
	if err := e.ValidatePrayerShape(prayer, moment); err != nil {
		return err
	}
	if prayer.Origin != spec.OriginWorldDriver && prayer.Origin != spec.OriginResidentWill {
		return nil
	}
	if _, known := e.profiles[subject.ProfileID]; !known && !(e.uninhabited && prayer.Origin == spec.OriginWorldDriver && subject == (SubjectBinding{})) {
		return fmt.Errorf("executor: resident names undeclared profile %q", subject.ProfileID)
	}
	if prayer.Origin == spec.OriginResidentWill &&
		(prayer.SelfID == nil || prayer.IncarnationID == nil || prayer.MindEpochID == nil ||
			*prayer.SelfID != subject.SelfID || *prayer.IncarnationID != subject.IncarnationID ||
			*prayer.MindEpochID != subject.MindEpochID) {
		return fmt.Errorf("executor: prayer %s does not name the executing resident standing", prayer.IntentID)
	}
	return nil
}

// ValidatePrayerShape checks the prayer and summoned declarations without
// consulting world state or granting standing to a submitted subject.
func (e *Executor) ValidatePrayerShape(prayer spec.Prayer, moment spec.WorldMoment) error {
	if err := prayer.Sanctify(); err != nil {
		return fmt.Errorf("executor: malformed prayer: %w", err)
	}
	if prayer.RequestedAt != moment {
		return fmt.Errorf("executor: prayer %s requests moment %d while moment %d resolves",
			prayer.IntentID, prayer.RequestedAt, moment)
	}
	if prayer.Origin == spec.OriginBoundary {
		if e.declaresNoEntry {
			return fmt.Errorf("executor: a world that declared entry %q has no boundary prayer to validate", spec.EntryNone)
		}
		// A boundary prayer is governed by the aion's admission edict, not by
		// a declared verb; the kernel adjudicates its payload directly.
		return nil
	}
	verb, declared := e.verbs[prayer.VerbID]
	if !declared {
		return fmt.Errorf("executor: prayer %s names undeclared verb %q", prayer.IntentID, prayer.VerbID)
	}
	if _, declared := e.laws[verb.GoverningLaw]; !declared {
		return fmt.Errorf("executor: verb %q has no declared law", verb.VerbID)
	}
	if err := validatePrayerArgumentsIn(prayer, verb, e.rulebook, e.values); err != nil {
		return err
	}
	if prayer.Origin != spec.OriginWorldDriver && prayer.Origin != spec.OriginResidentWill {
		return nil
	}
	if !containsOrigin(verb.Origins, prayer.Origin) {
		return fmt.Errorf("executor: verb %q forbids origin %q", verb.VerbID, prayer.Origin)
	}
	return nil
}

// Execute evaluates one Prayer against the declared law and returns a
// transaction that has not been committed. Scripture may declare remove,
// but execution refuses it until canonical state supports removal.
func (e *Executor) Execute(
	prayer spec.Prayer,
	subject SubjectBinding,
	moment spec.WorldMoment,
	state ExecutionState,
	lots []spec.Lot,
) (ExecutorResult, error) {
	if state == nil {
		return ExecutorResult{}, errors.New("executor: no authoritative reader")
	}
	if err := prayer.Sanctify(); err != nil {
		return ExecutorResult{}, fmt.Errorf("executor: malformed prayer: %w", err)
	}
	verb, declared := e.verbs[prayer.VerbID]
	if !declared {
		return ExecutorResult{}, fmt.Errorf("executor: prayer %s names undeclared verb %q",
			prayer.IntentID, prayer.VerbID)
	}
	law, declared := e.laws[verb.GoverningLaw]
	if !declared {
		return ExecutorResult{}, fmt.Errorf("executor: verb %q has no declared law", verb.VerbID)
	}
	law = cloneExecutionLaw(law)
	result := ExecutorResult{Prayer: prayer.Clone(), Law: law}
	if prayer.RequestedAt != moment {
		return ExecutorResult{}, fmt.Errorf("executor: prayer %s requests moment %d while moment %d resolves",
			prayer.IntentID, prayer.RequestedAt, moment)
	}
	if err := validatePrayerArgumentsIn(prayer, verb, e.rulebook, e.values); err != nil {
		return ExecutorResult{}, err
	}
	if prayer.Origin != spec.OriginWorldDriver && prayer.Origin != spec.OriginResidentWill {
		result.Denied = DenialOriginNotExecutable
		return result, nil
	}
	if !containsOrigin(verb.Origins, prayer.Origin) {
		return ExecutorResult{}, fmt.Errorf("executor: verb %q forbids origin %q", verb.VerbID, prayer.Origin)
	}
	if prayer.Origin == spec.OriginResidentWill {
		if prayer.SelfID == nil || prayer.IncarnationID == nil || prayer.MindEpochID == nil ||
			*prayer.SelfID != subject.SelfID || *prayer.IncarnationID != subject.IncarnationID ||
			*prayer.MindEpochID != subject.MindEpochID {
			return ExecutorResult{}, fmt.Errorf("executor: prayer %s does not name the executing resident standing",
				prayer.IntentID)
		}
	}
	for _, effect := range law.Effects {
		if effect.Op == "remove" {
			result.Denied = DenialUnsupportedEffect
			return result, nil
		}
	}

	tracker := newReadTracker(state)
	precondition, err := evaluateClause(law.Precondition, tracker.read, e.rulebook)
	if err != nil {
		if errors.Is(err, ErrNoSuchFact) {
			result.Reads = tracker.ordered()
			result.Denied = DenialUnboundRead
			return result, nil
		}
		return ExecutorResult{}, fmt.Errorf("executor: law %q precondition: %w", law.LawID, err)
	}
	if !precondition {
		result.Reads = tracker.ordered()
		result.Denied = DenialPreconditionUnsatisfied
		return result, nil
	}

	// A selected implementation receives every read its declaration claims.
	// This makes the declaration executable rather than parsed-but-inert and
	// makes its entire causal surface visible to the kernel.
	readValues := make(map[string]any, len(law.Reads))
	for _, path := range law.Reads {
		value, err := tracker.read(path)
		if err != nil {
			if errors.Is(err, ErrNoSuchFact) {
				result.Reads = tracker.ordered()
				result.Denied = DenialUnboundRead
				return result, nil
			}
			return ExecutorResult{}, fmt.Errorf("executor: law %q reads %q: %w", law.LawID, path, err)
		}
		owned, err := spec.CanonicalValue(value)
		if err != nil {
			return ExecutorResult{}, fmt.Errorf("executor: law %q read %q cannot be owned: %w", law.LawID, path, err)
		}
		readValues[path] = owned
	}

	profile, known := e.profiles[subject.ProfileID]
	if !known && !(e.uninhabited && prayer.Origin == spec.OriginWorldDriver && subject == (SubjectBinding{})) {
		return ExecutorResult{}, fmt.Errorf("executor: resident names undeclared profile %q", subject.ProfileID)
	}
	profile = cloneExecutionProfile(profile)
	entropyValues := make(map[spec.StreamID]int64, len(lots))
	for _, lot := range lots {
		if err := lot.Sanctify(); err != nil {
			return ExecutorResult{}, fmt.Errorf("executor: offered lot is invalid: %w", err)
		}
		if _, repeated := entropyValues[lot.Request.StreamID]; repeated {
			return ExecutorResult{}, fmt.Errorf("executor: deed was offered two lots from stream %q",
				lot.Request.StreamID)
		}
		entropyValues[lot.Request.StreamID] = lot.Result
	}
	implementation := e.implementations[law.Implementation]
	invocationEntropy := make(map[spec.StreamID]int64, len(entropyValues))
	for stream, value := range entropyValues {
		invocationEntropy[stream] = value
	}
	implemented, err := implementation(LawInvocation{
		Prayer: prayer.Clone(), Law: cloneExecutionLaw(law), Subject: subject,
		Profile: cloneExecutionProfile(profile),
		Moment:  moment, Reads: readValues, Entropy: invocationEntropy,
	})
	if binding, ok := err.(*readWriterBinding); ok {
		if binding == nil || binding.apply == nil || implemented.Values != nil {
			return ExecutorResult{}, errors.New("executor: invalid writer-aware binding")
		}
		// Dispatch once. An outer wrapper may have retained or mutated its
		// owned arguments. Rebuild the invocation from the original inputs;
		// expose neither those aliases nor precondition-only reads.
		reads := make(map[string]any, len(law.Reads))
		writers := make([]lawReadWriter, len(law.Reads))
		for i, path := range law.Reads {
			held, found := tracker.byPath[path]
			if !found {
				return ExecutorResult{}, fmt.Errorf("executor: unresolved declared read %q", path)
			}
			owned, copyErr := spec.CanonicalValue(held.Fact.Value)
			if copyErr != nil {
				return ExecutorResult{}, copyErr
			}
			reads[path] = owned
			writers[i] = lawReadWriter{declared: path, writer: held.Fact.Writer}
		}
		lots := make(map[spec.StreamID]int64, len(entropyValues))
		for stream, value := range entropyValues {
			lots[stream] = value
		}
		implemented, err = binding.apply(LawInvocation{
			Prayer: prayer.Clone(), Law: cloneExecutionLaw(law), Subject: subject,
			Profile: cloneExecutionProfile(profile), Moment: moment, Reads: reads, Entropy: lots,
		}, ReadWriters{entries: writers})
	}
	if err != nil {
		var refusal ExecutionRefusal
		if errors.As(err, &refusal) {
			if sanctifyErr := refusal.Reason.Sanctify(); sanctifyErr != nil {
				return ExecutorResult{}, sanctifyErr
			}
			result.Reads = tracker.ordered()
			result.Denied = refusal.Reason
			return result, nil
		}
		return ExecutorResult{}, fmt.Errorf("%w: implementation %q failed: %v", ErrLawImplementation, law.Implementation, err)
	}
	implementationValues, err := ownFieldValues(implemented.Values, e.catalog, false)
	if err != nil {
		return ExecutorResult{}, fmt.Errorf("executor: implementation %q returned unowned values: %w",
			law.Implementation, err)
	}

	writes := make(map[string]any, len(law.Effects))
	for _, effect := range law.Effects {
		path, err := state.ResolveWrite(effect.Path)
		if err != nil {
			return ExecutorResult{}, fmt.Errorf("executor: law %q effect path %q is unbound: %w",
				law.LawID, effect.Path, err)
		}
		value, err := e.effectValue(effect, law, prayer, profile, entropyValues, implementationValues)
		if err != nil {
			// A failure the resident's own input caused is adjudicated as
			// a denial, never as an error: a submission may be refused,
			// but it may not seal the run.
			if errors.Is(err, errResidentValue) {
				result.Reads = tracker.ordered()
				result.Denied = DenialInvariantViolation
				return result, nil
			}
			return ExecutorResult{}, err
		}
		if effect.Op == "add" {
			current, err := tracker.read(effect.Path)
			if err != nil {
				if errors.Is(err, ErrNoSuchFact) {
					result.Reads = tracker.ordered()
					result.Denied = DenialUnboundRead
					return result, nil
				}
				return ExecutorResult{}, err
			}
			left, leftOK := asInt64(current)
			right, rightOK := asInt64(value)
			if !leftOK {
				return ExecutorResult{}, fmt.Errorf("executor: law %q add effect on %q reads a non-integer world",
					law.LawID, effect.Path)
			}
			if !rightOK {
				result.Reads = tracker.ordered()
				result.Denied = DenialInvariantViolation
				return result, nil
			}
			if (right > 0 && left > math.MaxInt64-right) || (right < 0 && left < math.MinInt64-right) {
				result.Reads = tracker.ordered()
				result.Denied = DenialInvariantViolation
				return result, nil
			}
			value = left + right
		}
		if effect.Op == "decrement" {
			// Subtract the declared amount from the current value and clamp at zero.
			// Clamp only after checking the arithmetic: integer underflow is an
			// invariant violation, and a negative amount is a malformed declaration.
			current, err := tracker.read(effect.Path)
			if err != nil {
				if errors.Is(err, ErrNoSuchFact) {
					result.Reads = tracker.ordered()
					result.Denied = DenialUnboundRead
					return result, nil
				}
				return ExecutorResult{}, err
			}
			left, leftOK := asInt64(current)
			right, rightOK := asInt64(value)
			if !leftOK {
				return ExecutorResult{}, fmt.Errorf("executor: law %q decrement effect on %q reads a non-integer world",
					law.LawID, effect.Path)
			}
			if !rightOK || right < 0 {
				// A negative or non-integer amount is the resident's own
				// input — a denial, never an error that would seal the
				// run. The clamp handles only legal arithmetic.
				result.Reads = tracker.ordered()
				result.Denied = DenialInvariantViolation
				return result, nil
			}
			if left < math.MinInt64+right {
				result.Reads = tracker.ordered()
				result.Denied = DenialInvariantViolation
				return result, nil
			}
			if left-right < 0 {
				value = int64(0)
			} else {
				value = left - right
			}
		}
		if err := state.Validate(path, value); err != nil {
			if errors.Is(err, spec.ErrHostValueReader) {
				return ExecutorResult{}, err
			}
			result.Reads = tracker.ordered()
			result.Denied = DenialInvariantViolation
			return result, nil
		}
		owned, err := spec.CanonicalValue(value)
		if err != nil {
			return ExecutorResult{}, fmt.Errorf("executor: law %q effect on %q cannot be owned: %w",
				law.LawID, effect.Path, err)
		}
		writes[path] = owned
	}

	overlay := func(path string) (any, error) {
		if concrete, err := state.ResolveWrite(path); err == nil {
			if value, written := writes[concrete]; written {
				return value, nil
			}
		}
		return tracker.read(path)
	}
	for index, invariant := range law.Invariants {
		holds, err := evaluateClause(invariant, overlay, e.rulebook)
		if err != nil {
			if errors.Is(err, ErrNoSuchFact) {
				result.Reads = tracker.ordered()
				result.Denied = DenialUnboundRead
				return result, nil
			}
			return ExecutorResult{}, fmt.Errorf("executor: law %q invariant %d: %w", law.LawID, index, err)
		}
		if !holds {
			result.Reads = tracker.ordered()
			result.Denied = DenialInvariantViolation
			return result, nil
		}
	}

	result.Reads = tracker.ordered()
	if e.completeLifecycleGuardReads {
		paths := make([]string, 0, len(writes))
		for path := range writes {
			if strings.HasSuffix(path, ".life-state") {
				paths = append(paths, path)
			}
		}
		sort.Strings(paths)
		for _, path := range paths {
			if err := e.attestLifeTransition(law, path, writes[path], tracker); err != nil {
				result.Reads = tracker.ordered()
				result.Denied = DenialUndeclaredTransition
				return result, nil
			}
		}
		result.Reads = tracker.ordered()
		result.Writes = writes
		result.Lots = append([]spec.Lot(nil), lots...)
		return result, nil
	}
	for path, value := range writes {
		if !strings.HasSuffix(path, ".life-state") {
			continue
		}
		if err := e.attestLifeTransition(law, path, value, tracker); err != nil {
			result.Denied = DenialUndeclaredTransition
			return result, nil
		}
	}
	result.Writes = writes
	result.Lots = append([]spec.Lot(nil), lots...)
	return result, nil
}

// attestLifeTransition holds every life-state write to the aion's declared
// transition graph: the edge must be declared and governed by this law. A
// law that invents a life edge is refused; incarnation state moves only
// where the aion said it may, and only by the law the aion named.
func (e *Executor) attestLifeTransition(
	law spec.LawDeclaration,
	path string,
	value any,
	tracker *readTracker,
) error {
	newState, ok := value.(string)
	if !ok {
		return fmt.Errorf("executor: life-state write is not a string")
	}
	currentValue, err := tracker.read(path)
	if err != nil {
		return fmt.Errorf("executor: life-state write %q cannot read its current state: %w", path, err)
	}
	current, ok := currentValue.(string)
	if !ok {
		return fmt.Errorf("executor: current life-state is not a string")
	}
	if current == newState {
		// A same-state write crosses no edge; it is the law's declared
		// write exercised, and the world is unchanged.
		return nil
	}
	for _, transition := range e.transitions {
		if transition.From == spec.LifeState(current) &&
			transition.To == spec.LifeState(newState) &&
			transition.Law == law.LawID {
			return nil
		}
	}
	return fmt.Errorf("executor: %s -> %s is not a declared transition governed by %s",
		current, newState, law.LawID)
}

func cloneExecutionLaw(law spec.LawDeclaration) spec.LawDeclaration {
	owned := law
	owned.Governs = append([]spec.VerbID(nil), law.Governs...)
	owned.Reads = append([]string(nil), law.Reads...)
	owned.Writes = append([]string(nil), law.Writes...)
	owned.DependsOn = append([]spec.LawID(nil), law.DependsOn...)
	owned.Precondition = cloneExecutionClause(law.Precondition)
	owned.Effects = append([]spec.Effect(nil), law.Effects...)
	for index := range owned.Effects {
		owned.Effects[index].Value = append(json.RawMessage(nil), law.Effects[index].Value...)
	}
	owned.Invariants = append([]spec.Clause(nil), law.Invariants...)
	for index := range owned.Invariants {
		owned.Invariants[index] = cloneExecutionClause(law.Invariants[index])
	}
	return owned
}

func cloneExecutionClause(clause spec.Clause) spec.Clause {
	owned := clause
	owned.Value = append(json.RawMessage(nil), clause.Value...)
	owned.Args = append([]spec.Clause(nil), clause.Args...)
	for index := range owned.Args {
		owned.Args[index] = cloneExecutionClause(clause.Args[index])
	}
	return owned
}

func cloneExecutionProfile(profile spec.GazeProfile) spec.GazeProfile {
	owned := profile
	owned.Channels = append([]string(nil), profile.Channels...)
	owned.Fields = append([]spec.GazeField(nil), profile.Fields...)
	if profile.ExposureDeltaMK != nil {
		delta := *profile.ExposureDeltaMK
		owned.ExposureDeltaMK = &delta
	}
	for index := range owned.Fields {
		owned.Fields[index].Visibility.Subjects = append(
			[]spec.SelfID(nil), profile.Fields[index].Visibility.Subjects...,
		)
		owned.Fields[index].Visibility.Capabilities = append(
			[]spec.CapabilityID(nil), profile.Fields[index].Visibility.Capabilities...,
		)
	}
	return owned
}

func (e *Executor) effectValue(
	effect spec.Effect,
	law spec.LawDeclaration,
	prayer spec.Prayer,
	profile spec.GazeProfile,
	entropy map[spec.StreamID]int64,
	implementation map[string]any,
) (any, error) {
	source, indirect, err := executorIndirectSource(effect.Value)
	if err != nil {
		return nil, fmt.Errorf("executor: law %q effect on %q: %w", law.LawID, effect.Path, err)
	}
	if !indirect {
		return spec.CanonicalValue(effect.Value)
	}
	root, name, rooted := strings.Cut(source, ".")
	if rooted {
		switch root {
		case spec.IntentRole:
			if name == "self-id" {
				if prayer.SelfID == nil {
					return nil, errors.New("executor: intent.self-id has no resident")
				}
				return string(*prayer.SelfID), nil
			}
			var payload map[string]json.RawMessage
			if err := json.Unmarshal(prayer.Payload, &payload); err != nil {
				return nil, fmt.Errorf("%w: prayer payload is not an object: %v", errResidentValue, err)
			}
			raw, present := payload[name]
			if !present {
				return nil, fmt.Errorf("%w: prayer carries no argument %q", errResidentValue, name)
			}
			owned, err := spec.CanonicalValue(raw)
			if err != nil {
				return nil, fmt.Errorf("%w: prayer argument %q: %v", errResidentValue, name, err)
			}
			return owned, nil
		case "entropy":
			value, present := entropy[spec.StreamID(name)]
			if !present {
				return nil, fmt.Errorf("executor: effect requires absent entropy stream %q", name)
			}
			return value, nil
		case "observation-profile":
			if spec.ProfileID(name) != profile.ProfileID {
				return nil, fmt.Errorf("executor: effect requires profile %q while %q acts", name, profile.ProfileID)
			}
			return profileExposureDelta(profile)
		}
	}
	if source != law.Implementation {
		return nil, fmt.Errorf("executor: law %q cannot resolve effect source %q", law.LawID, source)
	}
	value, present := implementation[effect.Path]
	if !present {
		return nil, fmt.Errorf("executor: implementation %q did not answer effect path %q",
			law.Implementation, effect.Path)
	}
	return value, nil
}

// profileExposureDelta is the executor's single consumer of the declared
// embodiment delta.
func profileExposureDelta(profile spec.GazeProfile) (int64, error) {
	if profile.ExposureDeltaMK == nil {
		return 0, fmt.Errorf("executor: observation profile %q declares no exposure delta", profile.ProfileID)
	}
	return *profile.ExposureDeltaMK, nil
}

type readTracker struct {
	state      ExecutionState
	byPath     map[string]ResolvedFact
	byConcrete map[string]ResolvedFact
}

func newReadTracker(state ExecutionState) *readTracker {
	return &readTracker{
		state:      state,
		byPath:     make(map[string]ResolvedFact),
		byConcrete: make(map[string]ResolvedFact),
	}
}

func (t *readTracker) read(path string) (any, error) {
	if held, present := t.byPath[path]; present {
		return held.Fact.Value, nil
	}
	held, err := t.state.ResolveRead(path)
	if err != nil {
		return nil, err
	}
	owned, err := spec.CanonicalValue(held.Fact.Value)
	if err != nil {
		return nil, err
	}
	held.Fact.Value = owned
	// Two spellings of one address may resolve to one concrete path. The
	// first spelling read is the one the deed records — never the map's
	// iteration order — and a second resolution that disagrees about the
	// fact is a world that answers differently to two readings of one
	// truth, which no executor may proceed through.
	if prior, present := t.byConcrete[held.Path]; present && !sameObservedFact(prior, held) {
		return nil, fmt.Errorf("executor: concrete source %q resolved to conflicting facts", held.Path)
	}
	if _, present := t.byConcrete[held.Path]; !present {
		t.byConcrete[held.Path] = held
	}
	t.byPath[path] = held
	return owned, nil
}

func (t *readTracker) ordered() []ResolvedFact {
	paths := make([]string, 0, len(t.byConcrete))
	for path := range t.byConcrete {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	ordered := make([]ResolvedFact, 0, len(paths))
	for _, path := range paths {
		ordered = append(ordered, t.byConcrete[path])
	}
	return ordered
}

// errResidentValue marks a failure the resident's own input caused — a
// payload that is not an object, a missing argument, a value the
// canonical form refuses. Such failures are adjudicated as denials,
// never as errors: a resident's submission may be refused, but it may
// not seal the run.
var errResidentValue = errors.New("executor: resident value")

func evaluateClause(clause spec.Clause, read func(string) (any, error), book string) (bool, error) {
	switch clause.Op {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "exists":
		_, err := read(clause.Path)
		if errors.Is(err, ErrNoSuchFact) {
			return false, nil
		}
		return err == nil, err
	case "and":
		for _, argument := range clause.Args {
			holds, err := evaluateClause(argument, read, book)
			if err != nil || !holds {
				return holds, err
			}
		}
		return true, nil
	case "or":
		for _, argument := range clause.Args {
			holds, err := evaluateClause(argument, read, book)
			if err != nil {
				return false, err
			}
			if holds {
				return true, nil
			}
		}
		return false, nil
	case "not":
		holds, err := evaluateClause(clause.Args[0], read, book)
		return !holds, err
	case "eq", "ne", "lt", "lte", "gt", "gte":
		left, err := read(clause.Path)
		if err != nil {
			return false, err
		}
		right, err := clauseValue(clause.Value, read)
		if err != nil {
			return false, err
		}
		comparison, err := compareScalar(left, right, book)
		if err != nil {
			return false, err
		}
		switch clause.Op {
		case "eq":
			return comparison == 0, nil
		case "ne":
			return comparison != 0, nil
		case "lt":
			return comparison < 0, nil
		case "lte":
			return comparison <= 0, nil
		case "gt":
			return comparison > 0, nil
		default:
			return comparison >= 0, nil
		}
	default:
		return false, fmt.Errorf("executor: predicate operator %q is not executable", clause.Op)
	}
}

// EvaluateClause executes one covenant Clause against a caller-owned reader
// under the book the caller names. The caller must say which book a quantity
// is judged by; this seam does not name a book. Emptiness is the world's
// own omission, and recovery maps it.
func EvaluateClause(clause spec.Clause, read func(string) (any, error), book string) (bool, error) {
	if read == nil {
		return false, errors.New("executor: predicate refuses a missing reader")
	}
	if err := clause.Sanctify(); err != nil {
		return false, fmt.Errorf("executor: malformed predicate: %w", err)
	}
	return evaluateClause(clause, read, book)
}

func clauseValue(raw json.RawMessage, read func(string) (any, error)) (any, error) {
	source, indirect, err := executorIndirectSource(raw)
	if err != nil {
		return nil, err
	}
	if indirect {
		return read(source)
	}
	return spec.CanonicalValue(raw)
}

func compareScalar(left, right any, book string) (int, error) {
	if leftInt, ok := asInt64(left); ok {
		if rightInt, ok := asInt64(right); ok {
			return cmp.Compare(leftInt, rightInt), nil
		}
		if rightUint, ok := right.(uint64); ok {
			return compareInt64Uint64(leftInt, rightUint), nil
		}
		return 0, fmt.Errorf("executor: predicate compares integer with %T", right)
	}
	if leftUint, ok := left.(uint64); ok {
		if rightUint, ok := right.(uint64); ok {
			return cmp.Compare(leftUint, rightUint), nil
		}
		if rightInt, ok := asInt64(right); ok {
			return -compareInt64Uint64(rightInt, leftUint), nil
		}
		return 0, fmt.Errorf("executor: predicate compares uint64 with %T", right)
	}
	if leftMeasurement, ok := spec.AsMeasurement(left); ok {
		rightMeasurement, rightOK := spec.AsMeasurement(right)
		if !rightOK {
			return 0, fmt.Errorf("executor: predicate compares measurement with %T", right)
		}
		return leftMeasurement.Compare(rightMeasurement)
	}
	leftQuantity, quantityErr := spec.AsQuantity(left, book)
	if quantityErr == nil {
		return compareQuantity(leftQuantity, right, book)
	}
	if !errors.Is(quantityErr, spec.ErrNotQuantity) {
		return 0, quantityErr
	}
	switch leftValue := left.(type) {
	case string:
		rightValue, ok := right.(string)
		if !ok {
			return 0, fmt.Errorf("executor: predicate compares string with %T", right)
		}
		return strings.Compare(leftValue, rightValue), nil
	case bool:
		rightValue, ok := right.(bool)
		if !ok {
			return 0, fmt.Errorf("executor: predicate compares boolean with %T", right)
		}
		if leftValue == rightValue {
			return 0, nil
		}
		if !leftValue {
			return -1, nil
		}
		return 1, nil
	default:
		if _, rightOK := spec.AsMeasurement(right); rightOK {
			return 0, fmt.Errorf("executor: predicate compares %T with measurement", left)
		}
		if _, rightQuantityErr := spec.AsQuantity(right, book); rightQuantityErr == nil {
			return 0, fmt.Errorf("executor: predicate compares %T with quantity", left)
		} else if !errors.Is(rightQuantityErr, spec.ErrNotQuantity) {
			return 0, rightQuantityErr
		}
		return 0, fmt.Errorf("executor: predicate compares unsupported value %T", left)
	}
}

func compareInt64Uint64(left int64, right uint64) int {
	if left < 0 {
		return -1
	}
	return cmp.Compare(uint64(left), right)
}

// compareQuantity recovers the right-hand writing and then refuses. What a
// law should answer when two envelopes overlap, or when a point is set
// against an interval or a bound, is not decided here. Recovery still
// happens: the path sees a quantity instead of two points a caller is
// trusted to keep together, or an unsupported value.
func compareQuantity(left spec.Quantity, right any, book string) (int, error) {
	rightQuantity, err := spec.AsQuantity(right, book)
	if err == nil {
		return 0, fmt.Errorf("executor: predicate refuses to compare quantities written as %q and %q", left.Word, rightQuantity.Word)
	}
	if !errors.Is(err, spec.ErrNotQuantity) {
		return 0, err
	}
	return 0, fmt.Errorf("executor: predicate compares quantity written as %q with %T", left.Word, right)
}

func asInt64(value any) (int64, bool) {
	switch number := value.(type) {
	case int64:
		return number, true
	case int:
		return int64(number), true
	case json.Number:
		parsed, err := number.Int64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

func validatePrayerArgumentsIn(prayer spec.Prayer, verb spec.VerbDeclaration, book string, values spec.ValueContext) error {
	var payload map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(prayer.Payload))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil || payload == nil {
		return fmt.Errorf("executor: prayer %s payload must be an object", prayer.IntentID)
	}
	declared := make(map[string]spec.ArgumentDeclaration, len(verb.Arguments))
	for _, argument := range verb.Arguments {
		declared[argument.Name] = argument
		raw, present := payload[argument.Name]
		if argument.Required && !present {
			return fmt.Errorf("executor: prayer %s lacks required argument %q", prayer.IntentID, argument.Name)
		}
		if present {
			if err := validateArgumentKindIn(argument.Kind, raw, book, values); err != nil {
				return fmt.Errorf("executor: prayer %s argument %q: %w", prayer.IntentID, argument.Name, err)
			}
		}
	}
	for name := range payload {
		if _, known := declared[name]; !known {
			return fmt.Errorf("executor: prayer %s carries undeclared argument %q", prayer.IntentID, name)
		}
	}
	return nil
}

func validateArgumentKind(kind spec.ValueKind, raw json.RawMessage, book string) error {
	return validateArgumentKindIn(kind, raw, book, spec.ValueContext{})
}

func validateArgumentKindIn(kind spec.ValueKind, raw json.RawMessage, book string, values spec.ValueContext) error {
	value, err := spec.CanonicalValue(raw)
	if err != nil {
		return err
	}
	switch kind {
	case spec.ValueBool:
		if _, ok := value.(bool); !ok {
			return errors.New("value is not bool")
		}
	case spec.ValueInt:
		if _, ok := asInt64(value); !ok {
			return errors.New("value is not int64")
		}
	case spec.ValueString, spec.ValueID:
		if _, ok := value.(string); !ok {
			return errors.New("value is not string")
		}
	case spec.ValueObject:
		if _, ok := value.(map[string]any); !ok {
			return errors.New("value is not object")
		}
	default:
		return spec.SanctifyAddedKindValueIn(kind, raw, book, values)
	}
	return nil
}

func executorIndirectSource(value []byte) (string, bool, error) {
	trimmed := strings.TrimSpace(string(value))
	if !strings.HasPrefix(trimmed, "{") {
		return "", false, nil
	}
	var carrier map[string]json.RawMessage
	if err := json.Unmarshal(value, &carrier); err != nil {
		return "", false, fmt.Errorf("indirect value is not a readable object: %w", err)
	}
	from, present := carrier["from"]
	if !present {
		return "", false, nil
	}
	if len(carrier) != 1 {
		return "", false, errors.New(`indirect value carries only "from"`)
	}
	var source string
	if err := json.Unmarshal(from, &source); err != nil || source == "" {
		return "", false, errors.New(`"from" must name a source as text`)
	}
	return source, true, nil
}

func containsOrigin(origins []spec.IntentOrigin, sought spec.IntentOrigin) bool {
	for _, origin := range origins {
		if origin == sought {
			return true
		}
	}
	return false
}
