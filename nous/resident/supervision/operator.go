package supervision

// This file is the trusted operator boundary over an authored installation: it
// binds one real, caller-supplied kernel.HostedRealm and its owned configuration
// to a caller-retained identity, and it hands back one live custody session at a
// time. It adds no durable format, no capability token and no authority of its
// own; every durable decision below is the existing supervisor's, taken under
// the existing OWNER interval.
//
// The distinction it does add is intent. Create reserves a target that does not
// exist yet; Resume continues a target that does, and only at the exact
// externally retained cut the caller names. Neither mode adopts the other's
// installation: a Create refuses a populated target and a Resume refuses a
// missing or empty one, so a mistyped path cannot silently become a new world or
// an empty world.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

// OperatorIdentity is the caller's external expectation of one installation. It
// is mandatory and it is compared against the actual admitted realm and the
// supplied configuration before any carrier is touched. RunID, GenesisSelf,
// Scripture and ConfigDigest are all four required: a zero value is not a
// wildcard, it is an unusable expectation.
type OperatorIdentity struct {
	RunID        spec.RunID  `json:"run_id"`
	GenesisSelf  spec.SelfID `json:"genesis_self"`
	Scripture    spec.Hash   `json:"scripture"`
	ConfigDigest spec.Hash   `json:"config_digest"`
}

// OperatorCut is the caller's external expectation of one resumable cut: the
// operational revision, the service revision and the complete history mark.
// ServiceRevision zero says "this installation has no operating services"; it
// never means "accept whatever service state is there". The history mark carries
// count, digest and last event identity, so a cut is not satisfied by a digest
// alone.
type OperatorCut struct {
	OperationalRevision uint64      `json:"operational_revision"`
	ServiceRevision     uint64      `json:"service_revision"`
	History             HistoryMark `json:"history"`
}

// OperatorStop is the documented vocabulary of Advance boundaries.
type OperatorStop string

const (
	// StopInvocationBudget names the caller's own positive phase budget.
	StopInvocationBudget OperatorStop = "invocation-budget"
	// StopConfiguredCapacity names the installation's configured phase limit.
	StopConfiguredCapacity OperatorStop = "configured-capacity"
	// StopGrantExhausted names the current finite work grant being spent.
	StopGrantExhausted OperatorStop = "current-grant-exhausted"
	// StopRefused names a refusal or a failure: the accompanying error is real.
	StopRefused OperatorStop = "refused"
	// StopCancelled names a context cancelled at a checked boundary.
	StopCancelled OperatorStop = "cancelled"
)

// OperatorProgress is one Advance invocation's operational result. Completed
// counts phases this invocation drove to both their world effect and their
// memory acknowledgement; a held or partially acknowledged phase never counts.
// Replayed is true only when a fresh full verification replay actually ran and
// returned at this boundary. Nothing here is persistent state.
type OperatorProgress struct {
	Before    OperatorCut  `json:"before"`
	After     OperatorCut  `json:"after"`
	Completed int          `json:"completed"`
	Stop      OperatorStop `json:"stop"`
	Replayed  bool         `json:"fresh_replay_completed"`
}

// OperatorStatus is a read-only operational summary: the admitted identity, the
// current cut, the phase counts, and the existing service and work views when
// this installation has them.
type OperatorStatus struct {
	Identity            OperatorIdentity `json:"identity"`
	Cut                 OperatorCut      `json:"cut"`
	CompletedPhases     int              `json:"completed_phases"`
	ConfiguredRemaining int              `json:"configured_remaining_phases"`
	Services            *ServiceStatus   `json:"services,omitempty"`
	Work                *WorkStatus      `json:"work,omitempty"`
}

// OperatorBinding is one admitted installation's compiled authority: the
// captured kernel handle, a configuration this package owns, and the caller's
// externally supplied expectation. It holds no file and no custody, and it is
// immutable after binding, so it may be reused for many sessions.
//
// hosted is a private value copy of the handle, not the caller's object.
// kernel.HostedRealm is an exported struct whose methods dereference private
// state, so a caller that overwrites its own value after binding would retarget
// a binding that merely kept the caller's pointer. Copying the struct keeps the
// admitted installation this identity was checked against, while the callable
// closures the author installed stay shared, trusted and unduplicated.
type OperatorBinding struct {
	hosted   kernel.HostedRealm
	config   Config
	identity OperatorIdentity
	wait     time.Duration
	// probe is the one per-trial seam: it runs at the start of a guarded
	// interval, with custody already held and before any carrier is read or
	// opened, so a trial can observe the interval from inside it. Production
	// leaves it nil, it holds no state, and nothing global is involved.
	probe func() error
}

