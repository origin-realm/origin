package runauthority

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// ErrAdmissionNotFound means the authenticated principal has no recorded
// admission for this run and key. It says nothing about other principals.
var ErrAdmissionNotFound = errors.New("run authority: admission not found")

func admissionIdentity(ref bridge.RunRef, principal, key string) string {
	return identity("origin.run.intent/1\n", "intent-", ref.WorldID, ref.RunID, principal, key)
}

type nativeRunProof interface {
	State() kernel.ManagedMomentState
	VerifyAnchor(chronos.PrefixAnchor) error
	VerifiedMomentCut(spec.Hash) (kernel.ManagedMomentCut, error)
}

// runProof joins one control snapshot with native evidence from the same
// custody window. Both existing writer views and cold readers use these checks.
type runProof struct {
	ref      bridge.RunRef
	manifest bridge.OpenRunRequest
	control  *controlState
	native   nativeRunProof
}

func (entry *run) proof() runProof {
	return runProof{ref: entry.ref, manifest: entry.manifest, control: &entry.control.state, native: entry.native}
}

// InspectAdmission returns the existing receipt for the submitting principal.
// PermitInspect authorizes the run lookup; it never grants access to another
// principal's admission namespace. This method never creates or retries a run
// or admission, reserves a writer epoch, or invokes an admission planner.
// A cold lookup of a known receipt replays the existing native journals for
// exact evidence; it is not a cheap poll of a cached admission status.
func (authority *Authority) InspectAdmission(
	ctx context.Context, auth bridge.Auth, ref bridge.RunRef, key string,
) (receipt bridge.AdmissionReceipt, err error) {
	if _, err := bridge.MarshalRequest(bridge.StateRequest{Run: ref}); err != nil {
		return receipt, err
	}
	if key == "" || !utf8.ValidString(key) {
		return receipt, fmt.Errorf("%w: admission key must be nonempty UTF-8", bridge.ErrInvalidWire)
	}
	principal, err := authority.principal(ctx, auth, PermitInspect, ref)
	if err != nil {
		return receipt, err
	}
	id := admissionIdentity(ref, principal, key)
	receipts, err := authority.readAdmissionIDs(ctx, ref, []string{id}, ErrAdmissionNotFound)
	if err != nil {
		return bridge.AdmissionReceipt{}, err
	}
	return *receipts[0], nil
}

// InspectAdmissions reads 1–64 of the authenticated principal's own keys
// from one retained snapshot. Entries keep request order and duplicates; a
// nil entry means that exact own key is absent. Any other failure returns no
// slice. A cold batch verifies the native journal once if at least one key
// is known. Authorization is checked again after custody is released.
func (authority *Authority) InspectAdmissions(ctx context.Context, auth bridge.Auth, ref bridge.RunRef,
	keys []string,
) ([]*bridge.AdmissionReceipt, error) {
	if ctx == nil || len(keys) == 0 || len(keys) > 64 {
		return nil, fmt.Errorf("%w: admission batch requires a context and 1 to 64 keys", bridge.ErrInvalidWire)
	}
	if _, err := bridge.MarshalRequest(bridge.StateRequest{Run: ref}); err != nil {
		return nil, err
	}
	keys = slices.Clone(keys)
	for _, key := range keys {
		if key == "" || !utf8.ValidString(key) {
			return nil, fmt.Errorf("%w: admission key must be nonempty UTF-8", bridge.ErrInvalidWire)
		}
	}
	principal, err := authority.principal(ctx, auth, PermitInspect, ref)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(keys))
	for i, key := range keys {
		ids[i] = admissionIdentity(ref, principal, key)
	}
	receipts, readErr := authority.readAdmissionIDs(ctx, ref, ids, nil)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A read error can reveal whether retained evidence exists. Reauthorize
	// both successful data and error distinctions after all custody is gone.
	current, err := authority.principal(ctx, auth, PermitInspect, ref)
	if err != nil {
		return nil, err
	}
	if current != principal {
		return nil, &bridge.Refusal{Code: bridge.CodeForbiddenSeatScope}
	}
	if readErr != nil {
		return nil, readErr
	}
	return receipts, nil
}

