package callbudget

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// Position is the externally retained point of a clean handoff. Pin names
// the ledger; LedgerDigest names its entire charged prefix, including saved
// results. Cut independently names the supervisor's audited world position.
// A restored copy cannot attest its own freshness.
type Position struct {
	Pin          Pin                     `json:"pin"`
	LedgerDigest spec.Hash               `json:"ledger_digest"`
	Cut          supervision.OperatorCut `json:"world_cut"`
	Roster       fixedRoster             `json:"resident_roster"`
}

// WorkTicket binds a slot to the already sealed supervision input. Two
// different inputs on divergent histories can reuse a bare slot after a
// rollback; their work tickets differ. No request text or reply is carried.
type WorkTicket struct {
	Slot Ticket    `json:"slot"`
	Work spec.Hash `json:"work"`
}

// WorkReceipt is an independent provider's terminal observation for one
// work ticket, supplied by the caller. It is never permission to retry.
type WorkReceipt struct {
	Ticket  WorkTicket `json:"ticket"`
	Outcome Outcome    `json:"outcome"`
}

// CapturePosition validates a writer's known cut at enrollment or a clean
// handoff. Keep the result outside both stores. Do not call this on a restored
// copy to replace a missing or mismatched position from the previous writer.
// Capture the initial point on the enrollment handle returned by Create. If
// that live handle was reopened before enrollment finished, supply the same
// compiled configuration as the optional argument to obtain its exact roster.
func (ledger *Ledger) CapturePosition(ctx context.Context, binding *supervision.OperatorBinding, directory string, knownCut supervision.OperatorCut, configured ...supervision.Config) (Position, error) {
	if len(configured) > 1 {
		return Position{}, fmt.Errorf("%w: expected at most one bound configuration", supervision.ErrInvalid)
	}
	snapshot, err := ledger.scopedSnapshot(ctx, binding)
	if err != nil {
		return Position{}, err
	}
	roster := ledger.roster
	if len(configured) == 1 {
		roster, err = rosterForConfig(binding.Identity(), configured[0])
		if err != nil {
			return Position{}, err
		}
	}
	position, err := positionFor(snapshot, knownCut, roster)
	if err != nil {
		return Position{}, err
	}
	position.Roster, err = ledger.checkWorld(ctx, binding, directory, position, snapshot, nil)
	if err != nil {
		return Position{}, err
	}
	if position.Roster == (fixedRoster{}) {
		return Position{}, fmt.Errorf("%w: initial capture requires the bound roster from enrollment or its compiled configuration", supervision.ErrInvalid)
	}
	return position, nil
}

// VerifyHandoff reads the supplied stores against an independently retained
// position, plus any independent provider receipts the receiver possesses. It
// never advances or invokes a provider. A receipt ahead of the local ledger
// is a refusal, not permission to reconstruct the slot or retry.
func (ledger *Ledger) VerifyHandoff(ctx context.Context, binding *supervision.OperatorBinding, directory string, expected Position, receipts ...WorkReceipt) error {
	_, _, err := ledger.verifyHandoff(ctx, binding, directory, expected, receipts)
	return err
}

func (ledger *Ledger) verifyHandoff(ctx context.Context, binding *supervision.OperatorBinding, directory string, expected Position, receipts []WorkReceipt) (Snapshot, fixedRoster, error) {
	snapshot, err := ledger.requirePosition(ctx, binding, expected)
	if err != nil {
		return Snapshot{}, fixedRoster{}, err
	}
	roster, err := ledger.checkWorld(ctx, binding, directory, expected, snapshot, receipts)
	return snapshot, roster, err
}

