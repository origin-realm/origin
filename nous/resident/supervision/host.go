package supervision

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/origin-realm/origin/aether"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/diagnostics"
	"github.com/origin-realm/origin/proto/spec"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Observer receives only operational checkpoint names. It runs synchronously
// under the effect lock; it must not reenter Host. It is useful for telemetry
// and deterministic process-crash probes, not cognition or world authority.
type Observer func(string)

// closeOutcome is the published result of the one completed Host closure. A
// nil failure means that close was clean; a non-nil failure preserves every
// cause the first attempt joined.
type closeOutcome struct {
	failure error
}

// Host owns all mutable runtime, queue and store handles in one installation.
// Close shares the same lock as provider and world effects, so relinquishing
// ownership cannot race an in-flight effect. No raw runtime handle is exported.
type Host struct {
	mutex       sync.Mutex
	phaseMutex  sync.Mutex
	services    atomic.Pointer[operatingServices]
	telemetry   atomic.Pointer[diagnostics.Hub]
	activation  *fileActivation
	disk        *fileStore
	store       Store
	stone       *chronos.Ledger
	runtime     *kernel.Runtime
	state       State
	declaration spec.Realm
	observer    Observer
	failed      error
	closed      bool
	// population is the selected operational profile, pinned by validateConfig
	// before any effect and never rewritten. It is readable without the
	// lifetime lock that a parked phase may hold, so a profile check can never
	// block behind that phase.
	population bool
	// closeOutcome is published before the transition's Close returns and is
	// read without the lifetime mutex, so a Host that already completed its
	// closure answers immediately instead of waiting behind a refused phase
	// that still holds the phase lock.
	closeOutcome atomic.Pointer[closeOutcome]
}

// prepareOpen owns the trusted static inputs of one opening: it encodes,
// deep-copies and validates the configuration, and it refuses an unusable
// handle or a second observer. It touches no file and runs no callback, so a
// refused caller leaves the filesystem exactly as it was.
func prepareOpen(hosted *kernel.HostedRealm, config Config, observers []Observer) (Config, Observer, error) {
	if _, err := json.Marshal(config); err != nil {
		return Config{}, nil, fmt.Errorf("%w: configuration encoding: %v", ErrInvalid, err)
	}
	config = owned(config)
	if err := validateConfig(config); err != nil {
		return Config{}, nil, err
	}
	if hosted == nil || hosted.Realm() == nil || len(observers) > 1 {
		return Config{}, nil, ErrInvalid
	}
	// The configured roster is pinned to the actual declaration here, in the
	// preparation every opening shares: legacy Open, BindOperator's check, and
	// the guarded Create/Resume paths all refuse an omitted, additional,
	// duplicate, undeclared or ambiguous identity before custody, journals,
	// bootstrap, memory or provider access. A refused caller leaves the target
	// exactly as it was.
	if err := validatePopulationDeclaration(config, hosted.Realm().Realm()); err != nil {
		return Config{}, nil, err
	}
	if len(observers) == 0 {
		return config, nil, nil
	}
	return config, observers[0], nil
}

// ValidateOpen performs the same static configuration and declaration
// preparation as Open without acquiring custody, writing files or invoking
// providers. Success says only that these inputs are supported at preflight;
// it does not promise runtime, recovery or provider success.
func ValidateOpen(hosted *kernel.HostedRealm, config Config) error {
	_, _, err := prepareOpen(hosted, config, nil)
	return err
}

// Open is the legacy installation entry: it adopts an existing directory or
// creates a missing one, and it reports its original cause when the opening is
// refused. Its observable behaviour is unchanged by the guarded-open seam.
func Open(directory string, hosted *kernel.HostedRealm, config Config, observers ...Observer) (*Host, error) {
	config, observer, err := prepareOpen(hosted, config, observers)
	if err != nil {
		return nil, err
	}
	activation, err := acquire(directory)
	if err != nil {
		return nil, err
	}
	return openActivated(activation, directory, hosted, config, observer, nil, false)
}

