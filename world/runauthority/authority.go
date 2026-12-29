// Package runauthority owns native run admission, the writer epoch, and the
// publication decision for a set of locally installed ORIGIN worlds.
package runauthority

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

type Permission string

const (
	PermitOpen    Permission = "open-run"
	PermitInspect Permission = "inspect-run"
	PermitAdmit   Permission = "admit"
	PermitWrite   Permission = "acquire-writer"

	worldName  = "world.jsonl"
	momentName = "moments.v1.jsonl"
)

var ErrClosed = errors.New("run authority: closed")
var ErrRunNotFound = errors.New("run authority: run not found")

// ErrBirthGenerationRefused is the cause of a conflict before a new native
// birth when the optional birth-generation policy denies the installed pin.
var ErrBirthGenerationRefused = errors.New("run authority: generation not approved for birth")

// InstallPins identify the actual installation behind a run's birth request.
type InstallPins struct {
	Workspace  bridge.Digest
	Pack       bridge.Digest
	CorpusRoot bridge.Digest
	Policy     bridge.Digest
	Generation bridge.Digest
}

// PinsOf extracts the expected pins. A resolver must independently establish
// the installed identity before returning it.
func PinsOf(request bridge.OpenRunRequest) InstallPins {
	return InstallPins{
		Workspace: request.Workspace, Pack: request.Pack, CorpusRoot: request.CorpusRoot,
		Policy: request.Policy, Generation: request.Generation,
	}
}

// NativeInstallation is the installed realm and native law/standing bindings
// chosen by the host for a pinned workspace, pack, corpus, policy, generation.
type NativeInstallation struct {
	Realm    *genesis.SummonedRealm
	Resident spec.SelfID
	Bindings kernel.RuntimeBindings
	// Pins attest to the configured and verified installation, not merely the
	// caller's requested values. Zero retains the legacy unattested mode.
	Pins InstallPins
}

// GenerationGate checks whether a birth-pinned generation may still select a
// new cutoff. It cannot change that generation or veto durable recovery.
type GenerationGate interface {
	CheckGeneration(context.Context, bridge.RunRef, uint64, bridge.Digest) error
}

// BirthGenerationGate checks a resolved generation before its first durable
// native birth. It is not consulted for existing births or past evidence.
type BirthGenerationGate interface {
	CheckBirthGeneration(context.Context, bridge.RunRef, bridge.Digest) error
}

// NativeIntent contains a proposal with its world semantics selected by the
// trusted installed adapter. The authority supplies ID, target, run and verb.
// RequiredEffects is an explicit declaration of outside results this input
// depends on. Drive invokes native laws only after all such results are proven.
type NativeIntent struct {
	Prayer          spec.Prayer
	RequiredEffects []EffectRequirement
}

// EffectRequirement pins the durable receiver selected at admission. The
// effect digest incorporates the request, but does not name its receiver.
type EffectRequirement struct {
	ID         bridge.Digest `json:"effect_id"`
	ReceiverID bridge.Digest `json:"receiver_id"`
}

// EffectEvidence comes from a read-only observer of the receiver's durable
// outcome. A positive result must identify the same effect and its valid
// commit receipt. A missing, void, conflicted, or unknown result holds drive.
type EffectEvidence struct {
	Effect     bridge.Effect
	ReceiverID bridge.Digest
	Committed  bool
}

type Config struct {
	// Root is an existing private directory owned by the trusted local host.
	Root string
	// Authorize checks the opaque credential and returns the stable principal.
	// Open receives the requested world before a run ID exists.
	Authorize func(context.Context, bridge.Auth, Permission, bridge.RunRef) (string, error)
	// Resolve only opens an installed, pinned configuration. Callers must
	// validate all five declared digests against the actual installation.
	Resolve func(context.Context, bridge.RunRef, bridge.OpenRunRequest) (NativeInstallation, error)
	// Resolve, PlanPrayer and ObserveEffect may run while the same run's
	// mutation/custody guard is held. Keep them bounded, respect context
	// cancellation and never re-enter this Authority or acquire locks held
	// by an adapter waiting for it.
	//
	// PlanPrayer maps an authenticated command to local data. It does not
	// invoke outside tools or execute world laws.
	PlanPrayer func(context.Context, string, bridge.Admission) (NativeIntent, error)
	// ObserveEffect is optional and must never dispatch or retry effects.
	ObserveEffect func(context.Context, bridge.RunRef, EffectRequirement) (EffectEvidence, error)
	// Generations optionally checks only fresh freezes under the same custody
	// guard and callback constraints as PlanPrayer.
	Generations GenerationGate
	// BirthGenerations optionally requires attested installation pins and
	// checks the installed generation before appending a new native birth.
	// It follows Resolve's callback constraints. This is a stage-at-check
	// decision, not a registry transaction.
	BirthGenerations BirthGenerationGate
	// Budget applies only to new births. An existing run continues under
	// its birth policy, even if the host config changes after restart.
	Budget *AdmissionBudget
}

