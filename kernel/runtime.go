package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// RuntimeBindings supplies the exact callables selected by a summoned aion.
// Runtime construction copies the maps so later caller edits cannot change
// descendants. Hosts remain responsible for callable behavior and captured state.
type RuntimeBindings struct {
	Laws          map[string]genesis.LawImplementation
	Materializers map[string]genesis.MaterializerImplementation
	Projections   map[string]genesis.ProjectionImplementation
	Transforms    map[string]genesis.ObservationTransform
}

// Runtime is one ordered, authoritative aion run for one declared resident.
// All canonical mutation remains inside its Kernel.
type Runtime struct {
	seal sync.Mutex
	// submissionRequests binds request IDs across doors mounted on this run.
	submissionRequests map[string]*submissionRequest

	realm    *genesis.SummonedRealm
	kernel   *Kernel
	executor *genesis.Executor
	material *genesis.Materializer
	observer *genesis.Observer
	bindings RuntimeBindings
	run      spec.RunID
	subject  genesis.SubjectBinding
	lineage  *runtimeLineage

	// memoryHeads and entropyCounts are a descendant's inherited standing,
	// restored by the replay from the carved genesis: the memory lineage
	// heads and entropy stream positions the shared stone had reached when
	// the child's first light fell. A live child derives them from the
	// stone it shares with its parent; a segment replay of the child is
	// born to the stamped values instead.
	memoryHeads   map[string]spec.Hash
	entropyCounts map[string]uint64

	// preparedMemory holds a successful fold through retained deeds only.
	// The runtime seal protects it. Genesis and error reads stay whole.
	// Prayer standing only reaches declared residents or the bound subject.
	// Admission rebinding clears it, so its keys cannot grow with arrivals.
	preparedMemory map[spec.SelfID]preparedMemoryHead

	declaration spec.Realm
	lawsByVerb  map[spec.VerbID]spec.LawDeclaration
	streams     map[spec.StreamID]spec.EntropyStreamDeclaration
	drivers     []spec.DriverDeclaration
	anchors     map[spec.LocationID]spec.Coordinate
	locations   map[spec.EntityID]spec.LocationID

	pending         *runtimePending
	materialization *materializationSequence
	replayDrivers   map[spec.WorldMoment]*replayDriverBatch
	replay          bool
	failed          error
	failedEvent     spec.EventID
	held            *runtimeDraw

	// recoveredAdmission marks the moment whose only activity was an
	// idempotent admission recovery — an answer, not emptiness.
	recoveredAdmission bool
}

// runtimeDraw is one drawn lot and the audit event that inscribes it, held
// between the staging of the audit and the staging of the deed that consumes
// it.
type runtimeDraw struct {
	lot      spec.Lot
	auditID  spec.EventID
	consumer spec.EventID
	parents  []spec.EventID
}

// runtimeLineage records a descendant run's parentage, stamped into the
// child's genesis so no descendant can pretend it was a first light.
type runtimeLineage struct {
	parentRun spec.RunID
	resetBy   spec.EventID
}

type runtimePending struct {
	deed               chronos.AionDecree
	writes             map[string]any
	checkpoint         []byte
	genesis            bool
	firstLightRevision *chronos.FirstLightRevision
	effects            *subjectEffects
	admission          *runtimeAdmission
}

type runtimeAdmission struct {
	requestID string
	decision  spec.AdmissionDecision
}

type driverEmission struct {
	Driver spec.DriverDeclaration
	Reads  []genesis.ResolvedFact
}

type replayDriverBatch struct {
	emissions map[spec.PrayerID]*driverEmission
	order     []spec.PrayerID
	cursor    int
}

// NewRuntime composes pure executors beneath one new authoritative Kernel.
func NewRuntime(
	realm *genesis.SummonedRealm,
	run spec.RunID,
	resident spec.SelfID,
	bindings RuntimeBindings,
) (*Runtime, error) {
	if realm == nil {
		return nil, errors.New("kernel: runtime refuses a missing realm")
	}
	authority, err := New(realm, run)
	if err != nil {
		return nil, err
	}
	return composeRuntime(realm, run, resident, bindings, authority)
}

// NewRuntimeOnStone composes the same authority over a stone the caller
// chose — a persistent ledger raised from the journal, or a fresh one — so
// a run may outlive its process. A stone that already bears deeds answers
// them through the runtime's history. ResumeRuntime rebuilds the state by
// verification replay and remounts the surviving journal; this constructor
// does not silently assume what the previous process held in RAM.
func NewRuntimeOnStone(
	realm *genesis.SummonedRealm,
	run spec.RunID,
	resident spec.SelfID,
	bindings RuntimeBindings,
	stone *chronos.Ledger,
) (*Runtime, error) {
	if realm == nil {
		return nil, errors.New("kernel: runtime refuses a missing realm")
	}
	if stone == nil {
		return nil, errors.New("kernel: runtime refuses a missing stone")
	}
	authority, err := newOnStone(realm, run, stone)
	if err != nil {
		return nil, err
	}
	return composeRuntime(realm, run, resident, bindings, authority)
}

// composeRuntime assembles the executors and the declaration's indexes
// beneath one authority.
func composeRuntime(
	realm *genesis.SummonedRealm,
	run spec.RunID,
	resident spec.SelfID,
	bindings RuntimeBindings,
	authority *Kernel,
) (*Runtime, error) {
	bindings = RuntimeBindings{
		Laws:          maps.Clone(bindings.Laws),
		Materializers: maps.Clone(bindings.Materializers),
		Projections:   maps.Clone(bindings.Projections),
		Transforms:    maps.Clone(bindings.Transforms),
	}
	declaration := realm.Realm()
	var standing genesis.SubjectBinding
	if resident != "" {
		var err error
		standing, err = declaredStanding(declaration.Genesis.Residents, resident)
		if err != nil {
			return nil, err
		}
	}
	executor, err := genesis.NewExecutor(realm, bindings.Laws)
	if err != nil {
		return nil, err
	}
	materializer, err := genesis.NewMaterializer(
		realm, bindings.Materializers, bindings.Projections, authority.state.ValidateValue,
	)
	if err != nil {
		return nil, err
	}
	observer, err := genesis.NewObserver(realm, bindings.Transforms)
	if err != nil {
		return nil, err
	}
	runtime := &Runtime{
		realm: realm, kernel: authority, executor: executor, material: materializer, observer: observer,
		bindings: bindings, run: run, subject: standing, declaration: declaration,
		lawsByVerb: make(map[spec.VerbID]spec.LawDeclaration),
		streams:    make(map[spec.StreamID]spec.EntropyStreamDeclaration),
		drivers:    append([]spec.DriverDeclaration(nil), declaration.Dynamics.Drivers...),
		anchors:    make(map[spec.LocationID]spec.Coordinate),
		locations:  make(map[spec.EntityID]spec.LocationID),
	}
	for _, law := range declaration.Laws.Laws {
		for _, verb := range law.Governs {
			runtime.lawsByVerb[verb] = law
		}
	}
	for _, stream := range declaration.Dynamics.EntropyStreams {
		runtime.streams[stream.StreamID] = stream
	}
	for _, location := range declaration.Space.Locations {
		runtime.anchors[location.LocationID] = location.Anchor
	}
	for _, entity := range declaration.Genesis.InitialEntities {
		runtime.locations[entity.EntityID] = entity.Location
	}
	return runtime, nil
}

func declaredStanding(residents []spec.DeclaredResident, selected spec.SelfID) (genesis.SubjectBinding, error) {
	if selected == "" {
		return genesis.SubjectBinding{}, errors.New("kernel: runtime refuses an empty resident identity")
	}
	for _, resident := range residents {
		if resident.SelfID == selected {
			return genesis.SubjectBinding{
				SelfID: resident.SelfID, IncarnationID: resident.IncarnationID,
				MindEpochID: resident.MindEpochID, EntityID: resident.EntityID,
				ProfileID:      resident.ProfileID,
				ContinuityRoot: spec.ContinuityRoot("root." + string(resident.SelfID)),
			}, nil
		}
	}
	return genesis.SubjectBinding{}, fmt.Errorf("kernel: resident %q has no genesis-declared standing", selected)
}

// prayerStanding resolves the declared standing of the prayer's own subject,
// so the ordered phase may serve every resident of the aion, not only the one
// the runtime was summoned for. A prayer that names no self — a driver's or
// an administrative word — speaks under the runtime's bound standing.
func (r *Runtime) prayerStanding(prayer spec.Prayer) (*genesis.SubjectBinding, error) {
	if prayer.SelfID == nil {
		// A resident's will must name the resident who willed it; every
		// other origin speaks under the run's bound standing.
		if prayer.Origin == spec.OriginResidentWill {
			return nil, fmt.Errorf("kernel: prayer %q names no self", prayer.IntentID)
		}
		standing := r.subject
		return &standing, nil
	}
	// The run's own subject speaks under its bound standing — declared in
	// the genesis or admitted into this run.
	if *prayer.SelfID == r.subject.SelfID {
		if prayer.IncarnationID == nil || prayer.MindEpochID == nil ||
			*prayer.IncarnationID != r.subject.IncarnationID || *prayer.MindEpochID != r.subject.MindEpochID {
			return nil, fmt.Errorf("kernel: prayer %q does not name the run's bound incarnation and mind", prayer.IntentID)
		}
		standing := r.subject
		return &standing, nil
	}
	standing, err := declaredStanding(r.declaration.Genesis.Residents, *prayer.SelfID)
	if err != nil {
		return nil, err
	}
	if prayer.IncarnationID == nil || prayer.MindEpochID == nil ||
		*prayer.IncarnationID != standing.IncarnationID || *prayer.MindEpochID != standing.MindEpochID {
		return nil, fmt.Errorf("kernel: prayer %q does not name the declared incarnation and mind of %s",
			prayer.IntentID, *prayer.SelfID)
	}
	return &standing, nil
}

// Begin carves the aion's exact genesis and no admission or lease event.
func (r *Runtime) Begin() (spec.InscriptionReceipt, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.replay {
		return spec.InscriptionReceipt{}, errors.New("kernel: replay runtime refuses live genesis")
	}
	if err := r.stageGenesis(); err != nil {
		return spec.InscriptionReceipt{}, err
	}
	return r.commitPending()
}

// ProcessMoment resolves declared drivers and submitted prayers in canonical
// order, then evaluates the terminal automaton once.
//
// Each prayer is inscribed as it is resolved, so a refusal partway through
// does not undo what the prayers before it already committed. An error
// return, whose decree slice is always nil, is therefore not a promise that
// this moment wrote nothing: a lawful driver may already stand in history
// while a submitted verb ordered after it was refused. Validation that fails
// before the ordered phase begins is refused before anything is written: a
// replay runtime, a runtime unconsecrated or sealed or already failed, a
// moment outside the declared clock or out of order, and a prayer that is
// not lawful.
//
// If this call has already committed a deed when a later prayer is refused
// before adjudication, it sets a process-local failure flag: this Runtime
// refuses every later moment, Failure returns an empty event ID with that
// non-nil error, and Verify on this instance refuses for want of an event.
// That particular refusal inscribes no error event; other failures, a law's
// among them, may inscribe one. If this call has committed no deed, the same
// pre-adjudication refusal sets no flag, and none of those consequences
// follow. Wherever deeds do stand, do not assume that retrying the same call
// is safe: stop the host's advance loop, keep the journal, and verify the
// retained history from a fresh runtime through chronos.Ledger.Verify — neither a
// verifying replay nor reopening the journal proves this call completed, and
// neither is a recovery safe in general.
func (r *Runtime) ProcessMoment(moment spec.WorldMoment, submitted []spec.Prayer) ([]chronos.AionDecree, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.requireMomentLocked(moment); err != nil {
		return nil, err
	}
	for _, prayer := range submitted {
		if err := prayer.Sanctify(); err != nil {
			return nil, fmt.Errorf("kernel: moment refuses a prayer that is not lawful: %w", err)
		}
	}
	ranked, generated, err := r.prayersForMoment(moment, submitted)
	if err != nil {
		return nil, err
	}
	ordered, err := OrderPrayers(moment, ranked)
	if err != nil {
		return nil, err
	}
	return r.processOrderedMomentLocked(moment, ordered, generated)
}

func (r *Runtime) requireMomentLocked(moment spec.WorldMoment) error {
	if r.replay {
		return errors.New("kernel: replay runtime refuses live moment resolution")
	}
	if err := r.requireOrderable(); err != nil {
		return err
	}
	clock := r.declaration.Time.Clock
	if moment < clock.Start || moment > clock.End {
		return fmt.Errorf("kernel: moment %d lies outside declared clock %d..%d", moment, clock.Start, clock.End)
	}
	expectedMoment := r.nextOrderedMoment()
	if moment != expectedMoment {
		return fmt.Errorf("kernel: ordered phase expects moment %d, not %d", expectedMoment, moment)
	}
	return nil
}