// observe runs the binding's trial seam when one is installed.
func (binding *OperatorBinding) observe() error {
	if binding.probe == nil {
		return nil
	}
	return binding.probe()
}

// OperatorSession is one live custody interval. The exported value is a thin
// handle onto privately owned state: copying it copies the reference, not the
// authority, so two copies cannot hold two custodians, and a closed session is
// closed for every copy.
type OperatorSession struct {
	state *operatorSessionState
}

// operatorSessionState owns the session's lifetime. One guard serializes every
// public operation, so an overlapping call refuses with ErrHeld instead of
// interleaving with the synchronous world work underneath it.
type operatorSessionState struct {
	mutex   sync.Mutex
	binding *OperatorBinding
	host    *Host
	closed  bool
	outcome error
}

// BindOperator joins an authored installation to the caller's expectation. It
// runs no runtime callback, provider or filesystem operation: it encodes, owns
// and structurally validates the configuration, then compares the caller's four
// expected fields against the configuration and the actual admitted realm.
//
// The handle itself is captured, not the replaceable exported view: later
// operations call methods on this exact *kernel.HostedRealm, so replacing the
// caller's variable or mutating the caller's configuration value afterwards
// cannot retarget an already bound session. Mutating the state of a trusted
// closure the caller installed is outside this guarantee, and so is anything
// the author's own implementations do.
func BindOperator(hosted *kernel.HostedRealm, config Config, expected OperatorIdentity) (*OperatorBinding, error) {
	if expected.RunID == "" || expected.GenesisSelf == "" || expected.Scripture == "" || expected.ConfigDigest == "" {
		return nil, fmt.Errorf("%w: operator identity", ErrInvalid)
	}
	owned, _, err := prepareOpen(hosted, config, nil)
	if err != nil {
		return nil, err
	}
	if expected.RunID != owned.RunID || expected.GenesisSelf != owned.GenesisSelf {
		return nil, fmt.Errorf("%w: expected run identity %s/%s", ErrConflict, expected.RunID, expected.GenesisSelf)
	}
	digest, err := spec.CanonicalDigest(owned)
	if err != nil {
		return nil, err
	}
	if digest != expected.ConfigDigest {
		return nil, fmt.Errorf("%w: expected configuration digest", ErrConflict)
	}
	if scripture := hosted.Realm().ContentHash(); scripture != expected.Scripture {
		return nil, fmt.Errorf("%w: expected scripture", ErrConflict)
	}
	captured := *hosted
	return &OperatorBinding{hosted: captured, config: owned, identity: expected}, nil
}

// realm returns the captured handle. Every operation in this file uses this
// copy rather than any caller-held value.
func (binding *OperatorBinding) realm() *kernel.HostedRealm {
	return &binding.hosted
}

// Identity reports the admitted identity this binding was checked against.
func (binding *OperatorBinding) Identity() OperatorIdentity {
	if binding == nil {
		return OperatorIdentity{}
	}
	return binding.identity
}

// WithCustodyWait returns a separate binding with a per-acquisition limit
// for an occupied OWNER. The default (and any nonpositive limit) is immediate
// refusal. This never retries an opening, recovery or action.
func (binding *OperatorBinding) WithCustodyWait(limit time.Duration) *OperatorBinding {
	if binding == nil {
		return nil
	}
	copy := *binding
	copy.wait = limit
	return &copy
}