// AdvanceFrom repeats the read-only handoff checks before taking a live
// session. That same session compares the retained cut, freezes exactly one
// roster, and uses the original budgeted provider boundary. Only a successful
// advancement returns a successor position; retain it independently again.
// This entry supports clean phase boundaries, not a raw recovery override.
func (ledger *Ledger) AdvanceFrom(ctx context.Context, binding *supervision.OperatorBinding, directory string, expected Position, providers map[spec.SelfID]oracle.Oracle, receipts ...WorkReceipt) (progress supervision.OperatorProgress, next Position, err error) {
	snapshot, roster, err := ledger.verifyHandoff(ctx, binding, directory, expected, receipts)
	if err != nil {
		return progress, next, err
	}
	base := len(snapshot.Calls)
	chargesAfter := base + snapshot.Pin.Residents
	var ready map[spec.SelfID]oracle.Oracle
	if base/snapshot.Pin.Residents < snapshot.Pin.Phases {
		if chargesAfter > snapshot.Pin.Limit {
			return progress, next, errors.Join(supervision.ErrHeld, ErrExhausted)
		}
		if roster == (fixedRoster{}) {
			return progress, next, fmt.Errorf("%w: retained initial position has no configured roster", supervision.ErrInvalid)
		}
		// Validate the bound IDs, not the size of the caller's map. Do this
		// before Resume or preparation can change the retained clean cut.
		ready = make(map[spec.SelfID]oracle.Oracle, snapshot.Pin.Residents)
		for index, self := range roster[:snapshot.Pin.Residents] {
			device := providers[self]
			if missingProvider(device) {
				return progress, next, fmt.Errorf("%w: missing provider for roster slot %d (%s)", supervision.ErrInvalid, index+1, self)
			}
			ready[self] = device
		}
	}
	session, err := binding.Resume(ctx, directory, expected.Cut)
	if err != nil {
		return progress, next, err
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			next = Position{}
			err = errors.Join(err, closeErr)
		}
	}()

	status, err := session.Status()
	if err != nil {
		return progress, next, err
	}
	if _, err := ledger.requirePosition(ctx, binding, expected); err != nil {
		return progress, next, err
	}
	if status.Cut != expected.Cut || status.Services != nil || status.Work != nil ||
		status.CompletedPhases+status.ConfiguredRemaining != snapshot.Pin.Phases ||
		base != status.CompletedPhases*snapshot.Pin.Residents {
		return progress, next, fmt.Errorf("%w: operator state differs from the clean handoff", supervision.ErrConflict)
	}
	if status.ConfiguredRemaining == 0 {
		progress, err = session.Advance(ctx, 1, nil)
		if err == nil {
			next = expected
		}
		return progress, next, err
	}
	phase, err := session.PreparePhase(ctx, status.CompletedPhases+1)
	if err != nil {
		return progress, next, err
	}
	scoped, err := workProviders(snapshot.Pin, phase, ready, base)
	if err != nil {
		return progress, next, err
	}
	wrapped, err := ledger.phaseProviders(phase, scoped, base, 0)
	if err != nil {
		return progress, next, err
	}
	// Check again after preparation. Each reservation subsequently competes
	// for its exact slot under the existing exclusive on-disk rule.
	if _, err := ledger.requirePosition(ctx, binding, expected); err != nil {
		return progress, next, err
	}
	progress, err = session.Advance(ctx, 1, wrapped)
	if err != nil {
		return progress, next, err
	}
	// The phase already committed and passed replay. A late cancellation
	// must not discard its handoff position during this final read.
	after, err := ledger.scopedSnapshot(context.WithoutCancel(ctx), binding)
	if err != nil {
		return progress, next, err
	}
	if err := after.dispatchable(); err != nil {
		return progress, next, err
	}
	if progress.Completed != 1 || !progress.Replayed || len(after.Calls) != chargesAfter {
		return progress, next, fmt.Errorf("%w: no coherent successor position", supervision.ErrConflict)
	}
	next, err = positionFor(after, progress.After, roster)
	return progress, next, err
}

// ReadWorkReceipt joins a provider receipt with a local charged slot and the
// supervisor's audited attempt identity. A positive independent observation
// can coexist with a locally unknown call. Neither state is changed.
func (ledger *Ledger) ReadWorkReceipt(ctx context.Context, binding *supervision.OperatorBinding, directory string, receipt WorkReceipt) (Readback, error) {
	snapshot, err := ledger.scopedSnapshot(ctx, binding)
	if err != nil {
		return Readback{}, err
	}
	call, err := receiptCall(snapshot, receipt)
	if err != nil {
		return Readback{}, err
	}
	view, err := inspectHandoffWorld(ctx, binding, directory, true)
	if err != nil {
		return Readback{Call: call}, err
	}
	return matchWorkReceipt(snapshot.Pin, view, call, receipt)
}