func (r *Runtime) processOrderedMomentLocked(moment spec.WorldMoment, ordered []RankedPrayer, generated map[spec.PrayerID]*driverEmission) ([]chronos.AionDecree, error) {
	before := r.kernel.stone.DeedCount()
	r.recoveredAdmission = false
	for _, rankedPrayer := range ordered {
		emission := generated[rankedPrayer.Prayer.IntentID]
		standing, err := r.prayerStanding(rankedPrayer.Prayer)
		if err != nil {
			err = fmt.Errorf("kernel: ordered phase refuses a prayer before adjudication: %w", err)
			r.sealMomentFailure(moment, before, err)
			return nil, err
		}
		if err := r.executor.ValidatePrayer(rankedPrayer.Prayer, *standing, moment); err != nil {
			err = fmt.Errorf("kernel: ordered phase refuses a prayer before adjudication: %w", err)
			r.sealMomentFailure(moment, before, err)
			return nil, err
		}
		if rankedPrayer.Prayer.Origin == spec.OriginWorldDriver && emission == nil {
			err := fmt.Errorf("kernel: world-driver prayer %q was not emitted by a declared trigger",
				rankedPrayer.Prayer.IntentID)
			r.sealMomentFailure(moment, before, err)
			return nil, err
		}
		if rankedPrayer.Prayer.Origin == spec.OriginBoundary {
			if err := r.executeBoundary(rankedPrayer.Prayer); err != nil {
				r.sealMomentFailure(moment, before, err)
				return nil, err
			}
			continue
		}
		if err := r.executePrayer(rankedPrayer.Prayer, true, emission); err != nil {
			r.sealMomentFailure(moment, before, err)
			return nil, err
		}
	}
	if err := r.stageTerminal(moment); err != nil {
		r.sealMomentFailure(moment, before, r.failTerminal(moment, err))
		return nil, err
	}
	if r.pending != nil {
		if _, err := r.commitPending(); err != nil {
			r.sealMomentFailure(moment, before, r.failTerminal(moment, err))
			return nil, err
		}
	}
	newDeeds := r.kernel.stone.DeedsFrom(before)
	if len(newDeeds) == 0 && !r.recoveredAdmission {
		return nil, errors.New("kernel: ordered phase refuses a moment with no inscribed deed")
	}
	return newDeeds, nil
}

// requireOrderable answers why the ordered phase would refuse the next
// transition, or nil when the runtime stands ready for one.
func (r *Runtime) requireOrderable() error {
	if !r.kernel.consecrated {
		return ErrUnconsecrated
	}
	if r.pending != nil {
		return errors.New("kernel: ordered phase refuses a pending transaction")
	}
	if r.kernel.runSealed() {
		return ErrRunSealed
	}
	if r.failed != nil {
		return fmt.Errorf("kernel: ordered phase refuses a failed run: %w", r.failed)
	}
	return nil
}

// Run answers the identity of this run.
func (r *Runtime) Run() spec.RunID {
	return r.run
}

// Failure returns the event ID and error recorded by this Runtime's failure
// path. The event ID is empty if no error event was inscribed; the error is
// nil if no runtime failure was recorded. A non-nil error does not imply a
// non-empty event ID. An empty ID supplies no reset event for a child descent.
func (r *Runtime) Failure() (spec.EventID, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.failedEvent, r.failed
}

// NextMoment answers the next moment the ordered phase will admit, or why
// none will be admitted. External submitters — the passage service among
// them — must know the hour to address their prayers to.
func (r *Runtime) NextMoment() (spec.WorldMoment, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.nextMomentLocked()
}

func (r *Runtime) nextMomentLocked() (spec.WorldMoment, error) {
	if r.replay {
		return 0, errors.New("kernel: replay runtime refuses live moment resolution")
	}
	if err := r.requireOrderable(); err != nil {
		return 0, err
	}
	return r.nextOrderedMoment(), nil
}

// RecordedAdmission answers the recorded decision for one admission request.
func (r *Runtime) RecordedAdmission(requestID string) (spec.AdmissionDecision, bool) {
	return r.kernel.RecordedAdmission(requestID)
}

func (r *Runtime) sealMomentFailure(moment spec.WorldMoment, before int, err error) {
	if r.kernel.stone.DeedCount() > before && r.failed == nil {
		r.failed = fmt.Errorf("kernel: moment %d failed after committing part of its ordered phase: %w", moment, err)
	}
}

func (r *Runtime) nextOrderedMoment() spec.WorldMoment {
	// With no selection the count and last moment share one read lock,
	// without echoing the head deed or scanning the retained prefix.
	reading := r.kernel.stone.CheckpointReading(r.run)
	if reading.Deeds <= 1 {
		return r.declaration.Time.Clock.Start
	}
	moment := reading.LastWorldTime
	if moment == ^spec.WorldMoment(0) {
		return moment
	}
	return moment + 1
}

func (r *Runtime) currentWorldMoment() spec.WorldMoment {
	reading := r.kernel.stone.CheckpointReading(r.run)
	if reading.Deeds == 0 {
		return r.declaration.Time.Clock.Start
	}
	return reading.LastWorldTime
}