// Create reserves one new installation at an absent explicit target under an
// existing ordinary parent. Nothing is created before the context, the binding
// and the target are judged, so a refused call leaves no directory behind. The
// reservation itself is one no-clobber directory creation; a failure after it
// leaves that directory and its evidence in place for diagnosis rather than
// deleting them to make a retry look fresh.
func (binding *OperatorBinding) Create(ctx context.Context, directory string) (*OperatorSession, error) {
	if binding == nil || binding.hosted.Realm() == nil {
		return nil, ErrInvalid
	}
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := operatorTarget(directory)
	if err != nil {
		return nil, err
	}
	parent := filepath.Dir(target)
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: target parent %q is not an existing ordinary directory", ErrConflict, parent)
	}
	if _, err := os.Lstat(target); err == nil {
		return nil, fmt.Errorf("%w: create refuses existing target %q", ErrConflict, target)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.Mkdir(target, 0700); err != nil {
		return nil, fmt.Errorf("%w: target reservation: %v", ErrConflict, err)
	}
	// The reserved directory is this call's own: the preflight below refuses a
	// target that already holds anything but this session's OWNER sentinel, so a
	// fresh installation can never merge with preexisting carrier bytes.
	return binding.open(ctx, target, func(*resumeImage) error {
		if err := binding.observe(); err != nil {
			return err
		}
		return requireOnlyOwner(target)
	})
}

// Resume continues an existing installation at the caller's exact cut. The
// target must already be an ordinary directory holding both carriers, and the
// caller's expectation must be nonzero in every field; a missing target or a
// missing carrier is a refusal, never a fresh installation.
// Failure after the read-only preflight also matches ErrUnknown: opening
// may already have performed recovery even if no session was returned.
func (binding *OperatorBinding) Resume(ctx context.Context, directory string, cut OperatorCut) (*OperatorSession, error) {
	if binding == nil || binding.hosted.Realm() == nil {
		return nil, ErrInvalid
	}
	if ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cut.OperationalRevision == 0 || cut.History.Count < 1 || cut.History.Digest == "" || cut.History.LastEventID == "" {
		return nil, fmt.Errorf("%w: resume cut", ErrInvalid)
	}
	target, err := operatorTarget(directory)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: resume refuses missing target %q", ErrConflict, target)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: resume target %q is not an ordinary directory", ErrConflict, target)
	}
	if err := requirePlainComponents(target); err != nil {
		return nil, err
	}
	accepted := false
	session, err := binding.open(ctx, target, func(image *resumeImage) error {
		if err := binding.observe(); err != nil {
			return err
		}
		err := binding.resumePreflight(target, cut, image)
		accepted = err == nil
		return err
	})
	if err != nil && accepted {
		err = errors.Join(ErrUnknown, err)
	}
	return session, err
}

// Inspect classifies one installation with this binding's real identity and
// configuration after live custody was relinquished. It adds no authority of its
// own: the existing inspector's custody rules, record classes and distinctions
// between stored facts and verified history are what the caller reads back.
func (binding *OperatorBinding) Inspect(ctx context.Context, directory string, access OperatorAccess) (Inspection, error) {
	return binding.inspect(ctx, directory, access, inspectExclusive)
}

// InspectSnapshot verifies the same bytes as Inspect, but releases custody
// after capturing and rechecking them, before replay. It describes only that
// captured cut. A concurrent operator may have advanced since then.
// Shared, caller-supplied callables must support concurrent replay.
func (binding *OperatorBinding) InspectSnapshot(ctx context.Context, directory string, access OperatorAccess) (Inspection, error) {
	return binding.inspect(ctx, directory, access, inspectSnapshot)
}

func (binding *OperatorBinding) inspect(ctx context.Context, directory string, access OperatorAccess, mode inspectionMode) (Inspection, error) {
	if binding == nil || binding.hosted.Realm() == nil {
		return Inspection{}, ErrInvalid
	}
	return inspectEvidence(ctx, directory, InspectionBinding{Hosted: binding.realm(), Config: binding.config}, access, binding.wait, mode)
}

// open runs the one guarded custody interval both modes share. The mode's
// preflight is read-only and runs after OWNER is held and before any carrier is
// opened for append, so the comparison and the append are one interval with no
// inspect-then-open gap between them. A cancellation observed after the
// synchronous opening returns produces no session: the opening may already have
// committed bootstrap or recovery effects, so the acquired host is closed and
// both causes are reported, leaving bound inspection as the caller's diagnosis.
func (binding *OperatorBinding) open(ctx context.Context, target string, preflight func(*resumeImage) error) (*OperatorSession, error) {
	config, observer, err := prepareOpen(binding.realm(), binding.config, nil)
	if err != nil {
		return nil, err
	}
	activation, err := acquireWithin(ctx, target, binding.wait)
	if err != nil {
		return nil, err
	}
	host, err := openActivated(activation, target, binding.realm(), config, observer, preflight, true)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, errors.Join(err, host.Close())
	}
	return &OperatorSession{state: &operatorSessionState{binding: binding, host: host}}, nil
}