// openActivated is the one installation-opening implementation behind both the
// legacy Open entry and the guarded operator paths. It requires an activation
// the caller already holds, and that is the whole point of the seam: a guarded
// caller can put its own read-only preflight inside the same uninterrupted
// OWNER interval, after custody is held and before any carrier is opened for
// append, any trusted callback runs, or any bootstrap/recovery effect begins.
// A preflight must therefore only read; it is the caller's promise, and the
// evidence for it is that no handle exists yet when it runs.
//
// joinCleanup selects the caller's failure contract. Legacy Open reports its
// original cause and nothing else; a guarded operator path joins the cleanup
// failure, because a retained OWNER is custody evidence its caller must see.
func openActivated(activation *fileActivation, directory string, hosted *kernel.HostedRealm, config Config, observer Observer, preflight func(*resumeImage) error, joinCleanup bool) (_ *Host, err error) {
	// The opened Host is a local, not the named result: a refusal returns nil
	// through the result while the deferred cleanup below still owns the one
	// constructed value it must close.
	host := &Host{activation: activation, declaration: hosted.Realm().Realm(), observer: observer,
		population: config.PopulationVersion != 0}
	defer func() {
		if err != nil {
			if cleanup := host.Close(); cleanup != nil && joinCleanup {
				// The cleanup cause keeps its own errors.Is/As chain: a caller
				// has to be able to tell a retained sentinel from a closed
				// handle from a filesystem refusal, and a generic sentinel or a
				// formatted string would erase exactly that.
				err = errors.Join(err, fmt.Errorf("opening cleanup: %w", cleanup))
			}
		}
	}()
	var image resumeImage
	if preflight != nil {
		if err = preflight(&image); err != nil {
			return nil, err
		}
	}
	if err = host.openOperations(filepath.Join(directory, "operations.jsonl"), &image); err != nil {
		return nil, err
	}
	host.store = host.disk
	host.state, err = host.store.Load()
	if err != nil {
		return nil, err
	}
	configHash, err := spec.CanonicalDigest(config)
	if err != nil {
		return nil, err
	}
	scripture := hosted.Realm().ContentHash()
	if host.state.Revision > 0 && (host.state.ConfigDigest != configHash || !equalValue(host.state.Config, config) || host.state.RunID != config.RunID || host.state.Scripture != scripture) {
		return nil, fmt.Errorf("%w: pinned installation configuration", ErrConflict)
	}
	if err := host.restoreServices(directory); err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "world.jsonl")
	inspected, original, cleanup, err := inspectedJournal(path)
	defer cleanup()
	if err != nil {
		return nil, err
	}
	history := []chronos.AionDecree{}
	if inspected != nil {
		history = inspected.Deeds()
	}
	if err := completedInstallationHistory(host.state, history); err != nil {
		return nil, err
	}
	if len(history) > 0 {
		if _, err = hosted.ResumeRuntime(config.RunID, config.GenesisSelf, inspected); err != nil {
			return nil, fmt.Errorf("%w: verification copy: %v", ErrHeld, err)
		}
	}
	if original != nil {
		current, readErr := readBounded(path)
		if readErr != nil || !bytes.Equal(current, original) {
			return nil, fmt.Errorf("%w: journal changed during inspection", ErrConflict)
		}
	}
	if err = activation.Check(); err != nil {
		return nil, err
	}
	if len(history) == 0 {
		host.stone, err = chronos.NewPersistentLedger(path)
		if err == nil {
			host.runtime, err = hosted.NewRuntimeOnStone(config.RunID, config.GenesisSelf, host.stone)
		}
	} else {
		host.stone, err = chronos.RecallFromJournal(path)
		if err == nil {
			host.runtime, err = hosted.ResumeRuntime(config.RunID, config.GenesisSelf, host.stone)
		}
	}
	if err != nil {
		return nil, err
	}
	if host.state.Revision == 0 {
		next := State{Version: StateVersion, RunID: config.RunID, Scripture: scripture, Config: config, ConfigDigest: configHash, Phases: []PhaseRecord{}, Boundaries: []Boundary{}, Memory: MemoryState{Root: spec.ZeroDigest, Records: []MemoryRecord{}, Acks: []MemoryAck{}}}
		if err = host.save(next, "installation"); err != nil {
			return nil, err
		}
	}
	if err = host.bootstrap(); err != nil {
		return nil, err
	}
	if err = host.validateSaved(); err != nil {
		return nil, err
	}
	if err = host.finishMemory(); err != nil {
		return nil, err
	}
	if err = host.finishCorrection(); err != nil {
		return nil, err
	}
	return host, nil
}