func (r *Runtime) prayersForMoment(
	moment spec.WorldMoment,
	submitted []spec.Prayer,
) ([]RankedPrayer, map[spec.PrayerID]*driverEmission, error) {
	ranked := make([]RankedPrayer, 0, len(submitted)+len(r.drivers))
	generated := make(map[spec.PrayerID]*driverEmission)
	seen := make(map[spec.PrayerID]struct{}, len(submitted)+len(r.drivers))
	for _, driver := range r.drivers {
		if driver.Cadence == 0 || (uint64(moment)-uint64(r.declaration.Time.Clock.Start))%driver.Cadence != 0 {
			continue
		}
		reader := r.executionState(moment, nil)
		triggerReads := make(map[string]genesis.ResolvedFact)
		triggered, err := genesis.EvaluateClause(driver.Trigger, func(path string) (any, error) {
			fact, err := reader.ResolveRead(path)
			if err == nil {
				triggerReads[fact.Path] = fact
			}
			return fact.Fact.Value, err
		}, r.declaration.Identity.Rulebook)
		if err != nil {
			return nil, nil, fmt.Errorf("kernel: driver %q trigger: %w", driver.DriverID, err)
		}
		if !triggered {
			continue
		}
		prayerID, err := deriveDriverPrayerID(r.run, driver.DriverID, moment)
		if err != nil {
			return nil, nil, err
		}
		prayer := spec.Prayer{
			IntentID: prayerID, RunID: r.run, Origin: driver.Origin,
			VerbID: driver.Emits, Targets: []string{}, Payload: json.RawMessage(`{}`),
			RequestedAt: moment, CausalParents: []spec.EventID{},
		}
		ranked = append(ranked, RankedPrayer{Prayer: prayer, Priority: driver.Priority})
		paths := make([]string, 0, len(triggerReads))
		for path := range triggerReads {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		reads := make([]genesis.ResolvedFact, 0, len(paths))
		for _, path := range paths {
			reads = append(reads, triggerReads[path])
		}
		generated[prayerID] = &driverEmission{Driver: driver, Reads: reads}
		seen[prayerID] = struct{}{}
	}
	for _, prayer := range submitted {
		if prayer.RunID != r.run || prayer.RequestedAt != moment {
			return nil, nil, fmt.Errorf("kernel: submitted prayer %q belongs to another run or moment", prayer.IntentID)
		}
		if _, duplicate := seen[prayer.IntentID]; duplicate {
			return nil, nil, fmt.Errorf("kernel: ordered phase refuses repeated prayer identity %q", prayer.IntentID)
		}
		seen[prayer.IntentID] = struct{}{}
		ranked = append(ranked, RankedPrayer{Prayer: prayer.Clone()})
	}
	return ranked, generated, nil
}

func prayerCauseType(origin spec.IntentOrigin) string {
	return "prayer." + string(origin)
}

func appendCause(parents []spec.EventID, cause spec.EventID) []spec.EventID {
	withCause := append([]spec.EventID(nil), parents...)
	if cause != "" {
		withCause = append(withCause, cause)
	}
	return withCause
}

// executeBoundary adjudicates one boundary prayer as an admission request.
// The request's envelope is verified against the aion's admission edict; the
// decision is carved as a granted or denied boundary event; an idempotent
// retry carves nothing and recovers the recorded decision.
func (r *Runtime) executeBoundary(prayer spec.Prayer) error {
	request, err := boundaryRequest(prayer)
	if err != nil {
		return err
	}
	if _, recorded := r.kernel.RecordedAdmission(request.RequestID); recorded {
		// The recovery is the moment's answer: nothing new is carved, and
		// the moment's emptiness must not be read as a refusal.
		r.recoveredAdmission = true
		return nil
	}
	cause, err := r.commitPrayerCause(prayer, nil)
	if err != nil {
		return err
	}
	err = r.stageBoundaryDecision(prayer, cause, request)
	if err == nil {
		_, err = r.commitPending()
	}
	if err != nil {
		return r.failPrayer(prayer, cause, "", spec.StageAdmission, err)
	}
	return nil
}

func boundaryRequest(prayer spec.Prayer) (admissionRequest, error) {
	var request admissionRequest
	if err := json.Unmarshal(prayer.Payload, &request); err != nil || request.RequestID == "" {
		return admissionRequest{}, fmt.Errorf("kernel: boundary prayer %q carries no admission request", prayer.IntentID)
	}
	return request, nil
}

func (r *Runtime) stageBoundaryDecision(prayer spec.Prayer, cause spec.EventID, request admissionRequest) error {
	decision, effects, bodyFacts, err := r.kernel.adjudicateAdmission(request.RequestID, request.Ark, r.kernel.admissions)
	if err != nil {
		return err
	}
	eventType := "denied"
	adjudication := "admission"
	writes := map[string]any{}
	if decision.Accepted {
		eventType = "granted"
		writes = bodyFacts
	}
	parents := r.parentsForReads(appendCause(prayer.CausalParents, cause), nil)
	eventID, err := DeriveEventID(r.run, parents, prayer.IntentID, eventType, adjudication, prayer.RequestedAt)
	if err != nil {
		return err
	}
	if decision.Accepted {
		decision.AdmissionEventID = eventID
		// The entrance is the destination incarnation's first delivery: the
		// subject stands before its admission deed is rendered.
		clear(r.preparedMemory)
		r.subject = genesis.SubjectBinding{
			SelfID:         decision.DestinationIncarnation.SelfID,
			IncarnationID:  decision.DestinationIncarnation.IncarnationID,
			MindEpochID:    *decision.MindEpochID,
			EntityID:       spec.EntityID(decision.DestinationIncarnation.BodyID),
			ProfileID:      r.declaration.Boundary.Admission.DestinationProfile,
			ContinuityRoot: request.Ark.ContinuityRoot,
		}
	}
	pending, err := r.prepareDeed(deedInput{
		EventID: eventID, Cause: cause, Parents: parents, Moment: prayer.RequestedAt,
		Type: eventType, Origin: prayer.Origin,
		Payload: map[string]any{"request_id": request.RequestID, "decision": decision},
		Writes:  writes, Effects: effects,
	})
	if err != nil {
		return err
	}
	pending.admission = &runtimeAdmission{requestID: request.RequestID, decision: decision}
	r.pending = pending
	return nil
}

func (r *Runtime) commitPrayerCause(
	prayer spec.Prayer,
	emission *driverEmission,
) (spec.EventID, error) {
	if err := r.stagePrayerCause(prayer, emission); err != nil {
		return "", err
	}
	cause := r.pending.deed.Event.EventID
	if _, err := r.commitPending(); err != nil {
		return "", err
	}
	return cause, nil
}

func (r *Runtime) stagePrayerCause(prayer spec.Prayer, emission *driverEmission) error {
	if r.pending != nil {
		return errors.New("kernel: prayer cause refuses to replace a pending transition")
	}
	parents := append([]spec.EventID(nil), prayer.CausalParents...)
	reads := []string(nil)
	payload := any(map[string]any{"prayer": prayer.Clone()})
	if prayer.Origin == spec.OriginResidentWill {
		parents = nil
	} else if prayer.Origin == spec.OriginWorldDriver {
		if emission == nil {
			return fmt.Errorf("kernel: driver prayer %q bears no declared emission", prayer.IntentID)
		}
		parents = nil
		reads = make([]string, 0, len(emission.Reads))
		for _, read := range emission.Reads {
			if read.Path != "" {
				reads = append(reads, read.Path)
			}
			if read.Fact.Writer != "" {
				parents = append(parents, read.Fact.Writer)
			}
		}
		payload = map[string]any{
			"prayer": prayer.Clone(),
			"driver": emission.Driver,
		}
	}
	if prayer.Origin != spec.OriginResidentWill {
		parents = r.groundedParents(parents)
	}
	sort.Strings(reads)
	eventType := prayerCauseType(prayer.Origin)
	eventID, err := DeriveEventID(
		r.run, parents, prayer.IntentID, eventType, string(prayer.VerbID), prayer.RequestedAt,
	)
	if err != nil {
		return err
	}
	standing, err := r.prayerStanding(prayer)
	if err != nil {
		return err
	}
	pending, err := r.prepareDeed(deedInput{
		EventID: eventID, Parents: parents, Moment: prayer.RequestedAt,
		Type: eventType, Origin: prayer.Origin, Payload: payload,
		Reads: reads, Writes: map[string]any{}, Standing: standing,
	})
	if err != nil {
		return err
	}
	r.pending = pending
	return nil
}

// replayCausePrayer takes execution input from the exact cause already rebuilt
// and committed by replay. An answer's repeated prayer is only a consistency
// check; matching intent identity alone does not bind its payload or standing.
func (r *Runtime) replayCausePrayer(carved chronos.AionDecree, echoed spec.Prayer) (spec.Prayer, error) {
	cause, found := r.kernel.stone.CarvedDeed(carved.Cause)
	if !found {
		return spec.Prayer{}, fmt.Errorf("kernel: replay prayer has no committed cause %q", carved.Cause)
	}
	var input struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if err := json.Unmarshal(cause.Event.Payload, &input); err != nil {
		return spec.Prayer{}, fmt.Errorf("kernel: replay prayer cause payload: %w", err)
	}
	prayer := input.Prayer
	if cause.Event.Type != prayerCauseType(prayer.Origin) || prayer.RunID != r.run ||
		cause.Event.WorldTime != prayer.RequestedAt || carved.Event.WorldTime != prayer.RequestedAt {
		return spec.Prayer{}, errors.New("kernel: replay prayer cause has inconsistent kind, run, or moment")
	}
	equal, err := spec.CanonicalEqual(prayer, echoed)
	if err != nil {
		return spec.Prayer{}, err
	}
	if !equal {
		return spec.Prayer{}, errors.New("kernel: replay prayer differs from its exact committed cause")
	}
	return r.replayedPrayer(prayer)
}

func (r *Runtime) executePrayer(
	prayer spec.Prayer,
	allowMaterialization bool,
	emission *driverEmission,
) error {
	if err := r.prevalidatePrayer(prayer); err != nil {
		return err
	}
	cause, err := r.commitPrayerCause(prayer, emission)
	if err != nil {
		return err
	}
	stage, err := r.stagePrayerAdjudication(prayer, cause, allowMaterialization)
	if err == nil {
		_, err = r.commitPending()
	}
	if err != nil {
		return r.failPrayer(prayer, cause, r.lawIDFor(prayer), stage, err)
	}
	return nil
}

// stagePrayerAdjudication stages the answer to an already-carved request.
// Reopen also stages on private replay state without carving an error on failure.
func (r *Runtime) stagePrayerAdjudication(prayer spec.Prayer, cause spec.EventID, allowMaterialization bool) (spec.FailureStage, error) {
	if allowMaterialization &&
		(prayer.Origin == spec.OriginWorldDriver || prayer.Origin == spec.OriginResidentWill) {
		if err := r.ensureMaterialized(prayer, cause); err != nil {
			return spec.StageMaterialization, err
		}
	}
	if err := r.stageEntropyDraw(prayer, cause); err != nil {
		return spec.StageEntropy, err
	}
	if err := r.stagePrayer(prayer, cause); err != nil {
		return spec.StageExecution, err
	}
	return spec.StageInscription, nil
}

// prevalidatePrayer refuses, before any cause is carved, every failure the
// later stages could name from schema and permission alone: a prayer the
// executor refuses, a verb no law governs, or an entropy stream the world
// does not supply. A prayer that fails here leaves no orphan cause behind —
// the history never begins what the world refuses to finish.
func (r *Runtime) prevalidatePrayer(prayer spec.Prayer) error {
	standing, err := r.prayerStanding(prayer)
	if err != nil {
		return fmt.Errorf("kernel: ordered phase refuses a prayer before adjudication: %w", err)
	}
	if err := r.executor.ValidatePrayer(prayer, *standing, prayer.RequestedAt); err != nil {
		return fmt.Errorf("kernel: ordered phase refuses a prayer before adjudication: %w", err)
	}
	if err := r.checkRetryChain(prayer); err != nil {
		return fmt.Errorf("kernel: ordered phase refuses a prayer before adjudication: %w", err)
	}
	if prayer.Origin != spec.OriginWorldDriver && prayer.Origin != spec.OriginResidentWill {
		return nil
	}
	law, governed := r.lawsByVerb[prayer.VerbID]
	if !governed {
		return fmt.Errorf("kernel: prayer %q names ungoverned verb %q", prayer.IntentID, prayer.VerbID)
	}
	streams, err := r.entropyForPrayer(prayer, law)
	if err != nil {
		return err
	}
	if len(streams) > 1 {
		return fmt.Errorf("kernel: deed %q requests more than one audited draw", prayer.IntentID)
	}
	return nil
}

// retryDenialLimit is the hard bound on consecutive denials a retry chain
// may spend. No aion may declare the bound away; the chain's patience is
// the runtime's own business.
const retryDenialLimit = 3

// checkRetryChain refuses a retry whose lineage has already spent its
// bound: three consecutive denials along the chain refuse the fourth
// attempt with nothing carved. Every link must land on a carved denied
// event — a chain that names a granted attempt, an uncarved name, or a
// loop is a forgery of the asking.
func (r *Runtime) checkRetryChain(prayer spec.Prayer) error {
	return checkRetryChainFrom(prayer, r.deniedPrayer)
}

func checkRetryChainFrom(prayer spec.Prayer, deniedPrayer func(spec.PrayerID) (spec.PrayerID, error)) error {
	if prayer.RetriesOf == "" {
		return nil
	}
	denials := 0
	referenced := prayer.RetriesOf
	seen := make(map[spec.PrayerID]struct{})
	for {
		if referenced == prayer.IntentID {
			return fmt.Errorf("kernel: prayer %q retries itself", prayer.IntentID)
		}
		if _, loop := seen[referenced]; loop {
			return fmt.Errorf("kernel: prayer %q names a retry chain that loops", prayer.IntentID)
		}
		seen[referenced] = struct{}{}
		next, err := deniedPrayer(referenced)
		if err != nil {
			return err
		}
		denials++
		if denials >= retryDenialLimit {
			return fmt.Errorf("kernel: prayer %q retries beyond the bound of %d denials",
				prayer.IntentID, retryDenialLimit)
		}
		if next == "" {
			return nil
		}
		referenced = next
	}
}

var errRetryTargetMissing = errors.New("no denied event records")

// deniedPrayer answers one link of a retry chain from the stone: the
// referenced prayer's adjudication and its own retry reference.
func (r *Runtime) deniedPrayer(referenced spec.PrayerID) (spec.PrayerID, error) {
	r.kernel.historyMu.Lock()
	answer, found := r.kernel.refreshHistory().adjudicated[referenced]
	r.kernel.historyMu.Unlock()
	if !found {
		return "", fmt.Errorf("kernel: prayer %q retries an attempt %w", referenced, errRetryTargetMissing)
	}
	if answer.granted {
		return "", fmt.Errorf("kernel: prayer %q retries a granted attempt", referenced)
	}
	return answer.retriesOf, nil
}

// deriveAuditDraw binds one prayer's entropy draw to its identities: the
// audit that will carry the lot, the consumer the audit will name, and the
// lot itself, all derived from the same predicted parents. The live staging,
// the replay's refusal fallback, and the replay's re-execution all need this
// one derivation, and a fourth spelling of it would be a fourth opinion on
// what a draw is.
func (r *Runtime) deriveAuditDraw(
	law spec.LawDeclaration,
	prayer spec.Prayer,
	cause spec.EventID,
	stream spec.EntropyStreamDeclaration,
) (runtimeDraw, error) {
	standing, err := r.prayerStanding(prayer)
	if err != nil {
		return runtimeDraw{}, err
	}
	state := r.executionStateFor(standing, prayer.RequestedAt, nil)
	parents, err := r.predictedParents(law, prayer, cause, state)
	if err != nil {
		return runtimeDraw{}, err
	}
	auditID, err := DeriveEventID(r.run, parents, prayer.IntentID, "entropy.drawn",
		string(prayer.VerbID), prayer.RequestedAt)
	if err != nil {
		return runtimeDraw{}, err
	}
	consumer, err := DeriveEventID(r.run, r.groundedParents(append(parents, auditID)),
		prayer.IntentID, "granted", string(prayer.VerbID), prayer.RequestedAt)
	if err != nil {
		return runtimeDraw{}, err
	}
	lot, err := r.draw(stream, prayer.IntentID, parents, consumer)
	if err != nil {
		return runtimeDraw{}, err
	}
	return runtimeDraw{lot: lot, auditID: auditID, consumer: consumer, parents: parents}, nil
}

// prepareAuditDeed stages the entropy.drawn deed for one derived draw. It is
// staged, never committed, here: the adjudication decides whether it stands.
func (r *Runtime) prepareAuditDeed(draw runtimeDraw, prayer spec.Prayer, cause spec.EventID) error {
	pending, err := r.prepareDeed(deedInput{
		EventID: draw.auditID, Cause: cause, Parents: draw.parents, Moment: prayer.RequestedAt,
		Type: "entropy.drawn", Origin: prayer.Origin,
		Payload: spec.EntropyDrawnEvent{Lot: draw.lot, ConsumedBy: draw.consumer},
	})
	if err != nil {
		return err
	}
	r.pending = pending
	return nil
}

// stageEntropyDraw stages the entropy.drawn audit that must stand before a
// drawing deed's adjudication. The drawn lot is held for the deed's own
// staging; the caller stages the deed, which commits the audit first when the
// adjudication grants, and sets it down uncommitted when it refuses — a
// refusal consumes no draw. A prayer that draws nothing stages nothing.
func (r *Runtime) stageEntropyDraw(prayer spec.Prayer, cause spec.EventID) error {
	r.held = nil
	if prayer.Origin != spec.OriginWorldDriver && prayer.Origin != spec.OriginResidentWill {
		return nil
	}
	law, governed := r.lawsByVerb[prayer.VerbID]
	if !governed {
		return fmt.Errorf("kernel: prayer %q names ungoverned verb %q", prayer.IntentID, prayer.VerbID)
	}
	streams, err := r.entropyForPrayer(prayer, law)
	if err != nil {
		return err
	}
	if len(streams) > 1 {
		return fmt.Errorf("kernel: deed %q requests more than one audited draw", prayer.IntentID)
	}
	if len(streams) == 0 {
		return nil
	}
	draw, err := r.deriveAuditDraw(law, prayer, cause, streams[0])
	if err != nil {
		return err
	}
	r.held = &draw
	return r.stageAuditDeed(prayer, cause)
}

// stageAuditDeed prepares the entropy.drawn deed for the held draw.
func (r *Runtime) stageAuditDeed(prayer spec.Prayer, cause spec.EventID) error {
	if r.pending != nil {
		return errors.New("kernel: entropy audit refuses a pending transition")
	}
	if r.held == nil {
		return errors.New("kernel: entropy audit refuses a missing draw")
	}
	return r.prepareAuditDeed(*r.held, prayer, cause)
}

// lotsForConsumption answers the lot a prayer's law will consume, and the
// audit that inscribed it. The live run drew it in the staging above; the
// replay run reads it from the committed, verified audit — and a prayer whose
// audit is not yet re-executed draws the same lot in memory, which a refused
// prayer needs and a granted one will diverge on.
func (r *Runtime) lotsForConsumption(
	prayer spec.Prayer,
	law spec.LawDeclaration,
	cause spec.EventID,
) ([]spec.Lot, *spec.EventID, error) {
	if prayer.Origin != spec.OriginWorldDriver && prayer.Origin != spec.OriginResidentWill {
		return nil, nil, nil
	}
	streams, err := r.entropyForPrayer(prayer, law)
	if err != nil {
		return nil, nil, err
	}
	if len(streams) > 1 {
		return nil, nil, fmt.Errorf("kernel: deed %q requests more than one audited draw", prayer.IntentID)
	}
	if len(streams) == 0 {
		return nil, nil, nil
	}
	if !r.replay {
		if r.held == nil {
			return nil, nil, errors.New("kernel: the prayer drew nothing though its law declares a stream")
		}
		auditID := r.held.auditID
		return []spec.Lot{r.held.lot}, &auditID, nil
	}
	r.kernel.historyMu.Lock()
	auditID := r.kernel.refreshHistory().auditByCause[cause]
	r.kernel.historyMu.Unlock()
	if auditID != "" {
		deed, _ := r.kernel.stone.CarvedDeed(auditID)
		var payload spec.EntropyDrawnEvent
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			return nil, nil, fmt.Errorf("kernel: committed audit %s carries no entropy payload: %w", auditID, err)
		}
		return []spec.Lot{payload.Lot}, &auditID, nil
	}
	// No audit stands, so the live run refused the prayer; the refusal drew
	// the same lot only to drop it. The replay draws it the same way.
	draw, err := r.deriveAuditDraw(law, prayer, cause, streams[0])
	if err != nil {
		return nil, nil, err
	}
	return []spec.Lot{draw.lot}, nil, nil
}