// operatorTarget resolves one explicit installation path and refuses a link,
// junction or other reparse component above it. This is the trusted local
// filesystem model: it stops accidental aliasing, and it is not a claim about a
// hostile process replacing paths between two calls.
func operatorTarget(directory string) (string, error) {
	if directory == "" {
		return "", fmt.Errorf("%w: installation directory", ErrInvalid)
	}
	target, err := filepath.Abs(directory)
	if err != nil {
		return "", err
	}
	if err := requirePlainComponents(filepath.Dir(target)); err != nil {
		return "", err
	}
	return target, nil
}

// requireOnlyOwner refuses a reserved target that already holds anything other
// than the OWNER sentinel this session just created.
func requireOnlyOwner(directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != "OWNER" {
			return fmt.Errorf("%w: reserved target already holds %q", ErrConflict, entry.Name())
		}
	}
	return nil
}

// resumePreflight compares the target's persisted facts with the caller's
// unchanged expectation while custody is already held and before any append
// handle exists. It reads bounded copies: the operations carrier through the
// existing store reader, the world history through the existing inspection
// entry, and the service carrier through the existing service reader. It never
// creates or repairs a carrier, and it copies no authoritative journal anywhere.
func (binding *OperatorBinding) resumePreflight(target string, cut OperatorCut, image *resumeImage) error {
	operations := filepath.Join(target, "operations.jsonl")
	world := filepath.Join(target, "world.jsonl")
	for _, carrier := range []string{operations, world} {
		info, err := os.Lstat(carrier)
		if err != nil {
			return fmt.Errorf("%w: resume requires an existing %s: %v", ErrConflict, filepath.Base(carrier), err)
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s is not an ordinary file", ErrConflict, carrier)
		}
	}
	state, err := image.read(operations, binding.config.StoreFormat)
	if err != nil {
		return err
	}
	if state.Revision == 0 || state.Revision != cut.OperationalRevision {
		return fmt.Errorf("%w: expected operational revision %d, found %d", ErrConflict, cut.OperationalRevision, state.Revision)
	}
	if state.RunID != binding.identity.RunID || state.Scripture != binding.identity.Scripture || state.ConfigDigest != binding.identity.ConfigDigest || !equalValue(state.Config, binding.config) {
		return fmt.Errorf("%w: persisted installation identity", ErrConflict)
	}
	mark, err := InspectJournal(world)
	if err != nil {
		return err
	}
	if mark != cut.History {
		return fmt.Errorf("%w: expected history %+v, found %+v", ErrConflict, cut.History, mark)
	}
	return binding.compareServices(target, state, cut)
}

// compareServices matches the existing service carrier against the caller's
// expected service revision. Zero means absence: a binding without its carrier
// and a carrier without its binding are both refusals, because either one would
// make "no services were expected" unprovable.
func (binding *OperatorBinding) compareServices(target string, state State, cut OperatorCut) error {
	if state.Services == nil {
		for _, name := range []string{"services.jsonl", "services.head"} {
			if _, err := os.Stat(filepath.Join(target, name)); err == nil || !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("%w: orphan service evidence %s", ErrConflict, name)
			}
		}
		if cut.ServiceRevision != 0 {
			return fmt.Errorf("%w: expected service revision %d, found none", ErrConflict, cut.ServiceRevision)
		}
		return nil
	}
	services, err := readServices(filepath.Join(target, "services.jsonl"), *state.Services)
	if err != nil {
		return err
	}
	if cut.ServiceRevision == 0 || services.state.Revision != cut.ServiceRevision {
		return fmt.Errorf("%w: expected service revision %d, found %d", ErrConflict, cut.ServiceRevision, services.state.Revision)
	}
	return nil
}

