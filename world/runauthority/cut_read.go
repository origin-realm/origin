package runauthority

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/kernel"
)

// ErrIssuedCutNotFound means the authenticated run has no settlement for the
// supplied handle. It carries no information about other runs.
var ErrIssuedCutNotFound = errors.New("run authority: issued cut not found")

// IssuedCutIdentity identifies one complete, final settlement. It carries
// neither its authorization handle nor effect or admission evidence.
type IssuedCutIdentity struct {
	Run    bridge.RunRef
	Moment bridge.Moment
	Anchor bridge.Anchor
}

// InspectIssuedCut verifies one previously issued cut for an authorized
// inspector of this exact run. It joins the recorded settlement to its
// native ACK and prefix even if a newer cut is now at the head. A handle is
// not authorization. This method never opens a writer, creates a run, or
// issues or retries settlement. Cold reads replay existing native journals.
func (authority *Authority) InspectIssuedCut(
	ctx context.Context, auth bridge.Auth, ref bridge.RunRef, handle bridge.CutHandle,
) (result IssuedCutIdentity, err error) {
	if ctx == nil || handle == "" || !utf8.ValidString(string(handle)) {
		return result, fmt.Errorf("%w: cut lookup requires a context and nonempty UTF-8 handle", bridge.ErrInvalidWire)
	}
	if _, err := bridge.MarshalRequest(bridge.StateRequest{Run: ref}); err != nil {
		return result, err
	}
	if _, err := authority.principal(ctx, auth, PermitInspect, ref); err != nil {
		return result, err
	}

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
				return result, entry.control.fault
			}
			candidate, err := findIssuedCut(ctx, ref, entry.control.state.lastCut, handle)
			if err != nil {
				return result, err
			}
			return entry.proof().issuedCutIdentity(ctx, candidate)
		}
	}

	entry = &run{ref: ref, dir: authority.runDirectory(ref)}
	err = inspectControl(entry.dir, authority.controlSync, func(control controlState) error {
		request, err := birthRequest(ref, control.birth)
		if err != nil {
			return heldUnknown(err)
		}
		candidate, err := findIssuedCut(ctx, ref, control.lastCut, handle)
		if err != nil {
			return err
		}
		proof, err := authority.retainedCutProof(ctx, entry, request, &control)
		if err != nil {
			return err
		}
		result, err = proof.issuedCutIdentity(ctx, candidate)
		return err
	})
	if err != nil {
		return IssuedCutIdentity{}, classifyCutRead(entry.dir, err)
	}
	return result, nil
}