// readAdmissionIDs reads one exact control/native snapshot. missing is nil
// for batch absence and retains the original single-lookup refusal otherwise.
func (authority *Authority) readAdmissionIDs(ctx context.Context, ref bridge.RunRef, ids []string,
	missing error,
) ([]*bridge.AdmissionReceipt, error) {
	entry, err := authority.existingEntry(ref)
	if err != nil {
		return nil, err
	}
	if entry != nil {
		entry.mu.Lock()
		defer entry.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.closed {
			return nil, ErrClosed
		}
		if entry.control != nil {
			if entry.control.fault != nil {
				return nil, entry.control.fault
			}
			return entry.proof().inspectAdmissions(ids, missing)
		}
	}

	entry = &run{ref: ref, dir: authority.runDirectory(ref)}
	var receipts []*bridge.AdmissionReceipt
	err = inspectControl(entry.dir, authority.controlSync, func(control controlState) error {
		request, err := birthRequest(ref, control.birth)
		if err != nil {
			return heldUnknown(err)
		}
		if !slices.ContainsFunc(ids, func(id string) bool {
			_, known := control.admissions[id]
			return known
		}) {
			if missing != nil {
				return missing
			}
			receipts = make([]*bridge.AdmissionReceipt, len(ids))
			return nil
		}
		proof, err := authority.retainedCutProof(ctx, entry, request, &control)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		receipts, err = proof.inspectAdmissions(ids, missing)
		return err
	})
	if err != nil {
		return nil, classifyCutRead(entry.dir, err)
	}
	return receipts, nil
}

func (proof runProof) inspectAdmissions(ids []string, missing error) ([]*bridge.AdmissionReceipt, error) {
	var batch *admissionBatchProof
	if len(ids) > 1 {
		batch = &admissionBatchProof{
			verifiedCuts: make(map[string]struct{}),
			verdicts:     make(map[string]intentVerdict, len(ids)),
		}
		for _, id := range ids {
			batch.verdicts[id] = intentVerdict{}
		}
	}
	receipts := make([]*bridge.AdmissionReceipt, len(ids))
	for i, id := range ids {
		previous, known := proof.control.admissions[id]
		if !known {
			if missing != nil {
				return nil, missing
			}
			continue
		}
		record, err := decodeAdmission(previous, proof.ref)
		if err != nil {
			return nil, heldUnknown(err)
		}
		receipt, err := proof.currentAdmissionInRead(previous, record.Receipt, batch)
		if err != nil {
			return nil, err
		}
		receipts[i] = &receipt
	}
	return receipts, nil
}

// admissionBatchProof belongs to one locked read snapshot. Retain only verdicts
// requested from their exact indexed cuts, never the full cut projections.
type admissionBatchProof struct {
	verifiedCuts map[string]struct{}
	verdicts     map[string]intentVerdict
}

func (proof runProof) readAdmissionVerdict(cutID, id string, batch *admissionBatchProof) (intentVerdict, error) {
	if batch != nil {
		if _, verified := batch.verifiedCuts[cutID]; verified {
			return batch.verdict(id)
		}
	}
	issued, err := proof.verifiedCut(proof.control.cuts[cutID])
	if err != nil {
		return intentVerdict{}, err
	}
	if batch != nil {
		for _, verdict := range issued.Intents {
			if _, wanted := batch.verdicts[verdict.ID]; wanted && proof.control.outcomes[verdict.ID] == cutID {
				batch.verdicts[verdict.ID] = verdict
			}
		}
		batch.verifiedCuts[cutID] = struct{}{}
		return batch.verdict(id)
	}
	for _, verdict := range issued.Intents {
		if verdict.ID == id {
			return verdict, nil
		}
	}
	return intentVerdict{}, heldUnknown(errors.New("verified cut omits the indexed intent"))
}

func (batch *admissionBatchProof) verdict(id string) (intentVerdict, error) {
	verdict := batch.verdicts[id]
	if verdict.ID == "" {
		return intentVerdict{}, heldUnknown(errors.New("verified cut omits the indexed intent"))
	}
	return verdict, nil
}