type Authority struct {
	config      Config
	controlSync func(*os.File) error

	mu        sync.Mutex
	runs      map[bridge.RunRef]*run
	closed    bool
	done      chan struct{}
	closedErr error
}

type run struct {
	mu          sync.Mutex
	ref         bridge.RunRef
	dir         string
	closed      bool
	control     *ownedControl
	native      *kernel.ManagedRun
	clock       spec.WorldClock
	driverCount int
	manifest    bridge.OpenRunRequest
	writer      bridge.Writer
	writerEpoch uint64
}

var _ bridge.RunAuthority = (*Authority)(nil)

// New opens the authority at an existing private root. It does not create a run
// or open a writer. Each process acquires native custody before a mutation.
func New(config Config) (*Authority, error) {
	if config.Root == "" || config.Authorize == nil || config.Resolve == nil || config.PlanPrayer == nil {
		return nil, errors.New("run authority requires a private root, verifier, resolver, and prayer planner")
	}
	if config.Budget != nil {
		budget := *config.Budget
		if err := budget.validate(); err != nil {
			return nil, err
		}
		config.Budget = &budget
	}
	root, err := filepath.Abs(config.Root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("run authority root is not a directory")
	}
	config.Root = root
	return &Authority{config: config, controlSync: (*os.File).Sync, runs: make(map[bridge.RunRef]*run), done: make(chan struct{})}, nil
}

// Close waits for operations on owned runs, releases their physical writers,
// and revokes every capability minted by this instance.
func (authority *Authority) Close() error {
	authority.mu.Lock()
	if authority.closed {
		authority.mu.Unlock()
		<-authority.done
		return authority.closedErr
	}
	authority.closed = true
	authority.mu.Unlock()
	var failures []error
	for _, entry := range authority.runs {
		entry.mu.Lock()
		entry.closed = true
		if entry.native != nil {
			failures = append(failures, entry.native.Close())
		}
		if entry.control != nil {
			failures = append(failures, entry.control.close())
		}
		entry.mu.Unlock()
	}
	authority.closedErr = errors.Join(failures...)
	close(authority.done)
	return authority.closedErr
}

func (authority *Authority) principal(ctx context.Context, auth bridge.Auth, permission Permission, ref bridge.RunRef) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if auth == "" {
		return "", bridge.ErrForbidden
	}
	principal, err := authority.config.Authorize(ctx, auth, permission, ref)
	if err != nil {
		return "", &bridge.Refusal{Code: bridge.CodeForbiddenSeatScope, Cause: err}
	}
	if principal == "" {
		return "", bridge.ErrForbidden
	}
	return principal, ctx.Err()
}

func identity(domain, prefix string, fields ...string) string {
	// Array framing distinguishes field boundaries and preserves Unicode
	// bytes. All participating inputs cross their own wire validation.
	raw, _ := json.Marshal(fields)
	digest := bridge.DomainDigest(domain, raw)
	return prefix + strings.TrimPrefix(string(digest), "sha256:")
}

func openRunRef(worldID, principal, key string) bridge.RunRef {
	return bridge.RunRef{WorldID: worldID, RunID: identity("origin.run.create/1\n", "run-", worldID, principal, key)}
}

func (authority *Authority) runDirectory(ref bridge.RunRef) string {
	return filepath.Join(authority.config.Root, identity("origin.run.directory/1\n", "run-", ref.WorldID, ref.RunID))
}

func (authority *Authority) writableEntry(ref bridge.RunRef) (*run, error) {
	authority.mu.Lock()
	defer authority.mu.Unlock()
	if authority.closed {
		return nil, ErrClosed
	}
	entry := authority.runs[ref]
	if entry == nil {
		entry = &run{ref: ref, dir: authority.runDirectory(ref)}
		authority.runs[ref] = entry
	}
	return entry, nil
}

func (authority *Authority) existingEntry(ref bridge.RunRef) (*run, error) {
	authority.mu.Lock()
	defer authority.mu.Unlock()
	if authority.closed {
		return nil, ErrClosed
	}
	return authority.runs[ref], nil
}

