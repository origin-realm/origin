package supervision

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ObserveSnapshot verifies an optimistic copy without taking, waiting for,
// or clearing OWNER. It reuses the ordinary inspector's private replay files.
// Success describes only bytes observed twice, never a live status or a
// reservation. A caller that intends to act must still use the normal
// exclusive entry. A supplied previous cut requires a private reading:
// revisions may not go backwards, and the entire earlier world mark must
// match this verified prefix. Does not establish operator ancestry.
// Assumes cooperating writers and trusted local paths.
func (binding *OperatorBinding) ObserveSnapshot(ctx context.Context, directory string, access OperatorAccess, previous *OperatorCut) (Inspection, error) {
	if binding == nil || binding.hosted.Realm() == nil || ctx == nil || !access.TrustedOperator || (previous != nil && !access.IncludePrivate) {
		return Inspection{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Inspection{}, err
	}
	source, err := operatorTarget(directory)
	if err != nil {
		return Inspection{}, err
	}
	if err = requirePlainComponents(source); err != nil {
		return Inspection{}, err
	}
	// Even the inspector's private staging must not touch the source.
	temp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return Inspection{}, err
	}
	if err = requirePlainComponents(temp); err != nil {
		return Inspection{}, err
	}
	original, err := os.Stat(source)
	if err != nil {
		return Inspection{}, err
	}
	// Compare file identities too (e.g. a Windows short-name spelling).
	for parent := temp; ; parent = filepath.Dir(parent) {
		info, err := os.Stat(parent)
		if err != nil {
			return Inspection{}, err
		}
		if os.SameFile(original, info) {
			return Inspection{}, fmt.Errorf("%w: temporary directory is inside the installation", ErrConflict)
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	result, err := binding.inspect(ctx, source, access, inspectObservation)
	if err != nil {
		return Inspection{}, err
	}
	if previous != nil {
		if result.Private == nil || previous.OperationalRevision == 0 || previous.OperationalRevision > result.Revision ||
			(previous.ServiceRevision != 0 && (result.Services == nil || previous.ServiceRevision > result.Services.Revision)) ||
			previous.History.Count < 1 || !matchesMark(result.Private.History, previous.History) {
			return Inspection{}, fmt.Errorf("%w: previous reading is not a confirmed world prefix", ErrConflict)
		}
	}
	return result, nil
}

func checkUnowned(directory string, original os.FileInfo) error {
	current, err := os.Lstat(directory)
	if err != nil || !current.IsDir() || !os.SameFile(original, current) {
		return ErrConflict
	}
	return ownerAbsent(directory)
}

func ownerAbsent(directory string) error {
	if _, err := os.Lstat(filepath.Join(directory, "OWNER")); !errors.Is(err, os.ErrNotExist) {
		return errors.Join(ErrNotOwner, err)
	}
	return nil
}

// Reduce overlap with a writer starting during a multi-file pass. This is
// not exclusion or version negotiation: the writer may start after the check.
// An exclusive export must use readCarrier directly; it owns the sentinel.
func readObservedCarrier(directory, name string) (carrierCapture, error) {
	if name == "services.head" {
		if err := ownerAbsent(directory); err != nil {
			return carrierCapture{}, err
		}
	}
	return readCarrier(directory, name)
}