func (host *Host) usesOwnFileStore() bool {
	return host.disk != nil && host.store == host.disk
}

func (host *Host) save(next State, label string) error {
	return host.saveWithCopy(next, label, ownState)
}

func (host *Host) saveWithCopy(next State, label string, copyState func(State) State) error {
	if err := host.check(); err != nil {
		host.disk.discardWriteBase()
		return err
	}
	copyStarted := time.Now()
	next, err := readableCopy(copyState, next, "", 0)
	if err != nil {
		host.disk.discardWriteBase()
		return err
	}
	host.measured(diagnostics.OperationCopy, copyStarted, false)
	next.Version = StateVersion
	next.Revision = host.state.Revision + 1
	// The installation's file store keeps its own copy after syncing. Other
	// stores may retain this input or even replace themselves during Commit.
	private := host.usesOwnFileStore()
	if private {
		err = host.disk.commitOwned(host.state.Revision, next)
	} else {
		host.disk.discardWriteBase()
		err = host.store.Commit(host.state.Revision, next)
	}
	if errors.Is(err, errTooDeep) {
		// Refused before the first byte: nothing about the journal is unknown.
		return err
	}
	if err != nil {
		host.failed = errors.Join(ErrUnknown, err)
		return host.failed
	}
	if !private {
		next = ownState(next)
	}
	host.state = next
	if host.observer != nil {
		host.observer(label)
	}
	return nil
}

func (host *Host) check() error {
	if host.closed {
		return ErrNotOwner
	}
	if host.failed != nil {
		return host.failed
	}
	return host.activation.Check()
}

// terminalOutcome reports the published result of the one completed closure.
func (host *Host) terminalOutcome() (error, bool) {
	if outcome := host.closeOutcome.Load(); outcome != nil {
		return outcome.failure, true
	}
	return nil, false
}

// Close relinquishes lifetime custody at most once. The first completed attempt
// latches its terminal outcome: a clean close reports nil to every later call,
// and a failed close reports the same joined causes, because a retained OWNER
// is evidence about that attempt and not authority to repeat it. A Host that
// has not yet entered terminal closure is unchanged: a running phase still
// answers with ErrHeld before any closure action.
func (host *Host) Close() error {
	if outcome, done := host.terminalOutcome(); done {
		return outcome
	}
	if host.services.Load() != nil {
		if !host.phaseMutex.TryLock() {
			return ErrHeld
		}
		defer host.phaseMutex.Unlock()
	}
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if host.closed {
		// The one transition already started under another call. Report its
		// outcome once it exists; until then refuse instead of repeating any
		// resource or custody operation over handles that may be closed.
		if outcome, done := host.terminalOutcome(); done {
			return outcome
		}
		return ErrHeld
	}
	host.closed = true
	var errs []error
	if services := host.services.Load(); services != nil {
		services.mutex.Lock()
		if !services.closed {
			services.closed = true
			errs = append(errs, services.file.Close())
		}
		services.mutex.Unlock()
	}
	if host.stone != nil {
		errs = append(errs, host.stone.Release())
	}
	host.disk.discardWriteBase()
	if host.disk != nil && host.disk.file != nil {
		errs = append(errs, host.disk.file.Close())
	}
	// A failed close cannot prove quiescence of handles. Preserve the sentinel
	// and every joined cause for each later observation of this attempt.
	failure := errors.Join(errs...)
	if failure == nil {
		failure = host.activation.Close()
	}
	host.closeOutcome.Store(&closeOutcome{failure: failure})
	return failure
}

func (host *Host) Snapshot() State {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	return ownState(host.state)
}

// InstallationCut pins the durable operational head and world history of one
// physical installation. It carries no custody or authority to advance it.
type InstallationCut struct {
	directory      os.FileInfo
	revision       uint64
	operationsHead spec.Hash
	history        HistoryMark
}