func (authority *Authority) resolveInstallation(
	ctx context.Context, ref bridge.RunRef, request bridge.OpenRunRequest, birth *runBirth,
) (NativeInstallation, error) {
	installed, err := authority.config.Resolve(ctx, ref, request)
	if err != nil {
		return NativeInstallation{}, err
	}
	if installed.Realm == nil || installed.Resident == "" {
		return NativeInstallation{}, errors.New("run authority: missing installed realm or resident")
	}
	if birth != nil && (birth.Realm != string(installed.Realm.ContentHash()) || birth.Resident != string(installed.Resident)) {
		return NativeInstallation{}, fmt.Errorf("%w: installed native identity changed", bridge.ErrConflict)
	}
	if (installed.Pins != (InstallPins{}) || (birth != nil && birth.PinsAttested)) && installed.Pins != PinsOf(request) {
		return NativeInstallation{}, fmt.Errorf("%w: installed pins do not match the run birth request", bridge.ErrConflict)
	}
	return installed, ctx.Err()
}

func (entry *run) nativeConfiguration(installed NativeInstallation) kernel.ManagedRunConfig {
	return kernel.ManagedRunConfig{
		Realm: installed.Realm, Resident: installed.Resident, Bindings: installed.Bindings,
		Run: spec.RunID(entry.ref.RunID), JournalPath: filepath.Join(entry.dir, worldName),
		MomentPath: filepath.Join(entry.dir, momentName),
	}
}

func birthRequest(ref bridge.RunRef, birth *runBirth) (bridge.OpenRunRequest, error) {
	if birth == nil {
		return bridge.OpenRunRequest{}, ErrRunNotFound
	}
	value, err := bridge.UnmarshalRequest(birth.Request)
	if err != nil {
		return bridge.OpenRunRequest{}, errors.Join(errControlAmbiguous, err)
	}
	request, ok := value.(bridge.OpenRunRequest)
	if !ok || openRunRef(request.WorldID, birth.Principal, request.Key) != ref ||
		birth.Realm == "" || birth.Resident == "" {
		return bridge.OpenRunRequest{}, fmt.Errorf("%w: control birth belongs to another run", errControlAmbiguous)
	}
	return request, nil
}

func (authority *Authority) openEntry(ctx context.Context, entry *run, initial *runBirth, expectedEpoch *uint64) (retErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if entry.closed {
		return ErrClosed
	}
	if entry.control != nil {
		if expectedEpoch != nil && *expectedEpoch != entry.control.state.epoch {
			return &bridge.Refusal{Code: bridge.CodeWriterEpochConflict, Cause: errStaleEpoch}
		}
		if initial != nil && (!bytes.Equal(initial.Request, entry.control.state.birth.Request) ||
			initial.Principal != entry.control.state.birth.Principal) {
			return &bridge.Refusal{Code: bridge.CodeIdempotencyKeyConflict}
		}
		return entry.control.fault
	}
	if initial != nil {
		if err := os.Mkdir(entry.dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	control, err := openControl(entry.dir, initial != nil, authority.controlSync)
	if err != nil {
		if isOwned(err) {
			return errors.Join(bridge.ErrConflict, err)
		}
		if initial == nil && errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrRunNotFound, err)
		}
		return err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, control.close())
		}
	}()
	if expectedEpoch != nil && *expectedEpoch != control.state.epoch {
		// A rejected cold acquisition must not retain physical custody.
		return &bridge.Refusal{Code: bridge.CodeWriterEpochConflict, Cause: errStaleEpoch}
	}

	birth := control.state.birth
	if birth != nil && initial != nil && (!bytes.Equal(initial.Request, birth.Request) || initial.Principal != birth.Principal) {
		return &bridge.Refusal{Code: bridge.CodeIdempotencyKeyConflict}
	}
	if birth == nil {
		birth = initial
	}
	if birth == nil {
		return ErrRunNotFound
	}
	// Before the first control record, resolve the installed native identity.
	// A later mount must prove the same bindings and never silently migrate.
	req, err := bridge.UnmarshalRequest(birth.Request)
	if err != nil {
		return err
	}
	request, ok := req.(bridge.OpenRunRequest)
	if !ok {
		return errControlAmbiguous
	}
	var pin *runBirth
	if control.state.birth != nil {
		if _, err := birthRequest(entry.ref, birth); err != nil {
			return err
		}
		pin = birth
	}
	installed, err := authority.resolveInstallation(ctx, entry.ref, request, pin)
	if err != nil {
		return err
	}
	if control.state.birth == nil {
		birth.Realm = string(installed.Realm.ContentHash())
		birth.Resident = string(installed.Resident)
		birth.PinsAttested = installed.Pins != (InstallPins{})
		birth.Budget = authority.config.Budget
		if gate := authority.config.BirthGenerations; gate != nil {
			if !birth.PinsAttested {
				return &bridge.Refusal{Code: bridge.CodeConflict, Cause: fmt.Errorf("%w: installed generation lacks attested pins", ErrBirthGenerationRefused)}
			}
			err := gate.CheckBirthGeneration(ctx, entry.ref, installed.Pins.Generation)
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if err != nil {
				return &bridge.Refusal{Code: bridge.CodeConflict, Cause: errors.Join(ErrBirthGenerationRefused, err)}
			}
		}
		if err := control.append(controlRecord{Kind: "create", Birth: birth}); err != nil {
			return err
		}
	}

	native, err := openNative(entry.nativeConfiguration(installed), initial != nil)
	if err != nil {
		return err
	}
	entry.control = control
	entry.native = native
	realm := installed.Realm.Realm()
	entry.clock = realm.Time.Clock
	entry.driverCount = len(realm.Dynamics.Drivers)
	entry.manifest = request
	return nil
}

