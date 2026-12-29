package kernel

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// ManagedRunConfig names one native run and its private moment journal. Runtime
// bindings must satisfy the existing native replay contract, including pure
// laws. External effects cannot be decided by this journal.
type ManagedRunConfig struct {
	Realm       *genesis.SummonedRealm
	Run         spec.RunID
	Resident    spec.SelfID
	Bindings    RuntimeBindings
	JournalPath string
	MomentPath  string
}

type MomentCompleteness string

const (
	MomentUnknown    MomentCompleteness = "unknown"
	MomentIncomplete MomentCompleteness = "incomplete"
	MomentComplete   MomentCompleteness = "complete"
)

var (
	ErrManagedMomentOpen     = errors.New("kernel: a frozen moment remains open")
	ErrManagedMomentHeld     = errors.New("kernel: the moment cannot safely continue")
	ErrManagedMomentEmpty    = errors.New("kernel: the moment has no eligible native work")
	ErrManagedMomentCapacity = errors.New("kernel: moment frame exceeds the journal byte limit")
)

type MomentRefusal struct {
	IntentID spec.PrayerID `json:"intent_id"`
	Reason   string        `json:"reason"`
}

// FrozenMoment records the complete submitted set, the inputs refused before
// carving, and the driver obligations selected at the prior native cut.
type FrozenMoment struct {
	ID            spec.Hash            `json:"id"`
	Moment        spec.WorldMoment     `json:"moment"`
	Prior         chronos.PrefixAnchor `json:"prior"`
	Inputs        []spec.Prayer        `json:"inputs"`
	Drivers       []spec.Prayer        `json:"drivers"`
	DriverIDs     []string             `json:"driver_ids"`
	Refused       []MomentRefusal      `json:"refused"`
	InputsDigest  spec.Hash            `json:"inputs_digest"`
	DriversDigest spec.Hash            `json:"drivers_digest"`
}

type MomentOutcome struct {
	IntentID spec.PrayerID        `json:"intent_id"`
	Status   string               `json:"status"`
	Anchor   chronos.PrefixAnchor `json:"anchor"`
}

// ManagedMomentCut is a native settlement. A complete observation before an
// ACK is still open. An ACK makes only the named complete cut final.
type ManagedMomentCut struct {
	ID           spec.Hash            `json:"id"`
	Moment       spec.WorldMoment     `json:"moment"`
	Final        bool                 `json:"final"`
	Completeness MomentCompleteness   `json:"completeness"`
	Anchor       chronos.PrefixAnchor `json:"anchor"`
	Outcomes     []MomentOutcome      `json:"outcomes"`
}

type ManagedMomentState struct {
	Head         chronos.PrefixAnchor
	Open         *FrozenMoment
	Latest       *ManagedMomentCut
	Completeness MomentCompleteness
	Started      bool
	Sealed       bool
}

// ManagedRun owns the writable stone for its lifetime. It does not expose the
// raw Runtime: every native transition must pass the durable open frame.
type ManagedRun struct {
	mu           sync.Mutex
	runtime      *Runtime
	stone        *chronos.Ledger
	control      momentControl
	verification *chronos.Verification
	state        ManagedMomentState
	settled      map[spec.Hash]ManagedMomentCut
	planned      *nativeMomentPlan
	writeFailed  bool
}

type momentControl interface {
	io.Reader
	io.Writer
	Sync() error
	Close() error
}

type nativeMomentPlan struct {
	ordered   []RankedPrayer
	generated map[spec.PrayerID]*driverEmission
}