// SnapshotAtCut captures a detached State and its verification cut together
// under the live Host's lock. The caller still owns and must close the Host
// before asking a separate reader to verify the cut.
func (host *Host) SnapshotAtCut() (State, InstallationCut, error) {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if err := host.check(); err != nil {
		return State{}, InstallationCut{}, err
	}
	if !host.usesOwnFileStore() {
		return State{}, InstallationCut{}, ErrInvalid
	}
	directory, err := verificationDirectoryInfo(filepath.Dir(host.activation.path))
	if err != nil {
		return State{}, InstallationCut{}, err
	}
	// The cut compares the physical history whether or not the realm exposes
	// History to observers. This mark is private to the verifier.
	mark, err := host.stone.DeedHeadMark()
	if err != nil {
		return State{}, InstallationCut{}, err
	}
	cut := InstallationCut{directory: directory, revision: host.state.Revision,
		operationsHead: host.disk.head, history: HistoryMark(mark)}
	return ownState(host.state), cut, nil
}

// An open-handle Stat captures directory identity now, not on a later path
// lookup when the saved cut is compared after relinquishing custody.
func verificationDirectoryInfo(path string) (os.FileInfo, error) {
	directory, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := directory.Stat()
	if closeErr := directory.Close(); closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	return info, err
}

func (host *Host) HistoryMark() HistoryMark {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	return host.historyMarkLocked()
}

// historyMarkLocked reads a fresh runtime mark with host.mutex already held.
func (host *Host) historyMarkLocked() HistoryMark {
	mark, err := host.runtime.HistoryMark()
	if err != nil {
		panic(err)
	}
	return HistoryMark(mark)
}

func bootstrapKinds(config Config) []string {
	if config.PopulationVersion == DeclaredPopulationVersion {
		return []string{"begin"}
	}
	return []string{"begin", "admission"}
}

func (host *Host) bootstrap() error {
	for index, kind := range bootstrapKinds(host.state.Config) {
		if index < len(host.state.Boundaries) && host.state.Boundaries[index].After != nil {
			continue
		}
		if index == len(host.state.Boundaries) {
			next := ownState(host.state)
			next.Boundaries = append(next.Boundaries, Boundary{Kind: kind, Before: historyMark(host.runtime.History())})
			if err := host.save(next, kind+"-started"); err != nil {
				return err
			}
		}
		boundary := host.state.Boundaries[index]
		if boundary.Kind != kind || historyMark(host.runtime.History()) != boundary.Before {
			return fmt.Errorf("%w: bootstrap effect is not proved absent", ErrHeld)
		}
		if err := host.check(); err != nil {
			return err
		}
		var result []chronos.AionDecree
		var decision *spec.AdmissionDecision
		if kind == "begin" {
			if _, err := host.runtime.Begin(); err != nil {
				host.failed = errors.Join(ErrHeld, err)
				return host.failed
			}
			result = host.runtime.History()[boundary.Before.Count:]
		} else {
			admitted, deeds, err := aether.SubmitAdmission(host.runtime, host.state.Config.AdmissionID, host.state.Config.Ark)
			if err != nil {
				host.failed = errors.Join(ErrHeld, err)
				return host.failed
			}
			if err := host.validateAdmission(admitted, nil); err != nil {
				return err
			}
			recorded, present := host.runtime.RecordedAdmission(host.state.Config.AdmissionID)
			if !present || !equalValue(recorded, admitted) {
				return fmt.Errorf("%w: recorded admission differs", ErrConflict)
			}
			result = deeds
			decision = &admitted
		}
		if host.observer != nil {
			host.observer(kind + "-effect-returned")
		}
		after := historyMark(host.runtime.History())
		if after.Count <= boundary.Before.Count || !equalValue(result, host.runtime.History()[boundary.Before.Count:]) {
			return fmt.Errorf("%w: bootstrap result suffix", ErrConflict)
		}
		next := ownState(host.state)
		next.Boundaries[index].After = &after
		next.Boundaries[index].ResultDigest = historyMark(result).Digest
		next.Boundaries[index].Decision = decision
		if err := host.save(next, kind+"-acknowledged"); err != nil {
			return err
		}
	}
	return nil
}

func (host *Host) eligibility(self spec.SelfID, limits SelectionLimits) (Eligibility, error) {
	return host.checkEligibility(self, limits, nil)
}

// Only recovery and ingestion may inspect standing after the last moment.
// Planning, admission and corrections still need an active lease and run.
func (host *Host) recordedEligibility(self spec.SelfID, limits SelectionLimits) (Eligibility, error) {
	if _, err := host.runtime.NextMoment(); errors.Is(err, kernel.ErrRunSealed) {
		if head, ok := host.runtime.HeadDeed(); ok && head.Event.Type == "terminal" && head.Event.Origin == spec.OriginWorldLaw &&
			head.Event.RunID == host.state.RunID && head.Event.AionContentHash == host.state.Scripture {
			return host.checkEligibility(self, limits, &head)
		}
	}
	return host.eligibility(self, limits)
}