// enter serializes one public session operation. A session that already closed
// answers with the not-owner refusal for every operation but Close, which
// reports its own recorded outcome.
func (session *OperatorSession) enter() (func(), error) {
	if session == nil || session.state == nil {
		return nil, ErrInvalid
	}
	state := session.state
	if !state.mutex.TryLock() {
		return nil, ErrHeld
	}
	if state.closed {
		state.mutex.Unlock()
		return nil, ErrNotOwner
	}
	return state.mutex.Unlock, nil
}

// PreparePhase freezes the explicitly selected one-based phase ordinal under
// this session's custody. It may write a plan and missing prepared attempts for
// one authorized phase, but never enters advisory or a provider, submits,
// settles, acknowledges memory, or advances to a different ordinal. The
// returned owned roster contains only pre-submission attempts (prepared or
// already proposed). This is trusted operator evidence, not a resident view.
// Use Status or Inspect when no operational writes are wanted.
func (session *OperatorSession) PreparePhase(ctx context.Context, ordinal int) (PhaseRecord, error) {
	if ctx == nil || ordinal < 1 {
		return PhaseRecord{}, fmt.Errorf("%w: prepare phase ordinal", ErrInvalid)
	}
	unlock, err := session.enter()
	if err != nil {
		return PhaseRecord{}, err
	}
	defer unlock()
	return session.state.host.preparePhase(ctx, ordinal)
}

// Advance drives newly completed phases through the existing supervisor. The
// world effect, the memory acknowledgement and the verification replay are all
// synchronous: this method starts no goroutine, and it never abandons a mutation
// it began. budget is an invocation count, not a capacity: negative refuses,
// zero completes only work already authorized, and a positive value caps the
// phases this invocation completes. Configured lifetime capacity is never
// stretched by this call.
func (session *OperatorSession) Advance(ctx context.Context, budget int, providers map[spec.SelfID]oracle.Oracle) (OperatorProgress, error) {
	if ctx == nil || budget < 0 {
		return OperatorProgress{}, fmt.Errorf("%w: advance budget", ErrInvalid)
	}
	unlock, err := session.enter()
	if err != nil {
		return OperatorProgress{}, err
	}
	defer unlock()
	state := session.state
	before, err := state.host.operatorCut()
	if err != nil {
		return OperatorProgress{Stop: StopRefused}, err
	}
	progress := OperatorProgress{Before: before, After: before, Stop: StopRefused}
	baseline := state.host.CompletedPhases()
	if err := ctx.Err(); err != nil {
		progress.Stop = StopCancelled
		return session.report(progress, baseline, err)
	}
	supplied := copyProviders(providers)
	boundary := OperatorStop("")
	for boundary == "" {
		if err := ctx.Err(); err != nil {
			progress.Stop = StopCancelled
			return session.report(progress, baseline, err)
		}
		reason, err := state.host.advanceBoundary(baseline, budget)
		if err != nil {
			return session.report(progress, baseline, err)
		}
		if reason != "" {
			boundary = reason
			break
		}
		// RunPhase owns every ordered rule: saved proposals are reused, an
		// uncertain provider entry holds, membership is exact, and the world and
		// its memory acknowledgements commit together. This call decides only
		// whether one more phase is authorized.
		if _, err := state.host.RunPhase(ctx, supplied, nil); err != nil {
			if cancelled, ok := err.(advisoryBoundaryCancellation); ok {
				progress.Stop = StopCancelled
				err = cancelled.cause
			}
			return session.report(progress, baseline, err)
		}
	}
	progress.Stop = boundary
	// A normal boundary is the one place a caller is promised fresh full replay.
	// The check on both sides is the honest reading of a synchronous replay:
	// cancellation during it is observed on return and is never reported as a
	// successful preemption.
	if err := ctx.Err(); err != nil {
		progress.Stop = StopCancelled
		return session.report(progress, baseline, err)
	}
	if err := state.host.Verify(state.binding.realm()); err != nil {
		// A failed replay is a refusal, not the budget or grant boundary this
		// call would otherwise have reported: the caller must never read a
		// success-shaped stop next to a real error.
		progress.Stop = StopRefused
		return session.report(progress, baseline, err)
	}
	if err := ctx.Err(); err != nil {
		progress.Stop = StopCancelled
		return session.report(progress, baseline, err)
	}
	progress.Replayed = true
	return session.report(progress, baseline, nil)
}