func (r *Runtime) stagePrayer(prayer spec.Prayer, cause spec.EventID) error {
	law, governed := r.lawsByVerb[prayer.VerbID]
	if !governed {
		return fmt.Errorf("kernel: prayer %q names ungoverned verb %q", prayer.IntentID, prayer.VerbID)
	}
	standing, err := r.prayerStanding(prayer)
	if err != nil {
		return err
	}
	state := r.executionStateFor(standing, prayer.RequestedAt, nil)
	lots, auditID, err := r.lotsForConsumption(prayer, law, cause)
	if err != nil {
		return err
	}

	result, err := r.executor.Execute(prayer, *standing, prayer.RequestedAt, state, lots)
	if err != nil {
		return err
	}
	parents := r.parentsForReads(appendCause(prayer.CausalParents, cause), result.Reads)
	eventType := "granted"
	adjudication := string(prayer.VerbID)
	if !result.Granted() {
		eventType = "denied"
		adjudication = string(result.Denied)
		result.Writes = nil
		result.Lots = nil
		auditID = nil
		// A refusal consumes no draw: the staged audit is set down uncommitted.
		if r.pending != nil && r.pending.deed.Event.Type == "entropy.drawn" {
			r.pending = nil
		}
	}
	var eventID spec.EventID
	if result.Granted() && auditID != nil {
		parents = r.groundedParents(append(parents, *auditID))
		eventID, err = DeriveEventID(r.run, parents, prayer.IntentID, eventType, adjudication, prayer.RequestedAt)
		if err != nil {
			return err
		}
		if !r.replay {
			// The live run staged the audit in the step above; it stands
			// committed here, before its consumer, so the consuming deed
			// descends from a standing record and its checkpoint counts the
			// draw. The replay run's audit was verified and committed already.
			if r.pending == nil || r.pending.deed.Event.Type != "entropy.drawn" {
				return errors.New("kernel: the drawn audit is not staged before its deed")
			}
			if r.held != nil && r.held.consumer != eventID {
				return fmt.Errorf("kernel: the drawn lot's consumer %s diverges from the granted deed %s",
					r.held.consumer, eventID)
			}
			if _, err := r.commitPrepared(r.pending.deed); err != nil {
				return err
			}
		}
	} else {
		eventID, err = DeriveEventID(r.run, parents, prayer.IntentID, eventType, adjudication, prayer.RequestedAt)
		if err != nil {
			return err
		}
	}

	payload := any(map[string]any{
		"law_id": string(law.LawID), "prayer": prayer.Clone(), "writes": result.Writes,
	})
	if !result.Granted() {
		payload = map[string]any{
			"prayer": prayer.Clone(), "reason": string(result.Denied), "law_id": string(law.LawID),
		}
	}
	reads := make([]string, 0, len(result.Reads))
	for _, read := range result.Reads {
		if read.Path != "" {
			reads = append(reads, read.Path)
		}
	}
	sort.Strings(reads)
	pending, err := r.prepareDeed(deedInput{
		EventID: eventID, Cause: cause, Parents: parents, Moment: prayer.RequestedAt,
		Type: eventType, Origin: prayer.Origin, Payload: payload,
		Reads: reads, Writes: result.Writes, Entropy: auditID, Standing: standing,
	})
	if err != nil {
		return err
	}
	r.pending = pending
	return nil
}

func (r *Runtime) predictedParents(
	law spec.LawDeclaration,
	prayer spec.Prayer,
	cause spec.EventID,
	state genesis.ExecutionState,
) ([]spec.EventID, error) {
	parents := appendCause(prayer.CausalParents, cause)
	for _, path := range law.Reads {
		resolved, err := state.ResolveRead(path)
		// A read the world cannot answer is a fact about the world — the
		// adjudication will deny the prayer and the denied deed descends
		// from the reads that did resolve. Any other failure is a defect
		// in the asking, and it must stop the derivation rather than
		// silently answer for it.
		if errors.Is(err, genesis.ErrNoSuchFact) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("kernel: law %q read %q cannot be resolved: %w", law.LawID, path, err)
		}
		if resolved.Fact.Writer != "" {
			parents = append(parents, resolved.Fact.Writer)
		}
	}
	return r.groundedParents(parents), nil
}

func (r *Runtime) parentsForReads(offered []spec.EventID, reads []genesis.ResolvedFact) []spec.EventID {
	parents := append([]spec.EventID(nil), offered...)
	for _, read := range reads {
		if read.Fact.Writer != "" {
			parents = append(parents, read.Fact.Writer)
		}
	}
	return r.groundedParents(parents)
}

func (r *Runtime) groundedParents(parents []spec.EventID) []spec.EventID {
	return groundedParents(parents, r.kernel.genesis.EventID)
}