func (host *Host) checkEligibility(self spec.SelfID, limits SelectionLimits, terminal *chronos.AionDecree) (Eligibility, error) {
	declaration := host.declaration
	eligibility := Eligibility{RunID: host.state.RunID, Scripture: host.state.Scripture, SelfID: self, Policy: declaration.Observation.MemoryPolicy, Limits: limits}
	switch {
	case self == host.state.Config.Ark.SelfID:
		if len(host.state.Boundaries) != 2 || host.state.Boundaries[1].After == nil {
			return Eligibility{}, ErrMemoryPolicy
		}
		recorded, present := host.runtime.RecordedAdmission(host.state.Config.AdmissionID)
		if !present {
			// Resume currently rebuilds the authoritative subject store but not
			// the live request cache. Recover only the exact acknowledged deed
			// from verified history; never retry admission or invent its epoch.
			var err error
			recorded, err = host.acknowledgedAdmission()
			if err != nil {
				return Eligibility{}, err
			}
		}
		if err := host.validateAdmission(recorded, terminal); err != nil {
			return Eligibility{}, err
		}
		if !equalValue(recorded, host.state.Boundaries[1].Decision) || recorded.DestinationIncarnation.SelfID != self {
			return Eligibility{}, fmt.Errorf("%w: admission differs from saved whole-operation evidence", ErrMemoryPolicy)
		}
		eligibility.IncarnationID = recorded.DestinationIncarnation.IncarnationID
		eligibility.MindEpochID = *recorded.MindEpochID
		eligibility.ImportedMemorySealed = recorded.ImportedMemorySealed
	case self == host.state.Config.GenesisSelf, host.populationMember(self):
		// A declared genesis standing answers its own incarnation and epoch
		// from the declaration. Membership only reaches declarations that the
		// pre-acquisition check already pinned to this roster; a configured
		// name never invents standing, and the delivery and receipt checks
		// below still decide whether the member is eligible for work.
		for _, declared := range declaration.Genesis.Residents {
			if declared.SelfID == self {
				eligibility.IncarnationID = declared.IncarnationID
				eligibility.MindEpochID = declared.MindEpochID
			}
		}
	}
	if err := validateEligibility(eligibility); err != nil {
		return Eligibility{}, err
	}
	request := resident.Request{SelfID: self, IncarnationID: eligibility.IncarnationID, MindEpochID: eligibility.MindEpochID}
	var delivery genesis.ObservationDelivery
	var err error
	if terminal != nil {
		delivery, err = resident.LatestRecordedDelivery(host.runtime, request)
	} else {
		_, delivery, err = resident.LatestDelivery(host.runtime, request)
	}
	if err != nil {
		return Eligibility{}, err
	}
	if (delivery.MemoryReceipt != nil) != eligibility.Policy.Remembers() {
		return Eligibility{}, ErrMemoryPolicy
	}
	return eligibility, nil
}

