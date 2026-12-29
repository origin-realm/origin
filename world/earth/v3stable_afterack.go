// Intended target: world/earth/v3stable_afterack.go, package earth.
// Author skeleton only: no native open, ComputeFull call, file publication or
// compatibility fallback occurs in this adapter.
package earth

import (
	"errors"
	"fmt"
	"maps"
	"reflect"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
	nextgate "github.com/origin-realm/origin/world/earth/stability/next"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

var errV3StableUnknownContract = errors.New("C-stable: complete future inventory/accessor contract unavailable; not installed")

// This is an accessor for REAL cloudfallout.State, never a held-C/legacy
// conversion. Carries stay numerical; FinalTemperature is from ComputeFull's
// final trace, not Trace.Core.FinalTemperature or any of the seven film fields.
type v3StableKnownAtmosphere struct {
	AirH                               []model.Energy
	VaporKg, CloudLiquidKg, CloudIceKg []int64
	Carry                              []cloud.FalloutCarryV3
	FinalTemperature                   []model.Temperatures // empty only for an actual D0 accessor.
}

func v3StableAtmosphere(state cloudfallout.State, final []model.Temperatures, requireFinal bool) (v3StableKnownAtmosphere, error) {
	n := len(state.Core.Dry)
	if n == 0 || len(state.Clouds) != n || len(state.Carry) != n || requireFinal && len(final) != n || !requireFinal && len(final) != 0 {
		return v3StableKnownAtmosphere{}, fmt.Errorf("C-stable: true core/cloud/carry/final-temperature shape missing")
	}
	a := v3StableKnownAtmosphere{AirH: make([]model.Energy, n), VaporKg: make([]int64, n), CloudLiquidKg: make([]int64, n), CloudIceKg: make([]int64, n), Carry: make([]cloud.FalloutCarryV3, n), FinalTemperature: append([]model.Temperatures(nil), final...)}
	for i, dry := range state.Core.Dry {
		stock, carry := state.Clouds[i], state.Carry[i]
		if dry.VaporKg < 0 || stock.LiquidKg < 0 || stock.IceKg < 0 || stock.LiquidKg == 0 && carry.Liquid != (cloud.DyadicFractionV3{}) || stock.IceKg == 0 && carry.Ice != (cloud.DyadicFractionV3{}) {
			return v3StableKnownAtmosphere{}, fmt.Errorf("C-stable: negative cloud/vapor or carry without its actual phase at %d", i)
		}
		if err := cloudfallout.ValidateCarry(carry); err != nil {
			return v3StableKnownAtmosphere{}, err
		}
		a.AirH[i], a.VaporKg[i], a.CloudLiquidKg[i], a.CloudIceKg[i], a.Carry[i] = dry.Heat.Air, dry.VaporKg, stock.LiquidKg, stock.IceKg, carry
	}
	return a, nil
}

type v3StableCandidate struct {
	Before                            cloudfallout.State
	Result                            cloudfallout.DayResult // returned only by this actor's one ComputeFull.
	BeforeAtmosphere, FinalAtmosphere v3StableKnownAtmosphere
	Receipt                           model.DayReceipt
}

// The companion D4/Simple mapper supplies actual current inventory selectors;
// it does not fabricate GlobalRunoff. Compose must still bind real codec/hash,
// source supports and independent full-source/audit binders. Nil is a hard
// installation refusal, not an old-wet / four-word or legacy-terrain fallback.
type v3StableInventoryAccessors struct {
	Ready       func(nextgate.Plan, cloudfallout.State) error
	StateSHA256 func(cloudfallout.State) (string, error)
	Birth       func(cloudfallout.State, v3StableKnownAtmosphere) (nextgate.View, error)
	Candidate   func(v3StableCandidate) (nextgate.Day, error)
	Bindings    nextgate.Bindings
}

type v3StablePendingSink interface {
	Stage(nextgate.Day) error
	Commit(model.DayReceipt, chronos.PrefixAnchor) error
}

type v3StableAfterACK struct {
	access   v3StableInventoryAccessors
	observer *nextgate.Observer
	sink     v3StablePendingSink
	previous model.DayReceipt
	pending  *model.DayReceipt
	stageErr error
}

// Called from the existing verified PaceHooks.Opened path for a NEW D0. A
// resumed prefix needs a separately validated diagnostic image/replay contract;
// this skeleton cannot silently start an empty 21-year window at its tail.
func newV3StableAfterACK(history native.History, plan nextgate.Plan, initial cloudfallout.State, access v3StableInventoryAccessors) (*v3StableAfterACK, error) {
	if access.Ready == nil || access.StateSHA256 == nil || access.Birth == nil || access.Candidate == nil || access.Bindings.CheckPlan == nil || access.Bindings.CheckInitial == nil {
		return nil, errV3StableUnknownContract
	}
	if len(history.Days) != 0 || len(history.Cuts) != 1 || initial.Core.Day != 0 {
		return nil, fmt.Errorf("C-stable: existing prefix requires a validated rolling-window restore contract; not installed")
	}
	plan.AionID, plan.RunID, plan.WorldHash = string(history.AionID), string(history.RunID), string(history.WorldHash)
	plan.Initial, plan.InitialAnchor = history.Initial, history.Cuts[0]
	if err := access.Ready(plan, initial); err != nil {
		return nil, fmt.Errorf("%w: %v", errV3StableUnknownContract, err)
	}
	sha, err := access.StateSHA256(initial)
	if err != nil || sha != history.Initial.StateSHA256 {
		return nil, fmt.Errorf("C-stable: actual full D0 codec differs from native birth: %v", err)
	}
	atmosphere, err := v3StableAtmosphere(initial, nil, false)
	if err != nil {
		return nil, err
	}
	view, err := access.Birth(initial, atmosphere)
	if err != nil {
		return nil, err
	}
	o, err := nextgate.New(plan, view, access.Bindings)
	if err != nil {
		return nil, err
	}
	if gaps := o.InstallationGaps(); len(gaps) > 0 {
		return nil, fmt.Errorf("%w: %v", errV3StableUnknownContract, gaps)
	}
	return &v3StableAfterACK{access: access, observer: o, sink: &nextgate.PendingACK{Observer: o}, previous: history.Initial}, nil
}

func v3StableSameBudget(a, b model.Budget) bool {
	return a.Water == b.Water && a.Heat == b.Heat && a.Flora == b.Flora && len(a.Process) > 0 && len(a.Process) == len(b.Process) && maps.Equal(a.Process, b.Process)
}
func v3StableSameReceipt(a, b model.DayReceipt) bool {
	return a.Day == b.Day && a.StateSHA256 == b.StateSHA256 && v3StableSameBudget(a.Budget, b.Budget)
}
func v3StableCopyReceipt(r model.DayReceipt) model.DayReceipt {
	r.Budget.Process = maps.Clone(r.Budget.Process)
	return r
}

// Computed is called beside the current film/limit PRIVATE capture, after the
// actual ComputeFull returned and its state SHA/receipt were constructed. It
// does NOT advance any diagnostic counter or issue an ACK. Do not replace the
// existing s.observe or start another Pace; multiplex this in that one path.
func (b *v3StableAfterACK) Computed(before cloudfallout.State, result cloudfallout.DayResult, receipt model.DayReceipt) error {
	if b.sink == nil || b.pending != nil || b.stageErr != nil {
		return fmt.Errorf("C-stable: prior computed day is still held; inspect native anchor")
	}
	fail := func(err error) error { b.stageErr = err; return err }
	if receipt.Day != b.previous.Day+1 || before.Core.Day != int64(b.previous.Day) || result.State.Core.Day != int64(receipt.Day) || result.State.Identity != before.Identity || !v3StableSameBudget(receipt.Budget, result.Budget) {
		return fail(fmt.Errorf("C-stable: actual ComputeFull result/identity/budget is not this actor's next candidate"))
	}
	if b.access.StateSHA256 == nil || b.access.Candidate == nil {
		return fail(errV3StableUnknownContract)
	}
	oldSHA, err := b.access.StateSHA256(before)
	if err != nil || oldSHA != b.previous.StateSHA256 {
		return fail(fmt.Errorf("C-stable: actual opening state does not match the previous native receipt: %v", err))
	}
	sha, err := b.access.StateSHA256(result.State)
	if err != nil || sha != receipt.StateSHA256 {
		return fail(fmt.Errorf("C-stable: actual final state does not match the computed complete receipt: %v", err))
	}
	beforeAir, err := v3StableAtmosphere(before, nil, false)
	if err != nil {
		return fail(err)
	}
	finalAir, err := v3StableAtmosphere(result.State, result.Trace.FinalTemperature, true)
	if err != nil {
		return fail(err)
	}
	day, err := b.access.Candidate(v3StableCandidate{Before: before, Result: result, BeforeAtmosphere: beforeAir, FinalAtmosphere: finalAir, Receipt: receipt})
	if err != nil {
		return fail(fmt.Errorf("%w: %v", errV3StableUnknownContract, err))
	}
	if day.CheckActual == nil || !v3StableSameBudget(day.Audit, result.Budget) {
		return fail(fmt.Errorf("C-stable: complete actual projection/source-audit binding missing"))
	}
	// Candidate accessor cannot substitute a B receipt, film anchor or partial
	// state. PendingACK detaches scalar/process/probe projections for this day.
	day.Receipt = v3StableCopyReceipt(receipt)
	day.Anchor = chronos.PrefixAnchor{}
	if err := b.sink.Stage(day); err != nil {
		return fail(err)
	}
	copy := v3StableCopyReceipt(receipt)
	b.pending = &copy
	return nil
}

// AfterACK is the UNIQUE diagnostic advance. Call only in the existing real
// native.PaceHooks.Committed(receipt,anchor), after all native ACK checks. An
// error here means that native day may already exist; never resubmit Step.
func (b *v3StableAfterACK) AfterACK(actual model.DayReceipt, anchor chronos.PrefixAnchor) error {
	if b.stageErr != nil {
		return fmt.Errorf("C-stable: D%d is already native-ACKed at %d but projection is held: %w", actual.Day, anchor.Position, b.stageErr)
	}
	if b.pending == nil || anchor.Position == 0 || !v3StableSameReceipt(*b.pending, actual) {
		return fmt.Errorf("C-stable: actual ACK differs from held candidate; inspect already-landed native receipt/anchor")
	}
	if err := b.sink.Commit(actual, anchor); err != nil {
		return fmt.Errorf("C-stable: D%d already ACKed at %d; diagnostic refused without rerunning physics: %w", actual.Day, anchor.Position, err)
	}
	b.previous = v3StableCopyReceipt(actual)
	b.pending = nil
	return nil
}

// The real typed native state identity remains the host's complete codec.
// This comparison is only useful to a contract checking the retained exact
// post-C temperature accessor; it is not a persisted state or native proof.
func v3StableFinalTemperatureIsActual(c v3StableCandidate) bool {
	return reflect.DeepEqual(c.FinalAtmosphere.FinalTemperature, c.Result.Trace.FinalTemperature)
}