// groundedParents orders and de-duplicates the causal parents of a deed,
// grounding an empty set in the attested genesis, so that no deed may claim a
// first light that is not the world's own. The runtime's staging and the
// kernel's admission share it, because they must derive the same parents or
// they would admit different histories for one world.
func groundedParents(parents []spec.EventID, genesis spec.EventID) []spec.EventID {
	set := make(map[spec.EventID]struct{}, len(parents)+1)
	for _, parent := range parents {
		if parent != "" {
			set[parent] = struct{}{}
		}
	}
	if len(set) == 0 && genesis != "" {
		set[genesis] = struct{}{}
	}
	ordered := make([]spec.EventID, 0, len(set))
	for parent := range set {
		ordered = append(ordered, parent)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	return ordered
}

func (r *Runtime) entropyForPrayer(
	prayer spec.Prayer,
	law spec.LawDeclaration,
) ([]spec.EntropyStreamDeclaration, error) {
	selected := make(map[spec.StreamID]struct{})
	for _, effect := range law.Effects {
		var carrier struct {
			From string `json:"from"`
		}
		if json.Unmarshal(effect.Value, &carrier) == nil && strings.HasPrefix(carrier.From, "entropy.") {
			selected[spec.StreamID(strings.TrimPrefix(carrier.From, "entropy."))] = struct{}{}
		}
	}
	for _, driver := range r.drivers {
		if prayer.Origin != spec.OriginWorldDriver || driver.Origin != prayer.Origin || driver.Emits != prayer.VerbID {
			continue
		}
		id, err := deriveDriverPrayerID(r.run, driver.DriverID, prayer.RequestedAt)
		if err != nil {
			return nil, err
		}
		if id == prayer.IntentID && driver.Entropy != nil {
			selected[*driver.Entropy] = struct{}{}
		}
	}
	ids := make([]spec.StreamID, 0, len(selected))
	for id := range selected {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	streams := make([]spec.EntropyStreamDeclaration, 0, len(ids))
	for _, id := range ids {
		stream, present := r.streams[id]
		if !present {
			return nil, fmt.Errorf("kernel: prayer %q requests undeclared entropy stream %q", prayer.IntentID, id)
		}
		streams = append(streams, stream)
	}
	return streams, nil
}

func (r *Runtime) draw(
	stream spec.EntropyStreamDeclaration,
	prayer spec.PrayerID,
	parents []spec.EventID,
	consumer spec.EventID,
) (spec.Lot, error) {
	index, err := r.nextStreamIndex(stream.StreamID)
	if err != nil {
		return spec.Lot{}, err
	}
	return genesis.ArbitrateEntropy(genesis.EntropyArbitration{
		SeedCommitment: r.declaration.Genesis.SeedCommitment,
		RunID:          r.run, Stream: stream, PrayerID: prayer,
		CausalParents: append([]spec.EventID(nil), parents...),
		StreamIndex:   index,
		Consumer:      consumer,
	})
}

func (r *Runtime) nextStreamIndex(stream spec.StreamID) (uint64, error) {
	r.kernel.historyMu.Lock()
	index := r.kernel.refreshHistory()
	count, bad := index.draws[stream], index.firstBadDraw
	r.kernel.historyMu.Unlock()
	if bad != "" {
		// The first bad draw dominates every stream, just as it did when
		// every call decoded the whole slice. Decode its echo again so a
		// returned JSON error never becomes mutable index state.
		deed, _ := r.kernel.stone.CarvedDeed(bad)
		return r.nextStreamIndexFrom([]chronos.AionDecree{deed}, stream)
	}
	return r.entropyCounts[string(stream)] + count + 1, nil
}

// nextStreamIndexFrom answers the next stream index against a handed
// journal slice, so a caller that already holds one reading does not
// take another.
func (r *Runtime) nextStreamIndexFrom(deeds []chronos.AionDecree, stream spec.StreamID) (uint64, error) {
	base := r.entropyCounts[string(stream)]
	var count uint64
	for _, deed := range deeds {
		if deed.Event.Type != "entropy.drawn" {
			continue
		}
		var payload spec.EntropyDrawnEvent
		if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
			return 0, fmt.Errorf("kernel: carved audit %s carries no entropy payload: %w",
				deed.Event.EventID, err)
		}
		if payload.Lot.Request.StreamID == stream {
			count++
		}
	}
	return base + count + 1, nil
}

func (r *Runtime) currentEntropyPosition() uint64 {
	var base uint64
	for _, count := range r.entropyCounts {
		base += count
	}
	r.kernel.historyMu.Lock()
	committed := r.kernel.refreshHistory().drawsAll
	r.kernel.historyMu.Unlock()
	return base + committed
}

type deedInput struct {
	EventID spec.EventID
	Cause   spec.EventID
	Parents []spec.EventID
	Moment  spec.WorldMoment
	Type    string
	Origin  spec.IntentOrigin
	Payload any
	Reads   []string
	Writes  map[string]any
	Entropy *spec.EventID
	Effects *subjectEffects
	// Standing overrides the runtime's bound subject for deeds that answer
	// one prayer of one resident; nil means the run's own standing.
	Standing *genesis.SubjectBinding
}

func (r *Runtime) prepareDeed(input deedInput) (*runtimePending, error) {
	standing := r.deedStanding(input)
	basis := r.memoryBasis(standing.SelfID)
	cached := r.preparedMemory[standing.SelfID]
	if cached.standing != standing || cached.basis != basis {
		cached = preparedMemoryHead{}
	}
	snapshot := r.kernel.checkpointSnapshot()
	reading, checkpoint := r.preparationCheckpoint(standing.SelfID, cached.anchor, &snapshot)
	if !reading.Continues {
		delete(r.preparedMemory, standing.SelfID)
	}
	var foldedHead spec.Hash
	pending, err := r.prepareDeedAgainst(input, standing, reading.LastCheckpoint,
		func(deed chronos.AionDecree, writes map[string]any, effects *subjectEffects) ([]byte, spec.Hash, uint64, error) {
			return r.kernel.stageResolvedCheckpointWith(checkpoint, deed, writes, effects)
		},
		func() (spec.Hash, error) {
			head := cached.head
			if !reading.Continues {
				initial, err := basis.initialHead(standing.SelfID)
				if err != nil {
					return "", err
				}
				head = initial
			}
			var err error
			foldedHead, err = foldMemoryHead(head, basis.policy.Remembers(), func(yield func(spec.EventID, any) bool) {
				for _, percept := range reading.Percepts {
					if !yield(percept.EventID, percept.Value) {
						return
					}
				}
			})
			return foldedHead, err
		},
	)
	// The token belongs to the captured committed prefix, never to pending.
	// A refusal cannot replace a successful fold or seed a new one.
	if err == nil && reading.Anchor != (chronos.PreparationAnchor{}) {
		if r.preparedMemory == nil {
			r.preparedMemory = make(map[spec.SelfID]preparedMemoryHead)
		}
		r.preparedMemory[standing.SelfID] = preparedMemoryHead{
			standing: standing, basis: basis, anchor: reading.Anchor, head: foldedHead,
		}
	}
	return pending, err
}

func (r *Runtime) preparationCheckpoint(
	resident spec.SelfID, anchor chronos.PreparationAnchor, snapshot *checkpointSnapshot,
) (chronos.PreparationReading, checkpointInput) {
	stone := r.kernel.stone
	if snapshot.stone == stone {
		reading := stone.DeedPreparationSince(r.run, resident, anchor)
		// A stone only appends. The same stone and count identify the
		// same prefix even if another writer has since extended it.
		if reading.Deeds == snapshot.deeds {
			return reading, snapshot.input()
		}
	}
	// A shared writer extended the prefix between reads (or the stone
	// changed). Take the whole checkpoint, head and percept projection
	// under one read lock; do not combine any part of the two readings.
	reading := stone.DeedPreparationSinceFor(r.run, resident, anchor, checkpointProjection)
	return reading, checkpointInput{
		retainedCount: uint64(reading.Deeds),
		entropyCount:  uint64(reading.Counts["entropy.drawn"]),
		records:       reading.Records,
	}
}

// prepareDeedFrom stamps one pending deed against a handed journal slice, so
// PrevStateHash, the checkpoint, and the percepts name one history.
func (r *Runtime) prepareDeedFrom(deeds []chronos.AionDecree, input deedInput) (*runtimePending, error) {
	standing := r.deedStanding(input)
	var head *spec.StateCheckpoint
	if len(deeds) > 0 {
		head = deeds[len(deeds)-1].Checkpoint
	}
	return r.prepareDeedAgainst(input, standing, head,
		func(deed chronos.AionDecree, writes map[string]any, effects *subjectEffects) ([]byte, spec.Hash, uint64, error) {
			return r.kernel.stageResolvedCheckpointFrom(deeds, deed, writes, effects)
		},
		func() (spec.Hash, error) { return r.priorMemoryHeadFrom(deeds, standing) },
	)
}

func (r *Runtime) deedStanding(input deedInput) genesis.SubjectBinding {
	if input.Standing != nil {
		return *input.Standing
	}
	return r.subject
}

func (r *Runtime) prepareDeedAgainst(
	input deedInput,
	standing genesis.SubjectBinding,
	head *spec.StateCheckpoint,
	stageCheckpoint func(chronos.AionDecree, map[string]any, *subjectEffects) ([]byte, spec.Hash, uint64, error),
	priorMemoryHead func() (spec.Hash, error),
) (*runtimePending, error) {
	parents, err := canonicalParents(input.Parents)
	if err != nil {
		return nil, err
	}
	payload, payloadHash, err := sealedPayload(input.Payload)
	if err != nil {
		return nil, err
	}
	writes, err := cloneWrites(input.Writes)
	if err != nil {
		return nil, err
	}
	wrote := sortedWritePaths(writes)
	reads := append([]string(nil), input.Reads...)
	sort.Strings(reads)
	// The deed names the state it found: the seal of the preceding deed's
	// checkpoint, the pending predecessor's when one stands staged, or the
	// seal of the unborn world for the first light. A deed that names its
	// prior state verifies hop by hop, without the whole history.
	prevState := genesis.EmptyStateSeal
	if r.pending != nil && r.pending.deed.Checkpoint != nil {
		prevState = r.pending.deed.Checkpoint.StateHash
	} else if head != nil {
		prevState = head.StateHash
	}
	subjects := []spec.SubjectRef{standingRef(standing)}
	if len(r.declaration.Genesis.Residents) == 0 && standing == (genesis.SubjectBinding{}) && input.Origin == spec.OriginWorldDriver {
		subjects = nil
	}
	deed := chronos.AionDecree{
		Event: spec.Decree{
			EventID: input.EventID, RunID: r.run, AionContentHash: r.realm.ContentHash(),
			CausalParents: parents, WorldTime: input.Moment,
			Subjects: subjects, Type: input.Type, Origin: input.Origin,
			VisibilityPolicy: defaultVisibility(input.Type, input.Origin, standing.SelfID), PayloadHash: payloadHash, PrevStateHash: prevState,
			Payload: payload,
		},
		Cause: input.Cause,
		Wrote: wrote, Read: reads, Entropy: input.Entropy,
	}
	checkpoint, stateHash, entropyPosition, err := stageCheckpoint(deed, writes, input.Effects)
	if err != nil {
		return nil, err
	}
	deed.Checkpoint = &spec.StateCheckpoint{
		EventID: input.EventID, WorldTime: input.Moment, StateHash: stateHash,
		EntropyPosition: entropyPosition,
	}
	pending := &runtimePending{deed: deed, writes: writes, checkpoint: checkpoint, effects: input.Effects}
	if err := r.attachPercept(pending, standing, input.EventID, input.Moment, priorMemoryHead); err != nil {
		return nil, err
	}
	return pending, nil
}

func (r *Runtime) stageGenesis() error {
	if r.pending != nil {
		return errors.New("kernel: genesis refuses a pending transition")
	}
	if r.kernel.consecrated {
		return errors.New("kernel: genesis is already present")
	}
	// One reading supplies the inheritance, the percepts and the revision
	// checked before inscription. Descendants require a verified prefix.
	deeds, revision, err := r.kernel.stone.FirstLightPrefix(r.lineage != nil)
	if err != nil {
		return fmt.Errorf("kernel: descendant refuses to begin on an unverified parent: %w", err)
	}
	// A descendant opens over a stone that already bears its parent's
	// deeds; what may not repeat is this run's own first light.
	for _, deed := range deeds {
		if deed.Event.RunID == r.run {
			return errors.New("kernel: genesis is already present")
		}
	}
	if r.lineage == nil && len(deeds) != 0 {
		return errors.New("kernel: genesis is already present")
	}
	checkpoint := r.declaration.Genesis.Checkpoint
	inheritedEntropy := uint64(0)
	eventID := spec.EventID(checkpoint.Ref)
	if r.lineage != nil {
		// A descendant's first light is its own, not the declaration's
		// checkpoint: two runs sharing one stone must not collide on the
		// primary genesis identity. The lineage names the parentage; the
		// derived identity names the run.
		derived, err := DeriveEventID(r.run, nil, spec.PrayerID(r.run),
			"administration.genesis", "descendant", checkpoint.At)
		if err != nil {
			return err
		}
		eventID = derived
	}
	payloadMap := map[string]any{
		"checkpoint_ref":     checkpoint.Ref,
		"declared_residents": r.declaration.Genesis.Residents,
	}
	digest, entry, err := r.declaration.DeclaredGenesisEntry()
	if err != nil {
		return fmt.Errorf("kernel: %w", err)
	}
	if digest != "" {
		payloadMap["past"] = digest
		payloadMap["begins_at"] = entry
	}
	if r.lineage != nil {
		payloadMap["lineage"] = map[string]any{
			"parent_run": string(r.lineage.parentRun),
			"reset_by":   string(r.lineage.resetBy),
		}
		// The descendant's inheritance is cut from the one reading taken
		// above: the memory lineage heads and the entropy positions the
		// shared stone had reached when this first light fell. The replay
		// restores these from the carved genesis, so a segment replay is
		// born to the exact standing the living child inherited instead
		// of to an empty stone.
		memory := r.memoryHeads
		if memory == nil {
			memory = make(map[string]spec.Hash, len(r.declaration.Genesis.Residents))
			for _, resident := range r.declaration.Genesis.Residents {
				head, err := r.priorMemoryHeadFrom(deeds, genesis.SubjectBinding{SelfID: resident.SelfID})
				if err != nil {
					return err
				}
				memory[string(resident.SelfID)] = head
			}
		}
		payloadMap["memory_lineage"] = memory
		entropy := r.entropyCounts
		if entropy == nil {
			entropy = make(map[string]uint64, len(r.streams))
			for _, stream := range r.streams {
				index, err := r.nextStreamIndexFrom(deeds, stream.StreamID)
				if err != nil {
					return err
				}
				entropy[string(stream.StreamID)] = index - 1
			}
		}
		payloadMap["entropy_position"] = entropy
		// How many deeds already stand on the shared stone. Segment
		// replay restores this as the position base, the same way it
		// restores entropy counts, so a later lease is not stamped with
		// the segment index.
		if r.replay {
			payloadMap["ledger_base"] = r.kernel.positionBase
		} else {
			payloadMap["ledger_base"] = uint64(len(deeds))
		}
		// The checkpoint records where the world's streams stand at this
		// first light — the lots the shared stone has drawn, not zero. A
		// descendant born after draws stands at the drawn position; the
		// replay recomputes the same standing from the inheritance.
		for _, count := range entropy {
			inheritedEntropy += count
		}
	}
	payload, payloadHash, err := sealedPayload(payloadMap)
	if err != nil {
		return err
	}
	facts := r.realm.InitialFacts()
	stateBytes, stateHash, err := r.kernel.state.PreviewGenesis(eventID, checkpoint.At, facts)
	if err != nil {
		return err
	}
	// The declared hash pins the first light's seal. A descendant's seal
	// differs by its derived identity — the replay's own checkpoint
	// comparison pins it instead.
	if r.lineage == nil && stateHash != checkpoint.StateHash {
		return fmt.Errorf("kernel: declared genesis state hash is %s, computed %s", checkpoint.StateHash, stateHash)
	}
	subjects := make([]spec.SubjectRef, 0, len(r.declaration.Genesis.Residents))
	residents := append([]spec.DeclaredResident(nil), r.declaration.Genesis.Residents...)
	sort.Slice(residents, func(i, j int) bool { return residents[i].SelfID < residents[j].SelfID })
	for _, resident := range residents {
		self, incarnation, entity := resident.SelfID, resident.IncarnationID, resident.EntityID
		subjects = append(subjects, spec.SubjectRef{SelfID: &self, IncarnationID: &incarnation, EntityID: &entity})
	}
	deed := chronos.AionDecree{
		Event: spec.Decree{
			EventID: eventID, RunID: r.run, AionContentHash: r.realm.ContentHash(),
			CausalParents: nil, WorldTime: checkpoint.At, Subjects: subjects,
			Type: "administration.genesis", Origin: spec.OriginAdministrative,
			VisibilityPolicy: defaultVisibility("administration.genesis", spec.OriginAdministrative, ""), PayloadHash: payloadHash,
			PrevStateHash: genesis.EmptyStateSeal, Payload: payload,
		},
		Wrote: sortedWritePaths(facts),
		Checkpoint: &spec.StateCheckpoint{
			EventID: eventID, WorldTime: checkpoint.At, StateHash: stateHash,
			EntropyPosition: inheritedEntropy,
		},
	}
	// Resolve the complete recipient set before staging any delivery. Omission
	// retains the original singleton, including its subjectless nil map.
	recipients := []genesis.SubjectBinding{r.subject}
	if r.declaration.Observation.GenesisDelivery == spec.GenesisDeliveryAllDeclared {
		recipients = make([]genesis.SubjectBinding, 0, len(residents))
		for _, resident := range residents {
			binding, err := declaredStanding(residents, resident.SelfID)
			if err != nil {
				return err
			}
			recipients = append(recipients, binding)
		}
	}
	pending := &runtimePending{deed: deed, writes: facts, checkpoint: stateBytes, genesis: true}
	if !r.replay {
		pending.firstLightRevision = &revision
	}
	var deliveries map[string]any
	for _, recipient := range recipients {
		// Each carrier shares only staged fact inputs; Render owns each result.
		carrier := &runtimePending{writes: facts, genesis: true}
		if err := r.attachPerceptFrom(deeds, carrier, recipient, eventID, checkpoint.At); err != nil {
			return err
		}
		for self, delivery := range carrier.deed.Percepts {
			if deliveries == nil {
				deliveries = make(map[string]any, len(recipients))
			}
			deliveries[self] = delivery
		}
	}
	pending.deed.Percepts = deliveries
	r.pending = pending
	return nil
}

// refuseCarvedGenesisPast is the replay correspondence for a declared past:
// the carved digest and entry must be the digest and entry scripture would
// carve again. A mismatch names both hashes; it is not an existence check
// on the key.
func (r *Runtime) refuseCarvedGenesisPast(carved chronos.AionDecree) error {
	digest, entry, err := r.declaration.DeclaredGenesisEntry()
	if err != nil {
		return fmt.Errorf("kernel: %w", err)
	}
	var echo struct {
		Past     spec.Hash `json:"past"`
		BeginsAt string    `json:"begins_at"`
	}
	if err := json.Unmarshal(carved.Event.Payload, &echo); err != nil {
		return fmt.Errorf("kernel: genesis payload cannot be read: %w", err)
	}
	if echo.Past != digest {
		return fmt.Errorf("kernel: genesis past %q does not match scripture %q", echo.Past, digest)
	}
	if echo.BeginsAt != entry {
		return fmt.Errorf("kernel: genesis begins at %q, scripture begins at %q", echo.BeginsAt, entry)
	}
	return nil
}

const initialMemoryHead spec.Hash = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

// attachPerceptFrom stamps the same percepts against a handed journal slice,
// so a caller that already holds one reading does not take another.
func (r *Runtime) attachPerceptFrom(
	deeds []chronos.AionDecree,
	pending *runtimePending,
	subject genesis.SubjectBinding,
	eventID spec.EventID,
	moment spec.WorldMoment,
) error {
	return r.attachPercept(pending, subject, eventID, moment, func() (spec.Hash, error) {
		return r.priorMemoryHeadFrom(deeds, subject)
	})
}

func (r *Runtime) attachPercept(
	pending *runtimePending,
	subject genesis.SubjectBinding,
	eventID spec.EventID,
	moment spec.WorldMoment,
	readPriorHead func() (spec.Hash, error),
) error {
	if subject.SelfID == "" {
		return nil
	}
	overlay := make(map[string]genesis.Fact, len(pending.writes))
	for path, value := range pending.writes {
		overlay[path] = genesis.Fact{Value: value, Writer: eventID, Moment: moment}
	}
	state := r.executionStateFor(&subject, moment, overlay)
	if pending.genesis {
		// This observation precedes the receipt. Ground its reserved facts in
		// the exact genesis being staged, without changing committed authority.
		state.genesisWriter = eventID
	}
	priorHead, err := readPriorHead()
	if err != nil {
		return err
	}
	canonical, err := r.observer.RenderCanonical(
		subject, moment, eventID, state.ResolveRead,
		func(path string) (uint64, error) { return r.observationDistance(path, state) },
		priorHead,
	)
	if err != nil {
		return err
	}
	owned, err := spec.CanonicalValue(json.RawMessage(canonical))
	if err != nil {
		return fmt.Errorf("kernel: observation delivery cannot be owned: %w", err)
	}
	pending.deed.Percepts = map[string]any{string(subject.SelfID): owned}
	return nil
}

// priorMemoryHead answers the memory lineage head the next delivery descends
// from. A world declaring memory mode "none" has no lineage at all: it hands
// the observer no head, and a receipt or an inherited head found in its own
// history is a contradiction between the declaration and the deed — a defect
// in this runtime, never a refusal addressed to the aion.
func (r *Runtime) priorMemoryHead(subject genesis.SubjectBinding) (spec.Hash, error) {
	return r.priorMemoryHeadFrom(r.kernel.stone.Deeds(), subject)
}

// priorMemoryHeadFrom walks a handed journal slice for the same head
// priorMemoryHead would answer, so a caller that already holds one reading
// does not take another.
func (r *Runtime) priorMemoryHeadFrom(deeds []chronos.AionDecree, subject genesis.SubjectBinding) (spec.Hash, error) {
	basis := r.memoryBasis(subject.SelfID)
	head, err := basis.initialHead(subject.SelfID)
	if err != nil {
		return "", err
	}
	return foldMemoryHead(head, basis.policy.Remembers(), func(yield func(spec.EventID, any) bool) {
		for _, deed := range deeds {
			if value, present := deed.Percepts[string(subject.SelfID)]; present {
				if !yield(deed.Event.EventID, value) {
					return
				}
			}
		}
	})
}

type memoryBasis struct {
	policy    spec.MemoryEdict
	inherited spec.Hash
	stamped   bool
}

type preparedMemoryHead struct {
	standing genesis.SubjectBinding
	basis    memoryBasis
	anchor   chronos.PreparationAnchor
	head     spec.Hash
}

func (r *Runtime) memoryBasis(subject spec.SelfID) memoryBasis {
	inherited, stamped := r.memoryHeads[string(subject)]
	return memoryBasis{policy: r.declaration.Observation.MemoryPolicy, inherited: inherited, stamped: stamped}
}

func (basis memoryBasis) initialHead(subject spec.SelfID) (spec.Hash, error) {
	if basis.policy.Remembers() {
		if basis.stamped {
			return basis.inherited, nil
		}
		return initialMemoryHead, nil
	}
	// The empty inherited placeholder in a memoryless child is absence.
	// A nonempty inherited head is a contradiction before any deed is read.
	if basis.inherited != "" {
		return "", fmt.Errorf(
			`kernel: %s inherited a memory head in a world declaring memory mode "none"`, subject)
	}
	return "", nil
}

func foldMemoryHead(head spec.Hash, remembers bool, percepts iter.Seq2[spec.EventID, any]) (spec.Hash, error) {
	for event, value := range percepts {
		canonical, err := spec.CanonicalBytes(value)
		if err != nil {
			return "", fmt.Errorf("kernel: prior observation delivery cannot be canonical: %w", err)
		}
		var delivery genesis.ObservationDelivery
		if err := json.Unmarshal(canonical, &delivery); err != nil {
			return "", fmt.Errorf("kernel: prior observation delivery cannot be decoded: %w", err)
		}
		if !remembers {
			if delivery.MemoryReceipt != nil {
				return "", fmt.Errorf(
					`kernel: deed %s carries a memory write receipt in a world declaring memory mode "none"`,
					event)
			}
			continue
		}
		if delivery.MemoryReceipt == nil || delivery.MemoryReceipt.NewHead == "" {
			return "", errors.New("kernel: prior observation delivery carries no memory head")
		}
		head = delivery.MemoryReceipt.NewHead
	}
	return head, nil
}

func (r *Runtime) observationDistance(path string, state *runtimeExecutionState) (uint64, error) {
	if path == "world.time" || strings.HasPrefix(path, spec.SubjectRole+".") {
		return 0, nil
	}
	subjectLocation, err := state.ResolveRead(spec.SubjectRole + ".location")
	if err != nil {
		return 0, err
	}
	subjectLocationID, ok := subjectLocation.Fact.Value.(string)
	if !ok {
		return 0, errors.New("kernel: observation refuses a non-string subject location")
	}
	canonical, err := spec.CanonicalAddress(path)
	if err != nil {
		return 0, err
	}
	parts := strings.Split(canonical, ".")
	if len(parts) != 3 {
		return 0, fmt.Errorf("kernel: observation source %q has no entity", canonical)
	}
	entity := spec.EntityID(parts[1])
	sourceLocation, present := r.locations[entity]
	if !present {
		return 0, fmt.Errorf("kernel: observation source entity %q has no declared location", entity)
	}
	from, present := r.anchors[spec.LocationID(subjectLocationID)]
	if !present {
		return 0, fmt.Errorf("kernel: subject location %q has no spatial anchor", subjectLocationID)
	}
	to, present := r.anchors[sourceLocation]
	if !present {
		return 0, fmt.Errorf("kernel: source location %q has no spatial anchor", sourceLocation)
	}
	distanceSquared := big.NewInt(0)
	for _, pair := range [][2]int64{
		{from.XMillimetres, to.XMillimetres},
		{from.YMillimetres, to.YMillimetres},
		{from.ZMillimetres, to.ZMillimetres},
	} {
		term := new(big.Int).Sub(big.NewInt(pair[0]), big.NewInt(pair[1]))
		term.Mul(term, term)
		distanceSquared.Add(distanceSquared, term)
	}
	distance := new(big.Int).Sqrt(distanceSquared)
	if new(big.Int).Mul(new(big.Int).Set(distance), distance).Cmp(distanceSquared) < 0 {
		distance.Add(distance, big.NewInt(1))
	}
	if !distance.IsUint64() {
		return 0, errors.New("kernel: observation distance exceeds uint64 millimetres")
	}
	return distance.Uint64(), nil
}

// commitPending is for live authoring of the runtime's own staged deed. The
// caller holds the seal; there is no independent expected deed to compare.
func (r *Runtime) commitPending() (spec.InscriptionReceipt, error) {
	if r.pending == nil {
		return spec.InscriptionReceipt{}, errors.New("kernel: no compared transition is pending")
	}
	if r.replay {
		return spec.InscriptionReceipt{}, errors.New("kernel: replay requires a compared transition")
	}
	if _, err := spec.CanonicalBytes(normalizePreparedDeed(r.pending.deed)); err != nil {
		return spec.InscriptionReceipt{}, err
	}
	return r.inscribePrepared()
}

func (r *Runtime) commitPrepared(expected chronos.AionDecree) (spec.InscriptionReceipt, error) {
	if r.pending == nil {
		return spec.InscriptionReceipt{}, errors.New("kernel: no compared transition is pending")
	}
	if err := samePreparedDeed(expected, r.pending.deed); err != nil {
		return spec.InscriptionReceipt{}, err
	}
	return r.inscribePrepared()
}

// inscribePrepared writes the pending deed after its caller verifies it.
func (r *Runtime) inscribePrepared() (spec.InscriptionReceipt, error) {
	var (
		receipt spec.InscriptionReceipt
		err     error
	)
	if r.pending.genesis {
		receipt, err = r.kernel.consecrate(r.pending.deed, r.pending.firstLightRevision)
	} else {
		receipt, err = r.kernel.applyResolved(r.pending.deed, r.pending.writes, r.pending.effects)
	}
	if err != nil {
		return spec.InscriptionReceipt{}, err
	}
	// A retry can recover only a decision whose compared transition committed.
	if admission := r.pending.admission; admission != nil {
		r.kernel.RecordAdmission(admission.requestID, admission.decision)
	}
	r.advanceMaterialization(r.pending.deed.Event.EventID)
	r.pending = nil
	return receipt, nil
}

func normalizePreparedDeed(deed chronos.AionDecree) chronos.AionDecree {
	deed.Event.LedgerPosition = 0
	if deed.Checkpoint != nil {
		checkpoint := *deed.Checkpoint
		checkpoint.LedgerPosition = 0
		deed.Checkpoint = &checkpoint
	}
	return deed
}

func samePreparedDeed(expected, computed chronos.AionDecree) error {
	equal, err := spec.CanonicalEqual(normalizePreparedDeed(expected), normalizePreparedDeed(computed))
	if err != nil {
		return err
	}
	if !equal {
		return errors.New("kernel: commit refuses a deed other than the compared pending transition")
	}
	return nil
}

func sealedPayload(value any) (json.RawMessage, spec.Hash, error) {
	canonical, err := spec.CanonicalBytes(value)
	if err != nil {
		return nil, "", fmt.Errorf("kernel: event payload is not canonical: %w", err)
	}
	payload := json.RawMessage(canonical)
	digest, err := spec.CanonicalDigest(payload)
	if err != nil {
		return nil, "", fmt.Errorf("kernel: event payload cannot be sealed: %w", err)
	}
	return payload, digest, nil
}

// defaultVisibility answers the standing judgment the world declares for one
// event kind, in place of the constant every event once shared. The
// owner-ruled table: the resident's own acts and askings are open in action
// and sealed in intent — the payload reaches the doer through its percept
// delivery, never through the scroll; the draw seals itself from every eye
// but the auditor's; the terminal and the genesis open to the aion; the
// world's own effects open to its residents; the boundary seals itself to
// the aion alone.
func defaultVisibility(eventType string, origin spec.IntentOrigin, doer spec.SelfID) spec.VisibilityEdict {
	edict := spec.VisibilityEdict{
		Existence: spec.DisclosureDisclosed, Metadata: spec.DisclosureDisclosed,
		PayloadHash: spec.DisclosureDisclosed, Payload: spec.DisclosureSealed,
		Audience: spec.AudienceAion,
	}
	switch eventType {
	case "administration.genesis", "terminal":
		edict.Payload = spec.DisclosureDisclosed
	case "entropy.drawn":
		edict.Audience = spec.AudienceAuditor
	case "materialization.causal-demanded", "materialization.detail-committed",
		"materialization.refinement-proved", "materialization.activated":
		edict.Payload = spec.DisclosureDisclosed
		edict.Audience = spec.AudienceResident
	case "granted", "denied", "error",
		"prayer.world-driver", "prayer.world-law", "prayer.boundary",
		"prayer.resident-will", "prayer.administrative":
		edict.Audience = spec.AudienceResident
		if origin == spec.OriginBoundary {
			edict.Audience = spec.AudienceAion
			return edict
		}
		if doer != "" && origin == spec.OriginResidentWill {
			edict.Subjects = []spec.SelfID{doer}
		}
	}
	return edict
}

// standingRef renders one subject binding as the deed's subject reference.
func standingRef(subject genesis.SubjectBinding) spec.SubjectRef {
	self, incarnation, entity := subject.SelfID, subject.IncarnationID, subject.EntityID
	return spec.SubjectRef{SelfID: &self, IncarnationID: &incarnation, EntityID: &entity}
}

func sortedWritePaths(writes map[string]any) []string {
	paths := make([]string, 0, len(writes))
	for path := range writes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func cloneWrites(writes map[string]any) (map[string]any, error) {
	if len(writes) == 0 {
		return map[string]any{}, nil
	}
	owned, err := spec.CanonicalValue(writes)
	if err != nil {
		return nil, fmt.Errorf("kernel: an executor returned unowned writes: %w", err)
	}
	return owned.(map[string]any), nil
}

type runtimeExecutionState struct {
	runtime *Runtime
	moment  spec.WorldMoment
	overlay map[string]genesis.Fact
	// genesisWriter is the source of reserved facts. Only genesis observation
	// staging replaces the committed receipt's identity with its staged one.
	genesisWriter spec.EventID
	// subject overrides the runtime's bound standing for one prayer's
	// resolution, so the ordered phase may serve every declared resident of
	// the aion, not only the one the runtime was summoned for.
	subject *genesis.SubjectBinding
}

func (r *Runtime) executionState(moment spec.WorldMoment, overlay map[string]genesis.Fact) *runtimeExecutionState {
	return &runtimeExecutionState{
		runtime: r, moment: moment, overlay: overlay,
		genesisWriter: r.kernel.genesis.EventID,
	}
}

// executionStateFor resolves one prayer's reads under its own subject's
// standing.
func (r *Runtime) executionStateFor(subject *genesis.SubjectBinding, moment spec.WorldMoment, overlay map[string]genesis.Fact) *runtimeExecutionState {
	state := r.executionState(moment, overlay)
	state.subject = subject
	return state
}

// standing answers whose name and whose body this resolution speaks for: the
// resident whose prayer the ordered phase is serving, and the run's own bound
// resident when no prayer named one. Both the reserved identity reads and the
// subject component addresses ask here, so the two can never drift apart and
// answer for different residents in the same breath.
func (s *runtimeExecutionState) standing() genesis.SubjectBinding {
	if s.subject != nil {
		return *s.subject
	}
	return s.runtime.subject
}

func (s *runtimeExecutionState) ResolveRead(path string) (genesis.ResolvedFact, error) {
	switch path {
	case "world.time":
		// Preserve the existing signed scalar where it fits, without wrapping
		// the larger moments admitted by the unsigned world clock.
		var value any = uint64(s.moment)
		if s.moment <= math.MaxInt64 {
			value = int64(s.moment)
		}
		return genesis.ResolvedFact{Path: "world.time", Fact: genesis.Fact{
			Value: value, Writer: s.genesisWriter, Moment: s.moment,
		}}, nil
	case spec.SubjectSelfIDPath:
		return genesis.ResolvedFact{Path: spec.SubjectSelfIDPath, Fact: genesis.Fact{
			Value: string(s.standing().SelfID), Writer: s.genesisWriter,
		}}, nil
	case spec.SubjectIncarnationIDPath:
		return genesis.ResolvedFact{Path: spec.SubjectIncarnationIDPath, Fact: genesis.Fact{
			Value: string(s.standing().IncarnationID), Writer: s.genesisWriter,
		}}, nil
	}
	concrete, err := s.concrete(path)
	if err != nil {
		return genesis.ResolvedFact{}, err
	}
	if held, present := s.overlay[concrete]; present {
		return genesis.ResolvedFact{Path: concrete, Fact: held}, nil
	}
	held, err := s.runtime.kernel.Behold(concrete)
	if err != nil {
		return genesis.ResolvedFact{}, err
	}
	return genesis.ResolvedFact{Path: concrete, Fact: held}, nil
}

func (s *runtimeExecutionState) ResolveWrite(path string) (string, error) {
	if path == spec.SubjectSelfIDPath || path == spec.SubjectIncarnationIDPath || path == "world.time" {
		return "", fmt.Errorf("kernel: pseudo-address %q is read-only", path)
	}
	return s.concrete(path)
}

func (s *runtimeExecutionState) Validate(path string, value any) error {
	return s.runtime.kernel.state.ValidateValue(path, value)
}

func (s *runtimeExecutionState) concrete(path string) (string, error) {
	if strings.HasPrefix(path, spec.SubjectRole+".") {
		component := strings.TrimPrefix(path, spec.SubjectRole+".")
		if component == "" || strings.Contains(component, ".") {
			return "", fmt.Errorf("kernel: malformed subject address %q", path)
		}
		subject := s.standing()
		// A subjectless run answers a subject address with the same silence
		// it answers any fact that does not exist: no subject stands, so no
		// subject component does. A malformed address remains a defect.
		if subject.EntityID == "" {
			return "", fmt.Errorf("%w: %s", genesis.ErrNoSuchFact, path)
		}
		path = "entities." + string(subject.EntityID) + "." + component
	}
	return spec.CanonicalAddress(path)
}

// Scripture implements chronos.Reexecutor.
func (r *Runtime) Scripture() spec.Hash { return r.realm.ContentHash() }

// Consecrate prepares a fresh runtime for verification replay. Genesis remains
// uncommitted until its recomputed deed passes every replay comparison.
func (r *Runtime) Consecrate(checkpoint spec.GenesisCheckpoint) error {
	r.seal.Lock()
	defer r.seal.Unlock()
	if checkpoint != r.declaration.Genesis.Checkpoint {
		return errors.New("kernel: replay checkpoint does not equal summoned genesis")
	}
	if r.kernel.consecrated || r.kernel.stone.DeedCount() != 0 || r.pending != nil {
		return errors.New("kernel: replay runtime is not fresh")
	}
	r.replay = true
	return nil
}

// Reexecute stages the same computation used by live execution without
// committing its result.
func (r *Runtime) Reexecute(carved chronos.AionDecree) (chronos.AionDecree, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if !r.replay {
		return chronos.AionDecree{}, errors.New("kernel: live runtime refuses replay staging")
	}
	if r.failed != nil {
		return chronos.AionDecree{}, fmt.Errorf("kernel: replay refuses a failed run: %w", r.failed)
	}
	if r.pending != nil {
		return chronos.AionDecree{}, errors.New("kernel: replay already has a pending transition")
	}
	switch carved.Event.Type {
	case "administration.genesis":
		// A descendant's genesis carries its inheritance in its payload —
		// the lineage, the memory lineage heads, and the entropy positions
		// the shared stone had reached when this first light fell. The
		// replay restores all three before re-staging, so the derived
		// identity recomputes to the same name and the run's segment is
		// born to the exact standings the living child inherited.
		var echo struct {
			Lineage *struct {
				ParentRun spec.RunID   `json:"parent_run"`
				ResetBy   spec.EventID `json:"reset_by"`
			} `json:"lineage"`
			Memory     map[string]spec.Hash `json:"memory_lineage"`
			Entropy    map[string]uint64    `json:"entropy_position"`
			LedgerBase uint64               `json:"ledger_base"`
		}
		if json.Unmarshal(carved.Event.Payload, &echo) == nil && echo.Lineage != nil {
			r.lineage = &runtimeLineage{parentRun: echo.Lineage.ParentRun, resetBy: echo.Lineage.ResetBy}
			r.memoryHeads = echo.Memory
			r.entropyCounts = echo.Entropy
			// The kernel's checkpoint envelope counts the draws its own
			// stone holds; the inherited draws stand on the parent's deeds
			// and are restored as the base, so the envelope a segment
			// replay seals equals the seal the living run carved.
			for _, count := range echo.Entropy {
				r.kernel.entropyBase += count
			}
			r.kernel.positionBase = echo.LedgerBase
		}
		if err := r.refuseCarvedGenesisPast(carved); err != nil {
			return chronos.AionDecree{}, err
		}
		if err := r.stageGenesis(); err != nil {
			return chronos.AionDecree{}, err
		}
	case "prayer.world-driver", "prayer.world-law", "prayer.boundary",
		"prayer.resident-will", "prayer.administrative":
		var echo struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(carved.Event.Payload, &echo); err != nil {
			return chronos.AionDecree{}, fmt.Errorf("kernel: replay prayer cause: %w", err)
		}
		prayer, err := r.replayedPrayer(echo.Prayer)
		if err != nil {
			return chronos.AionDecree{}, err
		}
		var emission *driverEmission
		if prayer.Origin == spec.OriginWorldDriver {
			batch, err := r.replayDriverBatch(prayer.RequestedAt)
			if err != nil {
				return chronos.AionDecree{}, err
			}
			if batch.cursor >= len(batch.order) || batch.order[batch.cursor] != prayer.IntentID {
				return chronos.AionDecree{}, fmt.Errorf(
					"kernel: replay driver prayer %q violates the frozen moment order", prayer.IntentID)
			}
			batch.cursor++
			emission = batch.emissions[prayer.IntentID]
		} else if err := r.requireReplayDriversComplete(prayer.RequestedAt); err != nil {
			return chronos.AionDecree{}, err
		}
		if err := r.stagePrayerCause(prayer, emission); err != nil {
			return chronos.AionDecree{}, err
		}
	case "granted", "denied":
		// The adjudication's own cause names its kind: a boundary prayer's
		// cause makes it an admission decision, anything else makes it a
		// law's answer. The payload's shape never decides the dispatch —
		// two payloads of one shape would otherwise be two meanings of
		// one record.
		causeDeed, found := r.kernel.stone.CarvedDeed(carved.Cause)
		if !found {
			return chronos.AionDecree{}, fmt.Errorf("kernel: replay adjudication %s has no carved cause",
				carved.Event.EventID)
		}
		if causeDeed.Event.Type == "prayer.boundary" {
			var admissionEcho struct {
				RequestID string `json:"request_id"`
			}
			if err := json.Unmarshal(carved.Event.Payload, &admissionEcho); err != nil {
				return chronos.AionDecree{}, fmt.Errorf("kernel: replay admission payload: %w", err)
			}
			if err := r.stageAdmissionReplay(carved, admissionEcho.RequestID); err != nil {
				return chronos.AionDecree{}, err
			}
			break
		}
		var echo struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if err := json.Unmarshal(carved.Event.Payload, &echo); err != nil {
			return chronos.AionDecree{}, fmt.Errorf("kernel: replay prayer echo: %w", err)
		}
		prayer, err := r.replayCausePrayer(carved, echo.Prayer)
		if err != nil {
			return chronos.AionDecree{}, err
		}
		if err := r.stagePrayer(prayer, carved.Cause); err != nil {
			return chronos.AionDecree{}, err
		}
	case "terminal":
		if err := r.requireReplayDriversComplete(carved.Event.WorldTime); err != nil {
			return chronos.AionDecree{}, err
		}
		if err := r.stageTerminal(carved.Event.WorldTime); err != nil {
			return chronos.AionDecree{}, err
		}
		if r.pending == nil {
			return chronos.AionDecree{}, errors.New("kernel: replay found no matching terminal outcome")
		}
	case "entropy.drawn":
		if err := r.reexecuteEntropyAudit(carved); err != nil {
			return chronos.AionDecree{}, err
		}
	case "error":
		if err := r.reexecuteError(carved); err != nil {
			return chronos.AionDecree{}, err
		}
	default:
		if err := r.reexecuteMaterialization(carved); err != nil {
			return chronos.AionDecree{}, err
		}
	}
	// The returned checkpoint must not expose the retained candidate's seal.
	deed := r.pending.deed
	if deed.Checkpoint != nil {
		checkpoint := *deed.Checkpoint
		deed.Checkpoint = &checkpoint
	}
	if deed.Percepts != nil {
		owned, err := spec.CanonicalValue(deed.Percepts)
		if err != nil {
			return chronos.AionDecree{}, err
		}
		deed.Percepts = owned.(map[string]any)
	}
	return deed, nil
}

// reexecuteEntropyAudit recomputes one carved draw from the cause it names.
// Nothing of the carved audit is copied: the prayer, the law, the stream, and
// the state decide again, exactly as the live run did. A materialization draw
// is re-executed through its own sequence, which already recomputed the lot
// when the demand was re-executed.
func (r *Runtime) reexecuteEntropyAudit(carved chronos.AionDecree) error {
	if r.pending != nil {
		return errors.New("kernel: replay already has a pending transition")
	}
	if carved.Cause == "" {
		return errors.New("kernel: replay audit lacks its prayer cause")
	}
	causeDeed, found := r.kernel.stone.CarvedDeed(carved.Cause)
	if !found {
		return fmt.Errorf("kernel: replay audit cause: no such deed")
	}
	if causeDeed.Event.Type == materializationDemanded {
		return r.reexecuteMaterialization(carved)
	}
	var causePayload struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if err := json.Unmarshal(causeDeed.Event.Payload, &causePayload); err != nil {
		return fmt.Errorf("kernel: replay audit cause payload: %w", err)
	}
	prayer, err := r.replayedPrayer(causePayload.Prayer)
	if err != nil {
		return err
	}
	law, governed := r.lawsByVerb[prayer.VerbID]
	if !governed {
		return fmt.Errorf("kernel: replay audit names ungoverned verb %q", prayer.VerbID)
	}
	streams, err := r.entropyForPrayer(prayer, law)
	if err != nil {
		return err
	}
	if len(streams) != 1 {
		return fmt.Errorf("kernel: replay audit finds %d declared streams", len(streams))
	}
	draw, err := r.deriveAuditDraw(law, prayer, carved.Cause, streams[0])
	if err != nil {
		return err
	}
	if draw.auditID != carved.Event.EventID {
		return fmt.Errorf("kernel: replay audit diverges in identity: %s", draw.auditID)
	}
	return r.prepareAuditDeed(draw, prayer, carved.Cause)
}

// stageAdmissionReplay re-adjudicates one carved admission from the ark its
// prayer cause carried. Nothing of the carved decision is copied: the ark,
// the edict, and the replay state decide again, exactly as the live run did.
func (r *Runtime) stageAdmissionReplay(carved chronos.AionDecree, requestID string) error {
	if r.pending != nil {
		return errors.New("kernel: replay already has a pending transition")
	}
	if carved.Cause == "" {
		return errors.New("kernel: replay admission lacks its prayer cause")
	}
	var causePayload struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	causeDeed, found := r.kernel.stone.CarvedDeed(carved.Cause)
	if !found {
		return fmt.Errorf("kernel: replay admission cause: no such deed")
	}
	if err := json.Unmarshal(causeDeed.Event.Payload, &causePayload); err != nil {
		return fmt.Errorf("kernel: replay admission cause payload: %w", err)
	}
	var request admissionRequest
	if err := json.Unmarshal(causePayload.Prayer.Payload, &request); err != nil || request.RequestID != requestID {
		return fmt.Errorf("kernel: replay admission cause carries no matching request")
	}
	// Live retries carve no second decision; replay must refuse one.
	if _, recorded := r.kernel.RecordedAdmission(request.RequestID); recorded {
		return fmt.Errorf("kernel: replay admission request %q was already decided", request.RequestID)
	}
	decision, effects, bodyFacts, err := r.kernel.adjudicateAdmission(request.RequestID, request.Ark, r.kernel.admissions)
	if err != nil {
		return err
	}
	eventType := "denied"
	writes := map[string]any{}
	if decision.Accepted {
		eventType = "granted"
		writes = bodyFacts
		clear(r.preparedMemory)
		r.subject = genesis.SubjectBinding{
			SelfID:         decision.DestinationIncarnation.SelfID,
			IncarnationID:  decision.DestinationIncarnation.IncarnationID,
			MindEpochID:    *decision.MindEpochID,
			EntityID:       spec.EntityID(decision.DestinationIncarnation.BodyID),
			ProfileID:      r.declaration.Boundary.Admission.DestinationProfile,
			ContinuityRoot: request.Ark.ContinuityRoot,
		}
	}
	parents := r.parentsForReads(appendCause(causePayload.Prayer.CausalParents, carved.Cause), nil)
	eventID, err := DeriveEventID(r.run, parents, causePayload.Prayer.IntentID, eventType, "admission", carved.Event.WorldTime)
	if err != nil {
		return err
	}
	if eventID != carved.Event.EventID {
		return fmt.Errorf("kernel: replay admission diverges in identity: %s", eventID)
	}
	if decision.Accepted {
		decision.AdmissionEventID = eventID
	}
	pending, err := r.prepareDeed(deedInput{
		EventID: eventID, Cause: carved.Cause, Parents: parents, Moment: carved.Event.WorldTime,
		Type: eventType, Origin: spec.OriginBoundary,
		Payload: map[string]any{"request_id": requestID, "decision": decision},
		Writes:  writes, Effects: effects,
	})
	if err != nil {
		return err
	}
	pending.admission = &runtimeAdmission{requestID: requestID, decision: decision}
	r.pending = pending
	return nil
}

func (r *Runtime) replayedPrayer(prayer spec.Prayer) (spec.Prayer, error) {
	if err := prayer.Sanctify(); err != nil {
		return spec.Prayer{}, fmt.Errorf("kernel: replay refuses malformed prayer: %w", err)
	}
	if prayer.RunID != r.run {
		return spec.Prayer{}, fmt.Errorf("kernel: replay refuses prayer %q from another run", prayer.IntentID)
	}
	if prayer.Origin != spec.OriginWorldDriver {
		if prayer.Origin == spec.OriginResidentWill {
			if _, err := r.prayerStanding(prayer); err != nil {
				return spec.Prayer{}, fmt.Errorf(
					"kernel: replay prayer %q does not name a declared resident standing: %w",
					prayer.IntentID, err)
			}
		}
		return prayer.Clone(), nil
	}
	clock := r.declaration.Time.Clock
	declared := false
	for _, driver := range r.drivers {
		id, err := deriveDriverPrayerID(r.run, driver.DriverID, prayer.RequestedAt)
		if err != nil {
			return spec.Prayer{}, err
		}
		if id != prayer.IntentID {
			continue
		}
		declared = true
		if driver.Cadence == 0 || prayer.RequestedAt < clock.Start || prayer.RequestedAt > clock.End ||
			(uint64(prayer.RequestedAt)-uint64(clock.Start))%driver.Cadence != 0 {
			return spec.Prayer{}, fmt.Errorf("kernel: replay refuses off-cadence driver prayer %q", prayer.IntentID)
		}
		break
	}
	if !declared {
		return spec.Prayer{}, fmt.Errorf("kernel: replay refuses undeclared driver prayer %q", prayer.IntentID)
	}
	batch, err := r.replayDriverBatch(prayer.RequestedAt)
	if err != nil {
		return spec.Prayer{}, err
	}
	emission, present := batch.emissions[prayer.IntentID]
	if !present {
		return spec.Prayer{}, fmt.Errorf("kernel: replay refuses undeclared or off-trigger driver prayer %q", prayer.IntentID)
	}
	generated := spec.Prayer{
		IntentID: prayer.IntentID, RunID: r.run, Origin: emission.Driver.Origin,
		VerbID: emission.Driver.Emits, Targets: []string{}, Payload: json.RawMessage(`{}`),
		RequestedAt: prayer.RequestedAt, CausalParents: []spec.EventID{},
	}
	generated = generated.Clone()
	equal, err := spec.CanonicalEqual(prayer, generated)
	if err != nil || !equal {
		return spec.Prayer{}, fmt.Errorf("kernel: replay refuses forged driver prayer %q", prayer.IntentID)
	}
	return generated, nil
}

func (r *Runtime) replayDriverBatch(moment spec.WorldMoment) (*replayDriverBatch, error) {
	if r.replayDrivers == nil {
		r.replayDrivers = make(map[spec.WorldMoment]*replayDriverBatch)
	}
	if batch := r.replayDrivers[moment]; batch != nil {
		return batch, nil
	}
	clock := r.declaration.Time.Clock
	if moment < clock.Start || moment > clock.End {
		return nil, fmt.Errorf("kernel: replay driver moment %d lies outside the declared clock", moment)
	}
	ranked, emissions, err := r.prayersForMoment(moment, nil)
	if err != nil {
		return nil, err
	}
	ordered, err := OrderPrayers(moment, ranked)
	if err != nil {
		return nil, err
	}
	order := make([]spec.PrayerID, 0, len(ordered))
	for _, rankedPrayer := range ordered {
		order = append(order, rankedPrayer.Prayer.IntentID)
	}
	batch := &replayDriverBatch{emissions: emissions, order: order}
	r.replayDrivers[moment] = batch
	return batch, nil
}

func (r *Runtime) requireReplayDriversComplete(moment spec.WorldMoment) error {
	batch, err := r.replayDriverBatch(moment)
	if err != nil {
		return err
	}
	if batch.cursor != len(batch.order) {
		return fmt.Errorf("kernel: replay moment %d omits %d declared driver prayers",
			moment, len(batch.order)-batch.cursor)
	}
	return nil
}

// Commit makes only the already-compared pending transition authoritative.
func (r *Runtime) Commit(carved chronos.AionDecree) error {
	r.seal.Lock()
	defer r.seal.Unlock()
	_, err := r.commitPrepared(carved)
	if err != nil {
		return err
	}
	// A compared, committed error terminates this run in replay as it did
	// live. Restore process control only; the existing checkpoint is unchanged.
	if carved.Event.Type == "error" && carved.Event.RunID == r.run {
		r.failedEvent = carved.Event.EventID
		r.failed = fmt.Errorf("kernel: run %s terminated at error event %s", r.run, r.failedEvent)
	}
	return nil
}

// Percepts returns the recomputed pending delivery, never the carved copy.
func (r *Runtime) Percepts(carved chronos.AionDecree) (map[string]any, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.pending == nil || r.pending.deed.Event.EventID != carved.Event.EventID {
		return nil, errors.New("kernel: percept request does not name the pending deed")
	}
	if r.pending.deed.Percepts == nil {
		return map[string]any{}, nil
	}
	owned, err := spec.CanonicalValue(r.pending.deed.Percepts)
	if err != nil {
		return nil, err
	}
	return owned.(map[string]any), nil
}

// Checkpoint renders the pending prospective state during comparison and the
// committed state otherwise.
func (r *Runtime) Checkpoint() ([]byte, spec.Hash, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.pending != nil {
		return append([]byte(nil), r.pending.checkpoint...), r.pending.deed.Checkpoint.StateHash, nil
	}
	return r.kernel.Checkpoint()
}

// EntropyPosition includes a pending audit because replay compares before Commit.
func (r *Runtime) EntropyPosition() uint64 {
	r.seal.Lock()
	defer r.seal.Unlock()
	position := r.currentEntropyPosition()
	if r.pending != nil && r.pending.deed.Event.Type == "entropy.drawn" {
		position++
	}
	return position
}

// History returns immutable echoes of the run's v3 ledger as a world's
// history, or no verses when the stone is unverified or the world declared
// that nothing watches.
//
// Every unmet condition refuses and none is skipped silently: the stone
// must be verified (born live in this process, or a successful verification
// replay), and a world that declared gaze none does not hand its deeds to
// a reader. The exported signature has no error, so refusal is an empty
// answer that cannot name a forged deed or the gaze word. Raised bytes are
// not history until replay. Replay reads the stone directly and does not
// come through this door.
// HeadDeed and DeedCount answer the grant path's only two questions about the
// stone: what the last deed recorded, and how many there are. History() answers
// them too, by copying every deed and indexing the last — 975us and 1.32 MB at
// 259 deeds, to read one int64 and a length.
//
// The two guards below are History()'s, unchanged. A caller that reached the
// head without them would be reading a stone that was never verified, which is
// the one thing this method must not let happen.
func (r *Runtime) HeadDeed() (chronos.AionDecree, bool) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return chronos.AionDecree{}, false
	}
	if err := r.kernel.stone.RequireVerifiedHistory(); err != nil {
		return chronos.AionDecree{}, false
	}
	return r.kernel.stone.HeadDeed()
}