// CreateManagedRun initializes a new run. Existing files are never overwritten
// or implicitly brought under management.
func CreateManagedRun(config ManagedRunConfig) (*ManagedRun, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	control, err := os.OpenFile(config.MomentPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	stone, err := chronos.OpenAnchoredAionJournal(config.JournalPath, raiseReferee(config.Realm), true)
	if err != nil {
		return nil, errors.Join(err, control.Close())
	}
	run := &ManagedRun{stone: stone, control: control}
	run.runtime, err = NewRuntimeOnStone(config.Realm, config.Run, config.Resident, config.Bindings, stone)
	if err == nil {
		_, err = run.runtime.Begin()
	}
	if err == nil {
		run.state.Head, err = stone.PrefixAnchor(1)
	}
	if err == nil {
		err = run.writeFrame(momentFrame{
			Kind: frameFound, Run: config.Run, Aion: config.Realm.ContentHash(), Found: &run.state.Head,
		})
	}
	if err != nil {
		return nil, errors.Join(err, run.Close())
	}
	return run, nil
}

// OpenManagedRun retrieves an existing run without driving or settling it.
// An attempted moment may require explicit settlement or remain held.
func OpenManagedRun(config ManagedRunConfig) (*ManagedRun, error) {
	return restoreManagedRun(config, true)
}

// InspectManagedRun independently replays the native journal and checks the
// moment journal under native read ownership. It syncs existing control
// records before reporting finality. It appends no records and repairs no
// history. If the proof is ambiguous it reports unknown and returns why.
func InspectManagedRun(config ManagedRunConfig) (ManagedMomentState, error) {
	run, err := restoreManagedRun(config, false)
	if err != nil {
		return ManagedMomentState{Completeness: MomentUnknown}, err
	}
	return run.State(), nil
}

func (c ManagedRunConfig) validate() error {
	if c.Realm == nil || c.Run == "" || c.JournalPath == "" || c.MomentPath == "" {
		return errors.New("kernel: managed run requires realm, run, native journal and moment journal")
	}
	return nil
}

// NextMoment refuses to skip a durable open frame.
func (r *ManagedRun) NextMoment() (spec.WorldMoment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed {
		return 0, ErrManagedMomentHeld
	}
	if r.state.Open != nil {
		return 0, ErrManagedMomentOpen
	}
	if r.stateLocked().Sealed {
		return 0, ErrRunSealed
	}
	return r.runtime.NextMoment()
}

// Freeze durably records the exact input set and driver obligations before the
// native run can append a deed. An identical retry returns its original frame.
func (r *ManagedRun) Freeze(moment spec.WorldMoment, submitted []spec.Prayer) (FrozenMoment, error) {
	return r.FreezeChecked(moment, submitted, nil)
}

// PlanFreeze previews a new OPEN, or the reason it cannot be opened, without
// writing either journal or reserving the moment.
func (r *ManagedRun) PlanFreeze(moment spec.WorldMoment, submitted []spec.Prayer) (FrozenMoment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed {
		return FrozenMoment{}, ErrManagedMomentHeld
	}
	if r.state.Open != nil {
		return FrozenMoment{}, ErrManagedMomentOpen
	}
	inputs, digest, err := ownManagedInputs(submitted)
	if err != nil {
		return FrozenMoment{}, err
	}
	r.runtime.seal.Lock()
	defer r.runtime.seal.Unlock()
	frozen, _, err := r.planOpenLocked(moment, inputs, digest)
	return frozen, err
}

// FreezeChecked lets the caller check its own record budget after native
// preflight and before OPEN. The optional check owns its refusal list. It
// runs under the run lock and must not write or re-enter the managed run.
func (r *ManagedRun) FreezeChecked(moment spec.WorldMoment, submitted []spec.Prayer, check func([]MomentRefusal) error) (FrozenMoment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil || r.writeFailed {
		return FrozenMoment{}, ErrManagedMomentHeld
	}
	inputs, digest, err := ownManagedInputs(submitted)
	if err != nil {
		return FrozenMoment{}, err
	}
	if open := r.state.Open; open != nil {
		if open.Moment == moment && open.InputsDigest == digest {
			if check != nil {
				if err := check(append([]MomentRefusal(nil), open.Refused...)); err != nil {
					return FrozenMoment{}, err
				}
			}
			return cloneFrozenMoment(*open), nil
		}
		return FrozenMoment{}, ErrManagedMomentOpen
	}
	r.runtime.seal.Lock()
	defer r.runtime.seal.Unlock()
	frozen, plan, err := r.planOpenLocked(moment, inputs, digest)
	if err != nil {
		return frozen, err
	}
	if check != nil {
		if err := check(append([]MomentRefusal(nil), frozen.Refused...)); err != nil {
			return FrozenMoment{}, err
		}
	}
	if err := r.writeFrame(momentFrame{Kind: frameOpen, Open: &frozen}); err != nil {
		return FrozenMoment{}, err
	}
	r.state.Open = &frozen
	r.state.Completeness = MomentIncomplete
	r.planned = plan
	return cloneFrozenMoment(frozen), nil
}

func (r *ManagedRun) planOpenLocked(moment spec.WorldMoment, inputs []spec.Prayer, digest spec.Hash) (FrozenMoment, *nativeMomentPlan, error) {
	frozen := FrozenMoment{Moment: moment, Prior: r.state.Head, Inputs: inputs, InputsDigest: digest}
	plan, err := r.runtime.planManagedMoment(&frozen)
	if err != nil {
		// Recover needs the exact submitted inputs and refusals on an empty plan.
		return cloneFrozenMoment(frozen), nil, err
	}
	frozen.ID, err = managedOpenID(r.runtime.run, r.runtime.Scripture(), frozen)
	if err != nil {
		return FrozenMoment{}, nil, err
	}
	if err := requireManagedAckCapacity(frozen, plan.ordered); err != nil {
		return FrozenMoment{}, nil, err
	}
	if _, err := encodeMomentFrame(momentFrame{Kind: frameOpen, Open: &frozen}); err != nil {
		return FrozenMoment{}, nil, err
	}
	return frozen, plan, nil
}

func ownManagedInputs(submitted []spec.Prayer) ([]spec.Prayer, spec.Hash, error) {
	owned := make([]spec.Prayer, len(submitted))
	for i, prayer := range submitted {
		owned[i] = prayer.Clone()
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].IntentID < owned[j].IntentID })
	for i := range owned {
		if owned[i].IntentID == "" || i != 0 && owned[i-1].IntentID == owned[i].IntentID {
			return nil, "", errors.New("kernel: a frozen input requires a unique, nonempty intent ID")
		}
	}
	digest, err := spec.CanonicalDigest(owned)
	return owned, digest, err
}

