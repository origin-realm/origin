package kernel

// Advance is the one reusable Host behavior an unattended caller needs: keep
// calling the ordered phase, on a Runtime some earlier call already began or
// resumed, until there is a good reason to stop. It adds no scheduler, no
// daemon, no protocol, and no callback. World time still comes only from the
// admitted declaration and the deeds already carved; Advance invents none of
// it, and supplies no resident proposal or inference call of its own — every
// moment it resolves is handed to ProcessMoment exactly as a caller driving
// the ordered phase by hand would hand it.

import (
	"context"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// AdvanceReason names why one Advance call returned to its caller.
type AdvanceReason string

const (
	// AdvanceBudget means the call spent maxMoments on successful moments.
	AdvanceBudget AdvanceReason = "budget"

	// AdvanceCanceled means ctx was done when Advance last checked, between
	// two synchronous ProcessMoment calls. The returned error wraps
	// ctx.Err(), so errors.Is against context.Canceled or
	// context.DeadlineExceeded still answers true.
	AdvanceCanceled AdvanceReason = "canceled"

	// AdvanceClockEnd means the moment most recently completed — by this
	// call or an earlier one — is the declaration's inclusive clock end.
	AdvanceClockEnd AdvanceReason = "clock-end"

	// AdvanceTerminal means a terminal outcome sealed the run, during this
	// call or an earlier one.
	AdvanceTerminal AdvanceReason = "terminal"

	// AdvanceFailed means a real error stopped the call: a nil context, a
	// zero budget, a Runtime that cannot presently order a moment
	// (unconsecrated, replaying, mid transition, poisoned, or already
	// failed), or ProcessMoment's own refusal of the moment it was handed.
	// err is never nil alongside this reason, and is returned exactly as
	// raised — never rewritten into a clean stop.
	AdvanceFailed AdvanceReason = "failed"
)

// AdvanceResult is the compact accounting one Advance call hands back.
// LastMoment is meaningful only when Completed is greater than zero. Neither
// field is a durability or safe-restart certificate for a later call or a
// later process.
type AdvanceResult struct {
	Reason     AdvanceReason
	Completed  uint64
	LastMoment spec.WorldMoment
}

// Advance drives the ordered phase of an already begun or resumed Runtime,
// one synchronous ProcessMoment(moment, nil) call at a time, until maxMoments
// successful moments are spent, ctx is done, the declared clock's inclusive
// end is reached, a terminal outcome seals the run, or a moment fails.
//
// Advance never Begins, loads, remounts, or repairs anything; it drives only
// the seam NextMoment and ProcessMoment already expose, and requires the
// caller's own begun or resumed Runtime. The caller remains the sole driver
// for the life of one call: Advance guards against nothing a second
// goroutine driving the same Runtime concurrently might do.
//
// A moment whose ordered phase would carve no deed is refused by
// ProcessMoment itself, exactly as a direct caller would be refused; Advance
// neither skips such a moment nor synthesizes one to get past it.
//
// Cancellation is observed only between two synchronous calls, never inside
// one: a moment already in flight finishes, and is counted, before the next
// check can stop the call. There is no goroutine, no preemption, no hard
// resource cap, and no rollback. If ProcessMoment partially commits a moment
// and then fails it, Advance preserves every deed that landed and returns
// the original failure unretried; this Runtime then refuses every later
// call. A fresh Runtime may later verify and resume the retained journal —
// that proves the retained deeds replay, not that the failed moment's later
// phases ever completed.
//
// Clock exhaustion never performs an out-of-range transition and never
// repeats or overflows the final moment, including one declared at the
// uint64 maximum: once the last completed moment is the declared end,
// Advance stops without calling ProcessMoment again, on this call or any
// later one. Repeating Advance once the clock has ended, or once a terminal
// outcome has sealed the run, does no new work and answers the same reason
// with a nil error.
//
// Precedence is fixed. A moment this call completes is checked, in order,
// for whether it sealed the run, then for whether it is the clock's last
// moment, so a moment that is both is reported terminal — and either beats
// this call's own budget or context. Away from such a boundary, including
// when the Runtime was already sealed, already spent, or already failed
// before this call began, the same order holds: the world's own state is
// read before budget, and budget before an already-done context, so a bad
// or finished Runtime is never laundered into a clean stop by an incidental
// limit. Every reason above is read as direct Runtime and Kernel state —
// never inferred by matching a sentinel against an accumulated failure's
// error chain, which a materializer's projection or an observer's transform
// is free to wrap around anything, this package's own sentinels included,
// for reasons that have nothing to do with this Runtime ever sealing.
func (r *Runtime) Advance(ctx context.Context, maxMoments uint64) (AdvanceResult, error) {
	var result AdvanceResult
	if ctx == nil {
		result.Reason = AdvanceFailed
		return result, errors.New("kernel: advance refuses a missing context")
	}
	if maxMoments == 0 {
		result.Reason = AdvanceFailed
		return result, errors.New("kernel: advance refuses a non-positive moment budget")
	}

	for {
		probe := r.advanceReadiness()
		if probe.err != nil {
			result.Reason = AdvanceFailed
			return result, probe.err
		}
		if probe.sealed {
			result.Reason = AdvanceTerminal
			return result, nil
		}
		if probe.exhausted {
			result.Reason = AdvanceClockEnd
			return result, nil
		}
		if result.Completed >= maxMoments {
			result.Reason = AdvanceBudget
			return result, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			result.Reason = AdvanceCanceled
			return result, fmt.Errorf("kernel: advance observed a done context after %d completed moment(s): %w",
				result.Completed, ctxErr)
		}

		if _, err := r.ProcessMoment(probe.next, nil); err != nil {
			result.Reason = AdvanceFailed
			return result, err
		}
		result.Completed++
		result.LastMoment = probe.next

		if r.sealed() {
			result.Reason = AdvanceTerminal
			return result, nil
		}
		if probe.next == probe.clockEnd {
			result.Reason = AdvanceClockEnd
			return result, nil
		}
	}
}

// advanceProbe is one locked snapshot of whether the ordered phase would
// admit a moment right now, and if not, why — read as direct state, never as
// an error to pattern-match. Exactly one of err, sealed, or exhausted holds,
// or none of them, in which case next and clockEnd name the moment Advance
// will hand ProcessMoment.
type advanceProbe struct {
	next      spec.WorldMoment
	clockEnd  spec.WorldMoment
	exhausted bool
	sealed    bool
	err       error
}

// advanceReadiness reads the same facts requireOrderable does for replaying,
// unconsecrated, mid transition, failed, and sealed, but in the order
// Advance needs rather than requireOrderable's own: failed precedes sealed
// here, because a failed run's own error can wrap an unrelated sentinel that
// happens to collide with ErrRunSealed (a materializer's projection or an
// observer's transform is free to wrap anything), and that collision must
// never be read as this Runtime actually being sealed. It also reads one
// fact requireOrderable does not check at all — the kernel's own poisoned
// flag, cheap to read, checked here alongside failed and ahead of sealed for
// the same reason. requireOrderable's own checks and order are unchanged for
// its own callers; this is Advance's own reading of Runtime and Kernel
// state, by direct state rather than by errors.Is against whatever
// requireOrderable would have returned.
//
// Exhaustion is not "the next moment would exceed the clock": once the
// clock's end is the maximum WorldMoment, nextOrderedMoment saturates there
// instead of overflowing, so the moment before exhaustion and the state
// after it can share one next-moment value. The discriminator is instead
// whether any moment has been ordered at all, paired with whether the last
// one carved is the declared end — a ProcessMoment call never carves past
// the declared end, so that equality is both necessary and sufficient.
func (r *Runtime) advanceReadiness() advanceProbe {
	r.seal.Lock()
	defer r.seal.Unlock()
	if r.replay {
		return advanceProbe{err: errors.New("kernel: replay runtime refuses live moment resolution")}
	}
	if !r.kernel.consecrated {
		return advanceProbe{err: ErrUnconsecrated}
	}
	if r.pending != nil {
		return advanceProbe{err: errors.New("kernel: ordered phase refuses a pending transaction")}
	}
	if r.kernel.poisoned {
		return advanceProbe{err: ErrPoisoned}
	}
	if r.failed != nil {
		return advanceProbe{err: fmt.Errorf("kernel: ordered phase refuses a failed run: %w", r.failed)}
	}
	if r.kernel.runSealed() {
		return advanceProbe{sealed: true}
	}
	clockEnd := r.declaration.Time.Clock.End
	count, last, _ := r.kernel.stone.DeedCountAndHead()
	if count > 1 && last.Event.WorldTime == clockEnd {
		return advanceProbe{clockEnd: clockEnd, exhausted: true}
	}
	return advanceProbe{next: r.nextOrderedMoment(), clockEnd: clockEnd}
}

// sealed answers whether a terminal outcome has ever carved a deed on this
// Runtime's stone, read under the same lock every other Runtime method reads
// it under.
func (r *Runtime) sealed() bool {
	r.seal.Lock()
	defer r.seal.Unlock()
	return r.kernel.runSealed()
}