func (ledger *Ledger) scopedSnapshot(ctx context.Context, binding *supervision.OperatorBinding) (Snapshot, error) {
	if ctx == nil || binding == nil {
		return Snapshot{}, supervision.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	snapshot, err := ledger.Inspect()
	if err != nil {
		return Snapshot{}, err
	}
	scope, err := spec.CanonicalDigest(binding.Identity())
	if err != nil {
		return Snapshot{}, err
	}
	if scope != snapshot.Pin.Binding {
		return Snapshot{}, fmt.Errorf("%w: operator binding differs from the budget", supervision.ErrConflict)
	}
	return snapshot, nil
}

func positionFor(snapshot Snapshot, cut supervision.OperatorCut, roster fixedRoster) (Position, error) {
	digest, err := spec.CanonicalDigest(snapshot)
	if err != nil {
		return Position{}, err
	}
	return Position{Pin: snapshot.Pin, LedgerDigest: digest, Cut: cut, Roster: roster}, nil
}

func (ledger *Ledger) requirePosition(ctx context.Context, binding *supervision.OperatorBinding, expected Position) (Snapshot, error) {
	if expected.LedgerDigest == "" || !expected.Pin.valid() || expected.Cut.ServiceRevision != 0 ||
		expected.Cut.OperationalRevision == 0 || expected.Cut.History.Count < 1 ||
		expected.Cut.History.Digest == "" || expected.Cut.History.LastEventID == "" {
		return Snapshot{}, fmt.Errorf("%w: a complete independently retained position is required", supervision.ErrInvalid)
	}
	snapshot, err := ledger.scopedSnapshot(ctx, binding)
	if err != nil {
		return Snapshot{}, err
	}
	actual, err := positionFor(snapshot, expected.Cut, expected.Roster)
	if err != nil {
		return Snapshot{}, err
	}
	if actual.Pin != expected.Pin || actual.LedgerDigest != expected.LedgerDigest {
		return Snapshot{}, fmt.Errorf("%w: budget differs from retained position", supervision.ErrConflict)
	}
	return snapshot, nil
}

func (ledger *Ledger) checkWorld(ctx context.Context, binding *supervision.OperatorBinding, directory string, expected Position, snapshot Snapshot, receipts []WorkReceipt) (fixedRoster, error) {
	if err := snapshot.dispatchable(); err != nil {
		return fixedRoster{}, err
	}
	for _, receipt := range receipts {
		if _, err := receiptCall(snapshot, receipt); err != nil {
			return fixedRoster{}, err
		}
	}
	view, err := inspectHandoffWorld(ctx, binding, directory, false)
	if err != nil {
		return fixedRoster{}, err
	}
	cut := supervision.OperatorCut{OperationalRevision: view.Revision, History: view.StoredWorldPrefix}
	if cut != expected.Cut || (len(view.Phases) != 0 && !view.RecordedPhasesDone) ||
		len(snapshot.Calls) != len(view.Phases)*snapshot.Pin.Residents {
		return fixedRoster{}, fmt.Errorf("%w: world or roster differs from retained clean position", supervision.ErrConflict)
	}
	roster, err := handoffRoster(view, expected.Roster, snapshot.Pin.Residents)
	if err != nil {
		return fixedRoster{}, err
	}
	for _, receipt := range receipts {
		call, err := receiptCall(snapshot, receipt)
		if err != nil {
			return fixedRoster{}, err
		}
		if _, err := matchWorkReceipt(snapshot.Pin, view, call, receipt); err != nil {
			return fixedRoster{}, err
		}
	}
	_, err = ledger.requirePosition(ctx, binding, expected)
	return roster, err
}

func handoffRoster(view supervision.Inspection, retained fixedRoster, residents int) (fixedRoster, error) {
	roster := retained
	if phases := len(view.Phases); phases != 0 {
		attempts := view.Phases[phases-1].Offered
		if len(attempts) != residents {
			return fixedRoster{}, fmt.Errorf("%w: audited roster size differs from the budget", supervision.ErrConflict)
		}
		var audited fixedRoster
		for index, attempt := range attempts {
			audited[index] = attempt.SelfID
		}
		if retained != (fixedRoster{}) && retained != audited {
			return fixedRoster{}, fmt.Errorf("%w: audited roster differs from the retained roster", supervision.ErrConflict)
		}
		roster = audited
	}
	if roster == (fixedRoster{}) {
		return roster, nil // Historical position with no completed phase to read.
	}
	seen := make(map[spec.SelfID]bool, residents)
	for index, self := range roster {
		if index >= residents {
			if self != "" {
				return fixedRoster{}, fmt.Errorf("%w: retained roster exceeds its size", supervision.ErrConflict)
			}
			continue
		}
		if self == "" || seen[self] {
			return fixedRoster{}, fmt.Errorf("%w: retained roster has a missing or repeated resident", supervision.ErrConflict)
		}
		seen[self] = true
	}
	return roster, nil
}

func inspectHandoffWorld(ctx context.Context, binding *supervision.OperatorBinding, directory string, allowUnknown bool) (supervision.Inspection, error) {
	path, err := localPath(directory)
	if err != nil {
		return supervision.Inspection{}, err
	}
	if err := plainDirectory(path); err != nil {
		return supervision.Inspection{}, err
	}
	for _, name := range []string{"operations.jsonl", "world.jsonl"} {
		info, err := os.Lstat(filepath.Join(path, name))
		if err != nil || !info.Mode().IsRegular() {
			return supervision.Inspection{}, fmt.Errorf("%w: handoff carrier is not ordinary: %s", supervision.ErrConflict, name)
		}
	}
	for _, name := range []string{"calls.jsonl", "services.jsonl", "services.head"} {
		if _, err := os.Lstat(filepath.Join(path, name)); !errors.Is(err, os.ErrNotExist) {
			return supervision.Inspection{}, fmt.Errorf("%w: handoff does not read legacy or service carriers: %s", supervision.ErrConflict, name)
		}
	}
	view, err := binding.Inspect(ctx, path, supervision.OperatorAccess{})
	if ctx.Err() != nil {
		return view, ctx.Err()
	}
	if err != nil && (!allowUnknown || !errors.Is(err, supervision.ErrHeld) || errors.Is(err, supervision.ErrNotOwner) || len(view.Unknowns) == 0) {
		return view, err
	}
	if !view.WorldPrefixVerified || !view.OperationsConsistent || view.Services != nil || view.Work != nil {
		return view, fmt.Errorf("%w: work receipt requires a verified ordinary world prefix", supervision.ErrConflict)
	}
	return view, nil
}

func receiptCall(snapshot Snapshot, receipt WorkReceipt) (Call, error) {
	slot := receipt.Ticket.Slot
	if slot.Sequence < 1 || slot.Sequence > len(snapshot.Calls) {
		return Call{}, fmt.Errorf("%w: provider receipt has no charged slot at this position", supervision.ErrConflict)
	}
	call := snapshot.Calls[slot.Sequence-1]
	if call.Ticket != slot || (receipt.Outcome != Returned && receipt.Outcome != Refused) ||
		(call.Local != Unknown && call.Local != receipt.Outcome) {
		return Call{}, fmt.Errorf("%w: provider receipt contradicts the local charge", supervision.ErrConflict)
	}
	return call, nil
}

func matchWorkReceipt(pin Pin, view supervision.Inspection, call Call, receipt WorkReceipt) (Readback, error) {
	local := Readback{Call: call}
	slot := call.Ticket
	if slot.Phase > len(view.Phases) || slot.Member > len(view.Phases[slot.Phase-1].Offered) {
		return local, fmt.Errorf("%w: provider receipt has no observed attempt", supervision.ErrConflict)
	}
	attempt := view.Phases[slot.Phase-1].Offered[slot.Member-1]
	if attempt.Revision < 2 || attempt.InputHash == "" || receipt.Ticket != workTicket(pin, slot, attempt.InputHash) {
		return local, fmt.Errorf("%w: provider receipt names different work", supervision.ErrConflict)
	}
	local.Provider = receipt.Outcome
	return local, nil
}

func workTicket(pin Pin, slot Ticket, input spec.Hash) WorkTicket {
	digest := spec.DigestOf([]byte("origin-call-budget-work/1\x00" + string(pin.Binding) + "\x00" + string(input)))
	return WorkTicket{Slot: slot, Work: digest}
}

type workTicketContextKey struct{}

// WorkTicketFrom returns the scoped ticket for a provider called by
// AdvanceFrom. A bare TicketFrom alone is not a work-bound receipt key.
func WorkTicketFrom(ctx context.Context) (WorkTicket, bool) {
	ticket, ok := ctx.Value(workTicketContextKey{}).(WorkTicket)
	return ticket, ok
}

type workProvider struct {
	oracle.Oracle
	ticket WorkTicket
}

func (provider workProvider) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	if slot, ok := TicketFrom(ctx); !ok || slot != provider.ticket.Slot {
		return nil, supervision.ErrConflict
	}
	return provider.Oracle.Commune(context.WithValue(ctx, workTicketContextKey{}, provider.ticket), petition)
}

func workProviders(pin Pin, phase supervision.PhaseRecord, providers map[spec.SelfID]oracle.Oracle, base int) (map[spec.SelfID]oracle.Oracle, error) {
	scoped := make(map[spec.SelfID]oracle.Oracle, len(phase.Attempts))
	for index, attempt := range phase.Attempts {
		if attempt.InputHash == "" {
			return nil, fmt.Errorf("%w: prepared attempt has no input commitment", supervision.ErrConflict)
		}
		device := providers[attempt.Request.SelfID]
		if !missingProvider(device) {
			ticket := workTicket(pin, pin.ticket(base+index+1), attempt.InputHash)
			scoped[attempt.Request.SelfID] = workProvider{Oracle: device, ticket: ticket}
		}
	}
	return scoped, nil
}
