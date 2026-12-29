package runauthority

import (
	"context"
	"errors"
	"fmt"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/kernel"
)

const (
	TurnSettled    = "settled"
	TurnIncomplete = "incomplete"
	TurnUnknown    = "unknown"
)

// TurnCut identifies the exact issued settlement without exposing intent or
// effect records. The handle is not an authorization.
type TurnCut struct {
	Anchor bridge.Anchor    `json:"anchor"`
	Handle bridge.CutHandle `json:"handle"`
}

// TurnInspection is a local readback, not a bridge wire message or permission
// to retry. Only a complete, final authority settlement carries a Cut.
type TurnInspection struct {
	Run    bridge.RunRef `json:"run"`
	Moment bridge.Moment `json:"moment"`
	Status string        `json:"status"`
	Cut    *TurnCut      `json:"cut,omitempty"`
}

// InspectTurn looks up a turn by the original FreezeExpect, not by the current
// head or a handle the caller may never have received. It takes read custody,
// does not acquire a writer, and does not drive or adopt recovery work.
func (authority *Authority) InspectTurn(ctx context.Context, auth bridge.Auth, ref bridge.RunRef,
	expect bridge.FreezeExpect,
) (TurnInspection, error) {
	if ctx == nil {
		return TurnInspection{}, fmt.Errorf("%w: turn inspection requires a context", bridge.ErrInvalidWire)
	}
	if _, err := bridge.MarshalRequest(bridge.FreezeRequest{Run: ref, FreezeExpect: expect}); err != nil {
		return TurnInspection{}, err
	}
	principal, err := authority.principal(ctx, auth, PermitInspect, ref)
	if err != nil {
		return TurnInspection{}, err
	}
	result, readErr := authority.readTurn(ctx, ref, expect)
	if err := ctx.Err(); err != nil {
		return TurnInspection{}, err
	}
	// Reauthorize after custody, including before disclosing absence or mismatch.
	current, err := authority.principal(ctx, auth, PermitInspect, ref)
	if err != nil {
		return TurnInspection{}, err
	}
	if current != principal {
		return TurnInspection{}, &bridge.Refusal{Code: bridge.CodeForbiddenSeatScope}
	}
	if readErr != nil {
		return TurnInspection{}, readErr
	}
	return result, nil
}

func (authority *Authority) readTurn(ctx context.Context, ref bridge.RunRef,
	expect bridge.FreezeExpect,
) (result TurnInspection, err error) {
	entry, err := authority.existingEntry(ref)
	if err != nil {
		return result, err
	}
	if entry != nil {
		entry.mu.Lock()
		defer entry.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if entry.closed {
			return result, ErrClosed
		}
		if entry.control != nil {
			if entry.control.fault != nil {
				return result, heldUnknown(entry.control.fault)
			}
			return entry.proof().inspectTurn(ctx, expect)
		}
	}

	entry = &run{ref: ref, dir: authority.runDirectory(ref)}
	err = inspectControl(entry.dir, authority.controlSync, func(control controlState) error {
		request, err := birthRequest(ref, control.birth)
		if err != nil {
			return heldUnknown(err)
		}
		proof, err := authority.retainedCutProof(ctx, entry, request, &control)
		if err != nil {
			return err
		}
		result, err = proof.inspectTurn(ctx, expect)
		return err
	})
	return result, classifyCutRead(entry.dir, err)
}

func (proof runProof) inspectTurn(ctx context.Context, expect bridge.FreezeExpect) (TurnInspection, error) {
	if expect.Policy != proof.manifest.Policy || expect.Generation != proof.manifest.Generation {
		return TurnInspection{}, fmt.Errorf("%w: turn belongs to another policy or generation", bridge.ErrConflict)
	}
	moment, _ := expect.Moment.Uint64()
	for cut := proof.control.lastCut; cut != nil && cut.moment >= moment; cut = cut.previous {
		if err := ctx.Err(); err != nil {
			return TurnInspection{}, err
		}
		if cut.moment == moment {
			return proof.inspectSettledTurn(expect, cut)
		}
	}

	result := TurnInspection{Run: proof.ref, Moment: expect.Moment, Status: TurnUnknown}
	freeze := proof.control.freeze
	if freeze == nil || freeze.Moment != moment {
		return result, nil
	}
	plan, err := proof.loadFreeze()
	if err != nil {
		return TurnInspection{}, heldUnknown(err)
	}
	if plan.expect != expect {
		return TurnInspection{}, &bridge.Refusal{Code: bridge.CodeStaleExpectedRoot}
	}
	native := proof.native.State()
	frozen := proof.control.frozen
	if frozen != nil && native.Open != nil && native.Started && native.Completeness == kernel.MomentIncomplete {
		if _, _, err := proof.checkFrozen(bridge.Digest(frozen.BridgeID)); err != nil {
			return TurnInspection{}, heldUnknown(err)
		}
		result.Status = TurnIncomplete
	}
	return result, nil
}

func (proof runProof) inspectSettledTurn(expect bridge.FreezeExpect, stored *storedCut) (TurnInspection, error) {
	if stored.freeze == nil || stored.frozen == nil {
		return TurnInspection{}, heldUnknown(errors.New("settlement lacks its original freeze request"))
	}
	plan, err := proof.parseFreeze(stored.freeze)
	if err != nil {
		return TurnInspection{}, heldUnknown(err)
	}
	if _, err := decodeFrozen(proof.ref, plan, *stored.frozen); err != nil {
		return TurnInspection{}, heldUnknown(err)
	}
	if plan.expect != expect {
		return TurnInspection{}, &bridge.Refusal{Code: bridge.CodeStaleExpectedRoot}
	}
	issued, err := proof.verifiedCut(*stored)
	if err != nil {
		return TurnInspection{}, err
	}
	return TurnInspection{
		Run: proof.ref, Moment: expect.Moment, Status: TurnSettled,
		Cut: &TurnCut{Anchor: *issued.Cut.Anchor, Handle: *issued.Cut.Handle},
	}, nil
}