// DeedCount is History()'s length without its copy.
func (r *Runtime) DeedCount() int {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return 0
	}
	if err := r.kernel.stone.RequireVerifiedHistory(); err != nil {
		return 0
	}
	return r.kernel.stone.DeedCount()
}

func (r *Runtime) History() []chronos.AionDecree {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return nil
	}
	if err := r.kernel.stone.RequireVerifiedHistory(); err != nil {
		return nil
	}
	return r.kernel.stone.Deeds()
}

// refuseWatchlessWorld names the world's own gaze word. An omitted gaze is
// not this door; replay and reconstruction do not call it.
func (r *Runtime) refuseWatchlessWorld() error {
	if !r.declaration.Observation.DeclaresNoGaze() {
		return nil
	}
	return fmt.Errorf("kernel: the world declared gaze %q; nothing watches", spec.GazeNone)
}

// UnconsumedCause reports the first prayer cause the replayed stone leaves
// unanswered — a prayer with no later decision or error. By the time the
// replay asks, every deed has been re-executed, compared, and committed, so
// the replayed stone and the carved history share one whole — the answer
// names a property of the history itself.
func (r *Runtime) UnconsumedCause() (spec.EventID, bool) {
	first, count := r.unconsumedCauses()
	return first, count != 0
}

func (r *Runtime) unconsumedCauses() (spec.EventID, int) {
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.kernel.stone.UnconsumedCauses()
}