func (r *Runtime) planManagedMoment(frozen *FrozenMoment) (*nativeMomentPlan, error) {
	if err := r.requireMomentLocked(frozen.Moment); err != nil {
		return nil, err
	}
	// A retry needs a denial already carved at the prior cut. No submitted
	// or declared driver intent for this moment can stand for that denial.
	batch := make(map[spec.PrayerID]bool, len(frozen.Inputs)+len(r.drivers))
	for _, prayer := range frozen.Inputs {
		batch[prayer.IntentID] = true
	}
	for _, driver := range r.drivers {
		id, err := deriveDriverPrayerID(r.run, driver.DriverID, frozen.Moment)
		if err != nil {
			return nil, err
		}
		batch[id] = true
	}
	valid := make([]spec.Prayer, 0, len(frozen.Inputs))
	frozen.Refused = make([]MomentRefusal, 0)
	for _, prayer := range frozen.Inputs {
		var err error
		switch {
		case prayer.RunID != r.run:
			err = errors.New("input belongs to another run")
		case prayer.Origin == spec.OriginWorldDriver:
			err = errors.New("only a declared trigger may emit a driver prayer")
		case prayer.Origin == spec.OriginBoundary:
			err = errors.New("boundary admission is unavailable in managed moments version 1")
		case prayer.RetriesOf != "" && batch[prayer.RetriesOf]:
			err = errors.New("managed moments version 1 refuses a retry of another intent in the same moment")
		default:
			// These three checks keep their original diagnostics, which are
			// hashed into OPEN. Only newly refused inputs need the full check's
			// diagnostic instead.
			err = r.executor.ValidatePrayerShape(prayer, frozen.Moment)
			if err == nil {
				_, err = r.prayerStanding(prayer)
			}
			if err == nil {
				err = r.checkRetryChain(prayer)
			}
			if err == nil {
				err = r.prevalidatePrayer(prayer)
			}
		}
		if err != nil {
			frozen.Refused = append(frozen.Refused, MomentRefusal{prayer.IntentID, boundedRefusalReason(err)})
			continue
		}
		valid = append(valid, prayer)
	}
	ranked, generated, err := r.prayersForMoment(frozen.Moment, valid)
	if err != nil {
		return nil, err
	}
	ordered, err := OrderPrayers(frozen.Moment, ranked)
	if err != nil {
		return nil, err
	}
	sort.Slice(frozen.Refused, func(i, j int) bool { return frozen.Refused[i].IntentID < frozen.Refused[j].IntentID })
	for _, prayer := range frozen.Inputs {
		if generated[prayer.IntentID] != nil {
			return nil, fmt.Errorf("input %q collides with a deterministic driver intent", prayer.IntentID)
		}
	}
	if len(ordered) == 0 {
		err := r.stageTerminal(frozen.Moment)
		terminal := r.pending != nil
		r.pending = nil
		if err != nil {
			return nil, err
		}
		if !terminal {
			return nil, ErrManagedMomentEmpty
		}
	}
	frozen.Drivers = make([]spec.Prayer, 0, len(generated))
	frozen.DriverIDs = make([]string, 0, len(generated))
	for _, rank := range ordered {
		if emission := generated[rank.Prayer.IntentID]; emission != nil {
			frozen.Drivers = append(frozen.Drivers, rank.Prayer)
			frozen.DriverIDs = append(frozen.DriverIDs, string(emission.Driver.DriverID))
		}
	}
	frozen.DriversDigest, err = spec.CanonicalDigest(frozen.Drivers)
	return &nativeMomentPlan{ordered: ordered, generated: generated}, err
}

