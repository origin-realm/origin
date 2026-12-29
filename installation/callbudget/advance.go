package callbudget

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// AdvanceNext applies the provider budget to one phase of an existing, bound
// installation. This pin-only entry is not for cold handoffs; use AdvanceFrom.
// Supervision still owns the cut comparison, proposal,
// world effect, and verification. A charged unknown refuses before Resume.
// Each completed phase must have one returned slot for every configured
// resident, in the frozen roster order. Services and work grants are outside
// this adapter; use a separately bound operator without them.
//
// Providers must be ready for synchronous Commune. This method charges entry
// into that method, not transport retries a provider chooses to perform.
func (ledger *Ledger) AdvanceNext(ctx context.Context, binding *supervision.OperatorBinding, directory string, cut supervision.OperatorCut, providers map[spec.SelfID]oracle.Oracle) (progress supervision.OperatorProgress, err error) {
	if ctx == nil || binding == nil {
		return progress, supervision.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return progress, err
	}
	snapshot, err := ledger.Inspect()
	if err != nil {
		return progress, err
	}
	scope, err := spec.CanonicalDigest(binding.Identity())
	if err != nil {
		return progress, err
	}
	if scope != snapshot.Pin.Binding || cut.ServiceRevision != 0 {
		return progress, fmt.Errorf("%w: budget binding or unsupported service cut", supervision.ErrConflict)
	}
	if err := snapshot.dispatchable(); err != nil {
		return progress, err
	}
	session, err := binding.Resume(ctx, directory, cut)
	if err != nil {
		return progress, err
	}
	defer func() { err = errors.Join(err, session.Close()) }()

	status, err := session.Status()
	if err != nil {
		return progress, err
	}
	// Resume can finish existing memory work. Take the current ledger cut
	// after custody, then recheck the slot on every dispatch.
	snapshot, err = ledger.Inspect()
	if err != nil {
		return progress, err
	}
	if err := snapshot.dispatchable(); err != nil {
		return progress, err
	}
	if status.Services != nil || status.Work != nil ||
		status.CompletedPhases+status.ConfiguredRemaining != snapshot.Pin.Phases {
		return progress, fmt.Errorf("%w: unsupported budgeted operator status", supervision.ErrConflict)
	}
	base := status.CompletedPhases * snapshot.Pin.Residents
	chargedHere := len(snapshot.Calls) - base
	if chargedHere < 0 || chargedHere > snapshot.Pin.Residents || (status.ConfiguredRemaining == 0 && chargedHere != 0) {
		return progress, fmt.Errorf("%w: call sequence does not match the operator cut", supervision.ErrConflict)
	}
	if status.ConfiguredRemaining == 0 {
		return session.Advance(ctx, 1, nil)
	}
	if base+snapshot.Pin.Residents > snapshot.Pin.Limit {
		return progress, errors.Join(supervision.ErrHeld, ErrExhausted)
	}
	phase, err := session.PreparePhase(ctx, status.CompletedPhases+1)
	if err != nil {
		return progress, err
	}
	wrapped, err := ledger.phaseProviders(phase, providers, base, chargedHere)
	if err != nil {
		return progress, err
	}
	return session.Advance(ctx, 1, wrapped)
}

func (ledger *Ledger) phaseProviders(phase supervision.PhaseRecord, providers map[spec.SelfID]oracle.Oracle, base, chargedHere int) (map[spec.SelfID]oracle.Oracle, error) {
	if len(phase.Attempts) != ledger.pin.Residents {
		return nil, fmt.Errorf("%w: frozen roster differs from the budget", supervision.ErrConflict)
	}
	wrapped := make(map[spec.SelfID]oracle.Oracle, len(phase.Attempts))
	for index, attempt := range phase.Attempts {
		if index < chargedHere {
			if attempt.Phase != resident.PhaseProposed {
				return nil, fmt.Errorf("%w: charged slot has no matching saved proposal", supervision.ErrConflict)
			}
			continue
		}
		if attempt.Phase != resident.PhasePrepared {
			return nil, fmt.Errorf("%w: saved attempt has no corresponding charge", supervision.ErrConflict)
		}
		provider := providers[attempt.Request.SelfID]
		if missingProvider(provider) {
			return nil, fmt.Errorf("%w: missing provider for roster slot %d", supervision.ErrInvalid, index+1)
		}
		wrapped[attempt.Request.SelfID] = guardedProvider{ledger, base + index + 1, provider}
	}
	return wrapped, nil
}

func missingProvider(provider oracle.Oracle) bool {
	if provider == nil {
		return true
	}
	value := reflect.ValueOf(provider)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

type ticketContextKey struct{}

// TicketFrom lets a provider correlate its own read-only evidence with this
// execution. The context label is not an upstream idempotency guarantee.
func TicketFrom(ctx context.Context) (Ticket, bool) {
	ticket, ok := ctx.Value(ticketContextKey{}).(Ticket)
	return ticket, ok
}

type guardedProvider struct {
	ledger   *Ledger
	sequence int
	provider oracle.Oracle
}

func (guardedProvider) Name() string                  { return "budgeted-provider" }
func (guardedProvider) Awaken(context.Context) error  { return supervision.ErrInvalid }
func (guardedProvider) Silence(context.Context) error { return supervision.ErrInvalid }

func (guardedProvider) CommuneStream(context.Context, *oracle.Petition) (<-chan oracle.Fragment, error) {
	return nil, supervision.ErrInvalid
}

func (provider guardedProvider) Commune(ctx context.Context, petition *oracle.Petition) (revelation *oracle.Revelation, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ticket, err := provider.ledger.reserve(provider.sequence)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, supervision.ErrUnknown
	}

	// A provider panic is also an unknown outcome. Do not let the
	// supervisor persist the panic's potentially private value.
	defer func() {
		if recover() != nil {
			revelation, err = nil, supervision.ErrUnknown
		}
	}()
	reply, providerErr := provider.provider.Commune(context.WithValue(ctx, ticketContextKey{}, ticket), petition)
	switch {
	case errors.Is(providerErr, oracle.ErrCompletionRefused):
		if err := provider.ledger.finish(ticket, Refused); err != nil {
			return nil, err
		}
		return nil, oracle.ErrCompletionRefused
	case providerErr != nil || reply == nil:
		// Do not propagate raw device errors into the world's hold record.
		return nil, supervision.ErrUnknown
	default:
		if err := provider.ledger.finish(ticket, Returned); err != nil {
			return nil, err
		}
		return reply, nil
	}
}
