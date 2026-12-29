package resident

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident/countercheck"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	PortableBundleLocal  = "this-ledger"
	PortableBundleParent = "parent-proof"
)

// ErrPortableBundlePath identifies a syntactically invalid caller-supplied
// path. A valid path that is not an intact bundle produces a different error.
var ErrPortableBundlePath = errors.New("Specify the absolute local publication root to read the bundle")

// FixedNativeMaterialChecks binds the shipped pure checkers. It does not
// discover checks on disk or register checks from a ledger.
func FixedNativeMaterialChecks() (map[string]oh.MaterialCheck, error) {
	return countercheck.NativeRegistry(
		counter.ResidentVersion, counter.CheckResident, counter.CheckResidentRelay,
		counter.ProblemVersion, counter.ProblemMachine, counter.CheckProblemRule, counter.CheckProblemRelay,
		counter.SegmentVersion, counter.CheckSegment,
		counter.PrefixVersion, counter.CheckProblemPrefix,
		counter.PackedVersion, UnpackCertificate, counter.CheckProblemPackedOriginal,
	)
}

// PortableBundleLedger binds the exact published layout for strict reads.
// Neither this function nor the portable readers initialize a ledger.
func PortableBundleLedger(root string) (*oh.Ledger, error) {
	if !filepath.IsAbs(root) || strings.HasPrefix(filepath.Clean(root), "\\\\") || strings.ContainsAny(root, "\r\n\t\x00") {
		return nil, ErrPortableBundlePath
	}
	if err := timeline.CheckPortableDirectory(root); err != nil {
		return nil, err
	}
	local := filepath.Join(root, PortableBundleLocal)
	if err := timeline.CheckPortableDirectory(local); err != nil {
		return nil, err
	}
	parent := filepath.Join(root, PortableBundleParent)
	switch _, err := os.Lstat(parent); {
	case err == nil:
		if err := timeline.CheckPortableDirectory(parent); err != nil {
			return nil, err
		}
		// Continuations only support an ordinary material parent.
		return oh.NewContinuationLedger(local, oh.NewLedger(parent)), nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	// As in the existing read command, a bad built-in binding must not
	// prevent ordinary material replay; native approval still fails closed.
	checks, _ := FixedNativeMaterialChecks()
	return oh.NewLedger(local).WithMaterialChecks(checks), nil
}