const maxRefusalReasonBytes = 256

// boundedRefusalReason limits caller-controlled diagnostics while retaining the
// exact bytes of ordinary short refusal reasons.
func boundedRefusalReason(err error) string {
	reason := strings.ToValidUTF8(err.Error(), "\uFFFD")
	if len(reason) <= maxRefusalReasonBytes {
		return reason
	}
	end := maxRefusalReasonBytes
	for !utf8.RuneStart(reason[end]) {
		end--
	}
	return reason[:end]
}

func (r *ManagedRun) writeFrame(frame momentFrame) error {
	if r.control == nil || r.writeFailed {
		return ErrManagedMomentHeld
	}
	line, err := encodeMomentFrame(frame)
	if err != nil {
		return err
	}
	n, err := r.control.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = r.control.Sync()
	}
	if err != nil {
		r.writeFailed = true
		r.state.Completeness = MomentUnknown
		return fmt.Errorf("%w: moment %s durability: %w", ErrManagedMomentHeld, frame.Kind, err)
	}
	return nil
}

func (r *ManagedRun) State() ManagedMomentState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stateLocked()
}

func (r *ManagedRun) stateLocked() ManagedMomentState {
	state := r.state
	state.Sealed = r.runtime.kernel.runSealed() ||
		(state.Latest != nil && state.Latest.Moment == r.runtime.declaration.Time.Clock.End)
	if state.Open != nil {
		copy := cloneFrozenMoment(*state.Open)
		state.Open = &copy
	}
	if state.Latest != nil {
		copy := cloneManagedCut(*state.Latest)
		state.Latest = &copy
	}
	return state
}

// VerifyAnchor checks all three fields against the verified physical journal
// held by this managed run. An EventID is not sufficient evidence of a cut.
func (r *ManagedRun) VerifyAnchor(anchor chronos.PrefixAnchor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil {
		return ErrManagedMomentHeld
	}
	actual, err := r.stone.PrefixAnchor(anchor.Position)
	if err != nil {
		return err
	}
	if actual != anchor {
		return errors.New("kernel: anchor binds different native journal evidence")
	}
	return nil
}

// VerifiedMomentCut returns the complete, durable ACK retained for id. The
// result is bound to this run's verified native journal and owns its outcomes.
func (r *ManagedRun) VerifiedMomentCut(id spec.Hash) (ManagedMomentCut, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cut, ok := r.settled[id]
	if r.control == nil || !ok {
		return ManagedMomentCut{}, ErrManagedMomentHeld
	}
	anchor, err := r.stone.PrefixAnchor(cut.Anchor.Position)
	if err != nil || anchor != cut.Anchor {
		return ManagedMomentCut{}, errors.Join(ErrManagedMomentHeld, err)
	}
	return cloneManagedCut(cut), nil
}

func cloneFrozenMoment(f FrozenMoment) FrozenMoment {
	clone := func(prayers []spec.Prayer) []spec.Prayer {
		copied := make([]spec.Prayer, len(prayers))
		for i, p := range prayers {
			copied[i] = p.Clone()
		}
		return copied
	}
	f.Inputs, f.Drivers = clone(f.Inputs), clone(f.Drivers)
	f.Refused = append([]MomentRefusal{}, f.Refused...)
	f.DriverIDs = append([]string{}, f.DriverIDs...)
	return f
}

func cloneManagedCut(c ManagedMomentCut) ManagedMomentCut {
	c.Outcomes = append([]MomentOutcome{}, c.Outcomes...)
	return c
}

func (r *ManagedRun) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.control == nil {
		return nil
	}
	err := r.control.Close()
	r.control = nil
	return errors.Join(err, r.stone.Release())
}