// report refreshes the caller-visible result from the live installation, so
// partial progress is what actually committed rather than what the call
// intended. The cut is read before Completed so a caller reading a failure
// still learns the phase count that the same failure left behind.
func (session *OperatorSession) report(progress OperatorProgress, baseline int, cause error) (OperatorProgress, error) {
	after, err := session.state.host.operatorCut()
	if cause == nil {
		cause = err
	}
	if cause != nil && progress.Stop == "" {
		progress.Stop = StopRefused
	}
	progress.After = after
	progress.Completed = session.state.host.CompletedPhases() - baseline
	return progress, cause
}

// EnableServices forwards one explicit typed service configuration to the
// existing supervisor operation. It invents nothing: no automatic enrollment,
// no inferred budget and no advisory implementation the caller did not supply.
// A repeated equal configuration rebinds the trusted advisory exactly as the
// supervisor already defines, and does not reset the service ledger.
func (session *OperatorSession) EnableServices(ctx context.Context, config ServiceConfig, advisory Advisory) (ServiceStatus, error) {
	unlock, err := session.enter()
	if err != nil {
		return ServiceStatus{}, err
	}
	defer unlock()
	if ctx == nil {
		return ServiceStatus{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return ServiceStatus{}, err
	}
	return session.state.host.EnableServices(config, advisory)
}

// GrantWork forwards one explicit typed grant request to the existing supervisor
// operation, unchanged. The request's own expected fields are never refreshed
// from Status before it is replayed: a repeated request is either the same
// committed request (idempotent) or a conflict, and a stale cut stays a refusal.
func (session *OperatorSession) GrantWork(ctx context.Context, request GrantRequest) (GrantReceipt, error) {
	unlock, err := session.enter()
	if err != nil {
		return GrantReceipt{}, err
	}
	defer unlock()
	if ctx == nil {
		return GrantReceipt{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return GrantReceipt{}, err
	}
	return session.state.host.GrantWork(request)
}

// Status reports the current cut and phase counts with the existing service and
// work views. It opens nothing and runs no callback.
func (session *OperatorSession) Status() (OperatorStatus, error) {
	unlock, err := session.enter()
	if err != nil {
		return OperatorStatus{}, err
	}
	defer unlock()
	state := session.state
	cut, err := state.host.operatorCut()
	if err != nil {
		return OperatorStatus{}, err
	}
	snapshot := state.host.Snapshot()
	status := OperatorStatus{Identity: state.binding.identity, Cut: cut, CompletedPhases: state.host.CompletedPhases()}
	if snapshot.Revision > 0 {
		status.ConfiguredRemaining = snapshot.Config.PhaseLimit - status.CompletedPhases
	}
	if services, err := state.host.ServiceStatus(); err == nil {
		status.Services = &services
	} else if !errors.Is(err, ErrNotFound) {
		return OperatorStatus{}, err
	}
	if work, err := state.host.operatorWorkStatus(); err != nil {
		return OperatorStatus{}, err
	} else if work != nil {
		status.Work = work
	}
	return status, nil
}

// Close relinquishes this session's custody once and records the single outcome
// every later call reports. A close refused because synchronous work still holds
// the effect lock records nothing, because nothing was attempted: the caller
// closes again after that work settles. A failed close keeps the same joined
// causes here and in the supervisor, and repeating it repeats no filesystem
// action.
func (session *OperatorSession) Close() error {
	if session == nil || session.state == nil {
		return ErrInvalid
	}
	state := session.state
	if !state.mutex.TryLock() {
		return ErrHeld
	}
	defer state.mutex.Unlock()
	if state.closed {
		return state.outcome
	}
	outcome := state.host.Close()
	if errors.Is(outcome, ErrHeld) {
		return outcome
	}
	state.closed = true
	state.outcome = outcome
	return outcome
}

// CompletedPhases counts the recorded phases whose world effect and memory
// acknowledgement both completed. It reads progress under the Host lock without
// copying a State. A pending or held phase does not count, and this read does not
// determine whether further work is permitted.
func (host *Host) CompletedPhases() int {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	count := 0
	for index := range host.state.Phases {
		phase := &host.state.Phases[index]
		if phase.Completion != nil && phase.Status == PhaseComplete {
			count++
		}
	}
	return count
}

// advanceBoundary reports the first boundary that forbids another phase, or an
// empty reason when one more RunPhase is authorized. It reads the same validated
// work authority GrantWork enforces, so an exhausted grant is never mistaken for
// spare configured capacity, and it never calls RunPhase to discover a boundary.
// When several boundaries hold at once the order below is the reported one,
// because it names the most specific reason: a held or drained grant is what
// actually authorizes work, configured capacity bounds the world regardless
// (and is the only boundary a never-granted installation has), and the
// invocation budget is this call's own ceiling.
func (host *Host) advanceBoundary(baseline, budget int) (OperatorStop, error) {
	state := host.Snapshot()
	if len(state.Phases) > 0 {
		last := state.Phases[len(state.Phases)-1]
		if last.Hold != nil {
			return StopRefused, fmt.Errorf("%w: %s", ErrHeld, last.Hold.Reason)
		}
	}
	work, err := host.operatorWorkStatus()
	if err != nil {
		return StopRefused, err
	}
	switch {
	case work != nil && work.CurrentGrantDone:
		return StopGrantExhausted, nil
	case !phaseInFlight(state) && len(state.Phases) >= state.Config.PhaseLimit:
		return StopConfiguredCapacity, nil
	case budget > 0 && host.CompletedPhases()-baseline >= budget:
		return StopInvocationBudget, nil
	}
	return "", nil
}

// phaseInFlight reports whether the last recorded phase can still finish under
// its own plan. A phase that is not fully complete and not held is resumed by
// the existing RunPhase instead of a new phase being planned, so configured
// capacity does not refuse it.
func phaseInFlight(state State) bool {
	if len(state.Phases) == 0 {
		return false
	}
	last := state.Phases[len(state.Phases)-1]
	return last.Hold == nil && (last.Completion == nil || last.Status != PhaseComplete)
}

// operatorCut composes the externally comparable cut of one live installation:
// the operational revision, the service revision (zero when absent) and the
// complete canonical history mark of the live journal.
func (host *Host) operatorCut() (OperatorCut, error) {
	cut := OperatorCut{}
	// Reading is deliberately not gated on the operational check: a caller
	// whose installation just failed needs to see the cut that failure left
	// behind, and the supervisor's own read surfaces behave the same way. A
	// closed installation is still refused, because then nothing is owned.
	host.mutex.Lock()
	if host.closed {
		host.mutex.Unlock()
		return OperatorCut{}, ErrNotOwner
	}
	cut.OperationalRevision = host.state.Revision
	cut.History = host.historyMarkLocked()
	host.mutex.Unlock()
	if services, err := host.ServiceStatus(); err == nil {
		cut.ServiceRevision = services.Revision
	} else if !errors.Is(err, ErrNotFound) {
		return OperatorCut{}, err
	}
	return cut, nil
}

// operatorWorkStatus reads the validated live work authority, or nil when this
// installation has never been granted work. It is the same view GrantWork and
// the recovery readers build, taken under the lifetime lock so the adapter's
// grant-boundary decision cannot race a grant this same session just made.
func (host *Host) operatorWorkStatus() (*WorkStatus, error) {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if host.closed {
		return nil, ErrNotOwner
	}
	if host.state.WorkAuthority == nil {
		return nil, nil
	}
	if host.disk == nil {
		return nil, ErrInvalid
	}
	return readWorkStatus(host.state, host.disk.file.Name())
}

// copyProviders owns the caller's provider map for the duration of one Advance.
// The provider objects themselves are not copied, replaced or closed: they stay
// the trusted, author-managed implementations the supervisor already expects,
// and a saved proposal still needs no provider at all.
func copyProviders(providers map[spec.SelfID]oracle.Oracle) map[spec.SelfID]oracle.Oracle {
	if len(providers) == 0 {
		return nil
	}
	supplied := make(map[spec.SelfID]oracle.Oracle, len(providers))
	for self, provider := range providers {
		supplied[self] = provider
	}
	return supplied
}