func findIssuedCut(ctx context.Context, ref bridge.RunRef, last *storedCut, handle bridge.CutHandle) (storedCut, error) {
	for candidate := last; candidate != nil; candidate = candidate.previous {
		if err := ctx.Err(); err != nil {
			return storedCut{}, err
		}
		issued, err := decodeCut(ref, *candidate)
		if err != nil {
			return storedCut{}, heldUnknown(err)
		}
		if *issued.Cut.Handle == handle {
			return *candidate, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return storedCut{}, err
	}
	return storedCut{}, ErrIssuedCutNotFound
}

func (proof runProof) issuedCutIdentity(ctx context.Context, candidate storedCut) (IssuedCutIdentity, error) {
	if err := ctx.Err(); err != nil {
		return IssuedCutIdentity{}, err
	}
	issued, err := proof.verifiedCut(candidate)
	if err != nil {
		return IssuedCutIdentity{}, err
	}
	if err := ctx.Err(); err != nil {
		return IssuedCutIdentity{}, err
	}
	cut := issued.Cut
	return IssuedCutIdentity{Run: cut.Run, Moment: cut.Moment, Anchor: *cut.Anchor}, nil
}

type retainedRunProof struct {
	runProof
	read *kernel.ManagedReceiptRead
}

func (authority *Authority) retainedCutProof(ctx context.Context, entry *run, request bridge.OpenRunRequest, control *controlState) (retainedRunProof, error) {
	installed, err := authority.resolveInstallation(ctx, entry.ref, request, control.birth)
	if err != nil {
		return retainedRunProof{}, err
	}
	native, err := kernel.InspectManagedReceipts(entry.nativeConfiguration(installed))
	if err != nil {
		return retainedRunProof{}, heldUnknown(err)
	}
	return retainedRunProof{runProof{ref: entry.ref, manifest: request, control: control, native: native}, native}, nil
}

func classifyCutRead(directory string, err error) error {
	switch {
	case isOwned(err):
		return errors.Join(bridge.ErrConflict, err)
	case errors.Is(err, os.ErrNotExist):
		if _, statErr := os.Lstat(directory); errors.Is(statErr, os.ErrNotExist) {
			return errors.Join(ErrRunNotFound, err)
		}
		return heldUnknown(err)
	default:
		return err
	}
}

// IssuedCutSource identifies the current verified native journal for trusted
// local export. The path is not approval outside the custody callback.
type IssuedCutSource struct {
	Cut         bridge.Cut
	Realm       bridge.Digest
	JournalPath string
}

// WithCurrentIssuedCut allows a caller with write authority to copy the
// current issued cut of an existing run only if its entire settled prefix
// has no effects. It takes only read custody; a native writer must have
// closed the run first. The callback may
// read the journal under this guard, but it must not re-enter the run or
// mutate its stores. No writer epoch is acquired or checked.
func (authority *Authority) WithCurrentIssuedCut(ctx context.Context, auth bridge.Auth, ref bridge.RunRef,
	handle bridge.CutHandle, use func(IssuedCutSource) error,
) error {
	if use == nil {
		return authority.WithCurrentIssuedCutRead(ctx, auth, ref, handle, nil)
	}
	return authority.WithCurrentIssuedCutRead(ctx, auth, ref, handle, func(source IssuedCutSource, _ *kernel.ManagedReceiptRead) error {
		return use(source)
	})
}

// WithCurrentIssuedCutRead additionally gives the trusted callback the exact
// detached native read that proved the cut. After the callback the read is a
// historical snapshot, not proof that the cut is still current or authorized.
func (authority *Authority) WithCurrentIssuedCutRead(ctx context.Context, auth bridge.Auth, ref bridge.RunRef,
	handle bridge.CutHandle, use func(IssuedCutSource, *kernel.ManagedReceiptRead) error,
) error {
	if ctx == nil || use == nil || handle == "" || !utf8.ValidString(string(handle)) {
		return fmt.Errorf("%w: current cut requires a context, handle and export operation", bridge.ErrInvalidWire)
	}
	if _, err := bridge.MarshalRequest(bridge.StateRequest{Run: ref}); err != nil {
		return err
	}
	if _, err := authority.principal(ctx, auth, PermitWrite, ref); err != nil {
		return err
	}
	if _, err := authority.existingEntry(ref); err != nil {
		return err
	}

	entry := &run{ref: ref, dir: authority.runDirectory(ref)}
	called := false
	err := inspectControl(entry.dir, authority.controlSync, func(control controlState) error {
		request, err := birthRequest(ref, control.birth)
		if err != nil {
			return heldUnknown(err)
		}
		last, err := control.currentExportCut(ref, handle)
		if err != nil {
			return err
		}
		proof, err := authority.retainedCutProof(ctx, entry, request, &control)
		if err != nil {
			return err
		}
		current, err := proof.verifiedCut(last)
		if err != nil {
			return err
		}
		native := proof.native.State()
		head := anchor(native.Head)
		if native.Open != nil || native.Started || native.Completeness != kernel.MomentComplete ||
			native.Latest == nil || native.Latest.ID != last.nativeID || head == nil || !current.Cut.Anchor.Match(*head) {
			return heldUnknown(errors.New("issued cut is not the complete native tail"))
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		called = true
		return use(IssuedCutSource{
			Cut: current.Cut, Realm: bridge.Digest(control.birth.Realm), JournalPath: filepath.Join(entry.dir, worldName),
		}, proof.read)
	})
	if called {
		// The callback's path errors concern the receiver, not this run.
		return err
	}
	return classifyCutRead(entry.dir, err)
}

// currentExportCut selects the exact settled endpoint without searching
// previous cuts. The monotone replay summary covers every earlier settlement.
func (control *controlState) currentExportCut(ref bridge.RunRef, handle bridge.CutHandle) (storedCut, error) {
	if control.freeze != nil || control.frozen != nil {
		return storedCut{}, heldUnknown(errors.New("run has a retained unfinished freeze"))
	}
	last := control.lastCut
	if last == nil {
		return storedCut{}, fmt.Errorf("%w: run has no current issued cut", bridge.ErrConflict)
	}
	issued, err := decodeCut(ref, *last)
	if err != nil {
		return storedCut{}, heldUnknown(err)
	}
	if *issued.Cut.Handle != handle {
		return storedCut{}, fmt.Errorf("%w: handle does not identify the current issued cut", bridge.ErrConflict)
	}
	if control.hasSettledEffects {
		return storedCut{}, fmt.Errorf("%w: settled journal prefix includes effects", bridge.ErrConflict)
	}
	return *last, nil
}