func (host *Host) acknowledgedAdmission() (spec.AdmissionDecision, error) {
	if len(host.state.Boundaries) != 2 || host.state.Boundaries[1].After == nil || host.state.Boundaries[1].Decision == nil {
		return spec.AdmissionDecision{}, ErrMemoryPolicy
	}
	ack := host.state.Boundaries[1]
	if !matchesMark(host.runtime.History(), *ack.After) {
		return spec.AdmissionDecision{}, ErrConflict
	}
	var decisions []spec.AdmissionDecision
	var causes int
	var causeID spec.EventID
	history := host.runtime.History()
	requestPayload, err := json.Marshal(map[string]any{"request_id": host.state.Config.AdmissionID, "ark": host.state.Config.Ark})
	if err != nil {
		return spec.AdmissionDecision{}, err
	}
	for _, deed := range host.runtime.History() {
		if deed.Event.EventID != ack.Decision.AdmissionEventID {
			continue
		}
		if deed.Event.Type != "granted" || deed.Event.Origin != spec.OriginBoundary || deed.Event.RunID != host.state.RunID || deed.Event.AionContentHash != host.state.Scripture {
			return spec.AdmissionDecision{}, ErrConflict
		}
		var payload struct {
			RequestID string                 `json:"request_id"`
			Decision  spec.AdmissionDecision `json:"decision"`
		}
		if json.Unmarshal(deed.Event.Payload, &payload) != nil || payload.RequestID != host.state.Config.AdmissionID || !equalValue(payload.Decision, ack.Decision) {
			return spec.AdmissionDecision{}, ErrConflict
		}
		causeID = deed.Cause
		expected := spec.Prayer{IntentID: spec.PrayerID("boundary." + host.state.Config.AdmissionID), RunID: host.state.RunID, Origin: spec.OriginBoundary, VerbID: "admission", Targets: []string{}, Payload: requestPayload, RequestedAt: deed.Event.WorldTime, CausalParents: []spec.EventID{}}
		for _, cause := range history {
			if cause.Event.EventID != causeID {
				continue
			}
			var request struct {
				Prayer spec.Prayer `json:"prayer"`
			}
			if cause.Event.Type != "prayer.boundary" || cause.Event.RunID != host.state.RunID || cause.Event.WorldTime != deed.Event.WorldTime || cause.Event.AionContentHash != host.state.Scripture || json.Unmarshal(cause.Event.Payload, &request) != nil || !equalValue(request.Prayer, expected) {
				return spec.AdmissionDecision{}, ErrConflict
			}
			causes++
		}
		decisions = append(decisions, payload.Decision)
	}
	if len(decisions) != 1 || causes != 1 || causeID == "" {
		return spec.AdmissionDecision{}, ErrConflict
	}
	return decisions[0], nil
}

// The recorded decision retains prospective incarnation/lease fields. The
// detached SubjectStore carries their post-inscription birth stamps. Require
// both sources to correspond instead of manufacturing stamps in the decision.
func (host *Host) validateAdmission(decision spec.AdmissionDecision, terminal *chronos.AionDecree) error {
	if !decision.Accepted || decision.RequestID != host.state.Config.AdmissionID || decision.AdmissionEventID == "" || decision.DestinationIncarnation == nil || decision.Lease == nil || decision.MindEpochID == nil {
		return fmt.Errorf("%w: incomplete admission: %s", ErrHeld, decision.Reason)
	}
	store := host.runtime.Subjects()
	incarnation, err := store.Incarnation(decision.DestinationIncarnation.IncarnationID)
	if err != nil {
		return err
	}
	lease, err := store.LeaseForRoot(host.state.Config.Ark.ContinuityRoot)
	if errors.Is(err, genesis.ErrNoLease) && terminal != nil {
		lease, err = store.Lease(decision.Lease.LeaseID)
		if err == nil {
			lease, err = leaseAtAdmission(lease, *terminal)
		}
	}
	if err != nil {
		return err
	}
	deed, found := host.runtime.ReadHistoryDeed(decision.AdmissionEventID)
	if !found || deed.Event.EventID != decision.AdmissionEventID {
		return ErrConflict
	}
	var payload struct {
		RequestID string                 `json:"request_id"`
		Decision  spec.AdmissionDecision `json:"decision"`
	}
	if deed.Event.Type != "granted" || deed.Event.Origin != spec.OriginBoundary || deed.Event.RunID != host.state.RunID || deed.Event.AionContentHash != host.state.Scripture || json.Unmarshal(deed.Event.Payload, &payload) != nil || payload.RequestID != host.state.Config.AdmissionID || !equalValue(payload.Decision, decision) {
		return ErrConflict
	}
	return admissionCorrespondence(decision, incarnation, lease, host.state.Config, host.declaration.Boundary.Admission.MemoryMode, host.declaration.Identity.AionID, deed.Event.LedgerPosition)
}

func (host *Host) validateSaved() error {
	if host.state.WorkAuthority != nil {
		if err := validateWorkRecovery(host.state, host.disk.file.Name(), host.runtime, host.declaration); err != nil {
			return err
		}
	}
	kinds := bootstrapKinds(host.state.Config)
	if len(host.state.Boundaries) != len(kinds) {
		return ErrConflict
	}
	for i, kind := range kinds {
		if host.state.Boundaries[i].Kind != kind || host.state.Boundaries[i].After == nil {
			return ErrConflict
		}
	}
	for _, member := range host.state.Config.Residents {
		if _, err := host.recordedEligibility(member.SelfID, member.Limits); err != nil {
			return err
		}
	}
	if err := validateMemoryState(host.state); err != nil {
		return err
	}
	for _, phase := range host.state.Phases {
		if phase.Plan.RunID != host.state.RunID || phase.Plan.Scripture != host.state.Scripture {
			return ErrConflict
		}
		for _, record := range phase.Attempts {
			if _, err := resident.Restore(host.runtime, record, func(uint64, resident.Record) error { return ErrConflict }); err != nil {
				return err
			}
		}
	}
	return nil
}