// Verify reexecutes this runtime's stone through a caller-supplied fresh
// runtime summoned from the same scripture.
func (r *Runtime) Verify(fresh *Runtime) (*chronos.Verification, error) {
	if fresh == nil {
		return nil, errors.New("kernel: verification refuses a missing fresh runtime")
	}
	if fresh == r {
		return nil, errors.New("kernel: verification refuses the runtime that authored the history")
	}
	r.seal.Lock()
	failed := r.failed
	failedEvent := r.failedEvent
	poisoned := r.kernel.poisoned
	stone := r.kernel.stone
	checkpoint := r.declaration.Genesis.Checkpoint
	r.seal.Unlock()
	// A verification would dress a broken history in proof. A run sealed as
	// failed without a voiced termination holds the cause it orphaned — a
	// torn history — and a kernel poisoned by a write failure has lost its
	// authority; both are refused before a single deed is re-executed. A
	// failure that inscribed its error event is complete, and the replay is
	// the evidence the event claims.
	if failed != nil && failedEvent == "" {
		return nil, fmt.Errorf("kernel: a failed run refuses verification: %w", failed)
	}
	if poisoned {
		return nil, errors.New("kernel: a poisoned kernel refuses verification")
	}
	return stone.Verify(fresh, checkpoint)
}