func openNative(config kernel.ManagedRunConfig, initialize bool) (*kernel.ManagedRun, error) {
	if initialize {
		_, worldErr := os.Lstat(config.JournalPath)
		_, momentErr := os.Lstat(config.MomentPath)
		worldMissing, momentMissing := errors.Is(worldErr, os.ErrNotExist), errors.Is(momentErr, os.ErrNotExist)
		if worldMissing && momentMissing {
			return kernel.CreateManagedRun(config)
		}
		if worldErr != nil || momentErr != nil {
			return nil, errors.Join(bridge.ErrUnknownOutcome, worldErr, momentErr)
		}
	}
	return kernel.OpenManagedRun(config)
}

// OpenRun issues a full native RunID. A v0 adapter restricted to 64 characters
// needs a stable, persistent, injective alias-to-RunRef mapping. Keep existing
// byte-exact legacy runs on their original backend. Native IDs and journal
// evidence remain unchanged during translation.
func (authority *Authority) OpenRun(ctx context.Context, auth bridge.Auth, request bridge.OpenRunRequest) (bridge.RunState, error) {
	ref, birth, err := authority.prepareOpenRun(ctx, auth, request)
	if err != nil {
		return bridge.RunState{}, err
	}
	entry, err := authority.writableEntry(ref)
	if err != nil {
		return bridge.RunState{}, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if err := authority.openEntry(ctx, entry, birth, nil); err != nil {
		return bridge.RunState{}, err
	}
	return runState(ref, entry.clock, entry.control.state, entry.native.State()), nil
}

// ReplayOpenRun returns the current state for an exact, already issued native
// run. It never creates or repairs storage when custody cannot be verified.
func (authority *Authority) ReplayOpenRun(ctx context.Context, auth bridge.Auth, expectedNative bridge.RunRef, request bridge.OpenRunRequest) (bridge.RunState, error) {
	ref, expected, err := authority.prepareOpenRun(ctx, auth, request)
	if err != nil {
		return bridge.RunState{}, err
	}
	if ref != expectedNative {
		return bridge.RunState{}, &bridge.Refusal{Code: bridge.CodeIdempotencyKeyConflict}
	}
	state, err := authority.readState(ctx, ref, func(birth *runBirth) error {
		if birth == nil {
			return ErrRunNotFound
		}
		if birth.Principal != expected.Principal || !bytes.Equal(birth.Request, expected.Request) {
			return &bridge.Refusal{Code: bridge.CodeIdempotencyKeyConflict}
		}
		return nil
	})
	if errors.Is(err, ErrRunNotFound) || errors.Is(err, kernel.ErrManagedMomentHeld) {
		return bridge.RunState{}, heldUnknown(err)
	}
	if err != nil {
		return bridge.RunState{}, err
	}
	if state.Status == "authority-held" {
		return bridge.RunState{}, heldUnknown(errors.New("native cutoff and authority control disagree"))
	}
	return state, nil
}

func (authority *Authority) prepareOpenRun(ctx context.Context, auth bridge.Auth, request bridge.OpenRunRequest) (bridge.RunRef, *runBirth, error) {
	raw, err := bridge.MarshalRequest(request)
	if err != nil {
		return bridge.RunRef{}, nil, err
	}
	principal, err := authority.principal(ctx, auth, PermitOpen, bridge.RunRef{WorldID: request.WorldID})
	if err != nil {
		return bridge.RunRef{}, nil, err
	}
	return openRunRef(request.WorldID, principal, request.Key), &runBirth{Principal: principal, Request: raw}, nil
}

func (authority *Authority) AcquireWriter(ctx context.Context, auth bridge.Auth, ref bridge.RunRef, prior bridge.Counter) (bridge.Writer, error) {
	if _, err := bridge.MarshalRequest(bridge.AcquireWriterRequest{Run: ref, ExpectedEpoch: prior}); err != nil {
		return "", err
	}
	if _, err := authority.principal(ctx, auth, PermitWrite, ref); err != nil {
		return "", err
	}
	expected, _ := prior.Uint64()
	entry, err := authority.writableEntry(ref)
	if err != nil {
		return "", err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if err := authority.openEntry(ctx, entry, nil, &expected); err != nil {
		return "", err
	}
	var ticket [32]byte
	if _, err := rand.Read(ticket[:]); err != nil {
		return "", err
	}
	epoch, err := entry.control.advanceEpoch(expected)
	if err != nil {
		if errors.Is(err, errStaleEpoch) {
			return "", &bridge.Refusal{Code: bridge.CodeWriterEpochConflict, Cause: err}
		}
		return "", err
	}
	entry.writer = bridge.Writer(hex.EncodeToString(ticket[:]))
	entry.writerEpoch = epoch
	return entry.writer, nil
}

// lockedWriter authorizes before exposing any mutating native interface. Its
// release is deferred until after the mutation and all durability handling.
func (authority *Authority) lockedWriter(ctx context.Context, ref bridge.RunRef, token bridge.Writer) (*run, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entry, err := authority.existingEntry(ref)
	if err != nil {
		return nil, err
	}
	if token == "" || entry == nil {
		return nil, &bridge.Refusal{Code: bridge.CodeStaleWriter}
	}
	entry.mu.Lock()
	if entry.closed || entry.control == nil || entry.writer != token || entry.writerEpoch != entry.control.state.epoch {
		entry.mu.Unlock()
		return nil, &bridge.Refusal{Code: bridge.CodeStaleWriter}
	}
	if err := errors.Join(ctx.Err(), entry.control.fault); err != nil {
		entry.mu.Unlock()
		return nil, err
	}
	return entry, nil
}

func (authority *Authority) State(ctx context.Context, auth bridge.Auth, ref bridge.RunRef) (bridge.RunState, error) {
	if _, err := bridge.MarshalRequest(bridge.StateRequest{Run: ref}); err != nil {
		return bridge.RunState{}, err
	}
	if _, err := authority.principal(ctx, auth, PermitInspect, ref); err != nil {
		return bridge.RunState{}, err
	}
	return authority.readState(ctx, ref, nil)
}

// readState checks the birth and native evidence in the same custody window.
// The optional verifier is for callers that already hold an open receipt.
func (authority *Authority) readState(ctx context.Context, ref bridge.RunRef, verifyBirth func(*runBirth) error) (result bridge.RunState, err error) {
	if entry, err := authority.existingEntry(ref); err != nil {
		return result, err
	} else if entry != nil {
		entry.mu.Lock()
		defer entry.mu.Unlock()
		if entry.closed {
			return result, ErrClosed
		}
		if entry.control != nil {
			if entry.control.fault != nil {
				return result, entry.control.fault
			}
			if verifyBirth != nil {
				if err := verifyBirth(entry.control.state.birth); err != nil {
					return result, err
				}
			}
			return runState(ref, entry.clock, entry.control.state, entry.native.State()), nil
		}
	}
	entry := &run{ref: ref, dir: authority.runDirectory(ref)}
	err = inspectControl(entry.dir, authority.controlSync, func(control controlState) error {
		request, err := birthRequest(ref, control.birth)
		if err != nil {
			return err
		}
		if verifyBirth != nil {
			if err := verifyBirth(control.birth); err != nil {
				return err
			}
		}
		installed, err := authority.resolveInstallation(ctx, ref, request, control.birth)
		if err == nil {
			var state kernel.ManagedMomentState
			state, err = kernel.InspectManagedRun(entry.nativeConfiguration(installed))
			if err == nil {
				result = runState(ref, installed.Realm.Realm().Time.Clock, control, state)
			}
		}
		// The validated birth already establishes this run. Missing retained
		// evidence is an unresolved read, not an absent run.
		if errors.Is(err, os.ErrNotExist) {
			return heldUnknown(err)
		}
		return err
	})
	if isOwned(err) {
		err = errors.Join(bridge.ErrConflict, err)
	}
	if errors.Is(err, os.ErrNotExist) {
		err = errors.Join(ErrRunNotFound, err)
	}
	return result, err
}