// Verify performs fresh deterministic verification replay. No provider is an
// input to this API, and saved answers are never queried again by verification.
func (host *Host) Verify(hosted *kernel.HostedRealm) error {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if err := host.check(); err != nil {
		return err
	}
	if err := completedInstallationHistory(host.state, host.runtime.History()); err != nil {
		return err
	}
	if err := verifyProgramAttempts(host.runtime, host.state); err != nil {
		return err
	}
	if host.state.WorkAuthority != nil {
		if err := validateWorkRecovery(host.state, host.disk.file.Name(), host.runtime, host.declaration); err != nil {
			return err
		}
	}
	fresh, err := hosted.NewRuntime(host.state.RunID, host.state.Config.GenesisSelf)
	if err != nil {
		return err
	}
	verification, err := host.runtime.Verify(fresh)
	if err != nil {
		return err
	}
	if !verification.Verified() {
		return fmt.Errorf("%w: replay divergence: %v", ErrConflict, verification.Divergence)
	}
	return nil
}

// Inspect returns local operational classification without reopening a world
// for advancement. Original journals remain untouched even on damaged input.
func Inspect(directory string) (Diagnosis, error) {
	state, _, _, err := loadStore(filepath.Join(directory, "operations.jsonl"))
	if err != nil {
		return Diagnosis{}, err
	}
	stone, _, cleanup, err := inspectedJournal(filepath.Join(directory, "world.jsonl"))
	defer cleanup()
	if err != nil {
		return Diagnosis{}, err
	}
	history := []chronos.AionDecree{}
	if stone != nil {
		history = stone.Deeds()
	}
	if _, err := readWorkStatus(state, filepath.Join(directory, "operations.jsonl")); err != nil {
		return Diagnosis{}, err
	}
	diagnosis := Diagnosis{HistoryCount: len(history), Status: PhasePlanning}
	if len(state.Phases) > 0 {
		phase := state.Phases[len(state.Phases)-1]
		diagnosis.PhaseID = phase.Plan.PhaseID
		diagnosis.ExpectedMoment = phase.Plan.ExpectedMoment
		diagnosis.Status = phase.Status
		diagnosis.Hold = phase.Hold
		diagnosis.Completed = phase.Completion != nil
	}
	if err := completedInstallationHistory(state, history); err != nil {
		diagnosis.Status = PhaseHeld
		if errors.Is(err, errMemoryCoverage) {
			// The paired world acknowledgement was proved before this failure.
			diagnosis.Hold = &Hold{Kind: HoldMemory, Reason: err.Error(), KnownHistoryCount: len(history)}
			diagnosis.RecoveryAdvice = "Local memory conflicts with recorded deliveries. Do not ask residents again, resubmit, or start a new turn."
			if diagnosis.Completed {
				diagnosis.RecoveryAdvice = "World acknowledgement recorded. " + diagnosis.RecoveryAdvice
			}
			return diagnosis, err
		}
		diagnosis.Completed = false
		diagnosis.Hold = &Hold{Kind: HoldEffectUnknown, Reason: err.Error(), KnownHistoryCount: len(history)}
		return diagnosis, err
	}
	if len(state.Phases) > 0 {
		for _, attempt := range state.Phases[len(state.Phases)-1].Attempts {
			if attempt.Phase == resident.PhaseProviderStarted {
				diagnosis.Status = PhaseHeld
				diagnosis.Hold = &Hold{Kind: HoldProviderUnknown, Reason: resident.ErrUnknown.Error(), KnownHistoryCount: len(history)}
				return diagnosis, errors.Join(ErrHeld, resident.ErrUnknown)
			}
			if attempt.Phase == resident.PhaseStopped {
				diagnosis.Status = PhaseHeld
				diagnosis.Hold = &Hold{Kind: HoldConflict, Reason: resident.ErrStopped.Error(), KnownHistoryCount: len(history)}
				return diagnosis, errors.Join(ErrHeld, resident.ErrStopped)
			}
		}
	}
	diagnosis.RecoveryAdvice = memoryAdvice(state, history)
	return diagnosis, nil
}