// Behold returns an owned fact echo. A world that declared that nothing
// watches is refused for that word. Replay reads through the kernel, not
// this door.
func (r *Runtime) Behold(path string) (genesis.Fact, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return genesis.Fact{}, err
	}
	state := r.executionState(r.currentWorldMoment(), nil)
	resolved, err := state.ResolveRead(path)
	return resolved.Fact, err
}

// AskWhy follows the runtime's attested ledger ancestry. A world that
// declared that nothing watches is refused for that word. Replay does
// not come through this door.
func (r *Runtime) AskWhy(path string, position spec.LedgerPosition) (*chronos.Why, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return nil, err
	}
	concrete, err := r.executionState(r.currentWorldMoment(), nil).concrete(path)
	if err != nil {
		return nil, err
	}
	return r.kernel.AskWhy(concrete, position)
}

// WhyEvent answers one recorded denial by its event id. It follows the same
// doors as AskWhy: a world that declared that nothing watches is refused for
// that word, and the kernel supplies the attested roots. Event ids are not
// fact addresses, so no concrete-address conversion stands between the caller
// and the stone.
func (r *Runtime) WhyEvent(event spec.EventID) (*chronos.DeedWhy, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return nil, err
	}
	return r.kernel.WhyEvent(event)
}

// Subjects answers a detached copy of the authoritative subject records.
// A world that declared that nothing watches is refused for that word:
// the exported signature has no error, and returning nil would panic
// callers that chain LeaseForRoot, so refusal is a new empty store.
// Replay does not come through this door.
func (r *Runtime) Subjects() *genesis.SubjectStore {
	r.seal.Lock()
	defer r.seal.Unlock()
	if err := r.refuseWatchlessWorld(); err != nil {
		return genesis.NewSubjectStore()
	}
	return r.kernel.Subjects()
}