// InstallationVerification is the verified mark and, when requested, detached
// world readouts. It contains no live runtime, journal or provider handle.
type InstallationVerification struct {
	Mark     HistoryMark
	History  []chronos.AionDecree
	Subjects *genesis.SubjectStore
}

// VerifyInstallation replays an inspected copy without changing either
// original journal. It admits no provider and never completes pending work.
func VerifyInstallation(directory string, hosted *kernel.HostedRealm, config Config) (HistoryMark, error) {
	verified, err := verifyInstallation(directory, hosted, config, nil, false)
	return verified.Mark, err
}

// VerifyInstallationAtCut does the same cold verification but refuses a
// different installation cut. With readouts requested, History and Subjects
// come from that verification's replay and respect the runtime's gaze rules.
func VerifyInstallationAtCut(directory string, hosted *kernel.HostedRealm, config Config, expected InstallationCut, readouts bool) (InstallationVerification, error) {
	return verifyInstallation(directory, hosted, config, &expected, readouts)
}

func verifyInstallation(directory string, hosted *kernel.HostedRealm, config Config, expected *InstallationCut, readouts bool) (verified InstallationVerification, err error) {
	// Acquiring custody can create the directory. Check and own the whole
	// configuration just as Open does, before touching the requested path.
	config, _, err = prepareOpen(hosted, config, nil)
	if err != nil {
		return InstallationVerification{}, err
	}
	if expected != nil && expected.directory == nil {
		return InstallationVerification{}, ErrInvalid
	}
	activation, err := acquire(directory)
	if err != nil {
		return InstallationVerification{}, err
	}
	defer func() {
		if closeErr := activation.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
		if err != nil {
			verified = InstallationVerification{}
		}
	}()
	if expected != nil {
		info, err := verificationDirectoryInfo(directory)
		if err != nil {
			return InstallationVerification{}, err
		}
		if !os.SameFile(expected.directory, info) {
			return InstallationVerification{}, fmt.Errorf("%w: installation directory differs from captured cut", ErrConflict)
		}
	}
	operationsPath := filepath.Join(directory, "operations.jsonl")
	state, head, _, err := loadStore(operationsPath)
	if err != nil {
		return InstallationVerification{}, err
	}
	if state.Revision == 0 || !equalValue(state.Config, config) || state.Scripture != hosted.Realm().ContentHash() {
		return InstallationVerification{}, ErrConflict
	}
	if expected != nil && (state.Revision != expected.revision || head != expected.operationsHead) {
		return InstallationVerification{}, fmt.Errorf("%w: operations differ from captured cut", ErrConflict)
	}
	stone, _, cleanup, err := inspectedJournal(filepath.Join(directory, "world.jsonl"))
	defer func() {
		if closeErr := cleanup(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if err != nil {
		return InstallationVerification{}, err
	}
	if stone == nil {
		return InstallationVerification{}, ErrInvalid
	}
	if err := completedInstallationHistory(state, stone.Deeds()); err != nil {
		return InstallationVerification{}, err
	}
	if err := validateMemoryState(state); err != nil {
		return InstallationVerification{}, err
	}
	runtime, err := hosted.ResumeRuntime(config.RunID, config.GenesisSelf, stone)
	if err != nil {
		return InstallationVerification{}, err
	}
	if err := verifyProgramAttempts(runtime, state); err != nil {
		return InstallationVerification{}, err
	}
	if err := validateWorkRecovery(state, operationsPath, runtime, hosted.Realm().Realm()); err != nil {
		return InstallationVerification{}, err
	}
	mark, err := stone.DeedHeadMark()
	if err != nil {
		return InstallationVerification{}, err
	}
	if expected != nil && HistoryMark(mark) != expected.history {
		return InstallationVerification{}, fmt.Errorf("%w: world history differs from captured cut", ErrConflict)
	}
	verified.Mark = HistoryMark(mark)
	if readouts {
		verified.History = runtime.History()
		verified.Subjects = runtime.Subjects()
	}
	return verified, nil
}
