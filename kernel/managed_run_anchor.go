package kernel

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

const managedRunAnchorVersion = "origin.kernel.managed-run-anchor/1"

// ErrManagedRunAnchorMismatch means the restored pair does not match the
// independently retained source anchor, or the anchor version is unsupported.
var ErrManagedRunAnchorMismatch = errors.New("kernel: managed run anchor mismatch")

// ManagedRunAnchor is the comparable, JSON-serializable identity of one
// closed, acknowledged ManagedRun cut. Head binds all physical world bytes;
// MomentDigest binds all physical moment bytes, including refused inputs not
// carved into the world. LatestACK is the plan ID named in the last ACK.
// This is evidence of equality to a separately trusted anchor, not authority.
type ManagedRunAnchor struct {
	Version      string               `json:"version"`
	Run          spec.RunID           `json:"run"`
	Aion         spec.Hash            `json:"aion"`
	Resident     spec.SelfID          `json:"resident"`
	Head         chronos.PrefixAnchor `json:"head"`
	MomentDigest spec.Hash            `json:"moment_sha256"`
	LatestACK    spec.Hash            `json:"latest_ack"`
	Sealed       bool                 `json:"sealed"`
}

// CaptureManagedRunAnchor replays an existing pair under native read
// ownership. At the source, stop writing and close the run before capturing,
// then keep it quiescent until both books have been copied. Keep the anchor
// independently of the copies. Genesis alone or any unacknowledged moment is
// not a carry cut. A sealed, acknowledged cut can still be captured.
func CaptureManagedRunAnchor(config ManagedRunConfig) (ManagedRunAnchor, error) {
	_, anchor, err := restoreManagedRunAnchor(config, false)
	return anchor, err
}

// VerifyManagedRunAt checks the installed pair, including sealed cuts, against
// an anchor obtained independently of those files. It does not grant write
// ownership, append records, or repair either book.
func VerifyManagedRunAt(config ManagedRunConfig, expected ManagedRunAnchor) error {
	if expected.Version != managedRunAnchorVersion {
		return fmt.Errorf("%w: unsupported version %q", ErrManagedRunAnchorMismatch, expected.Version)
	}
	actual, err := CaptureManagedRunAnchor(config)
	if err != nil {
		return err
	}
	if actual != expected {
		return ErrManagedRunAnchorMismatch
	}
	return nil
}

// OpenManagedRunAt checks an externally anchored cut and, only if it matches
// and is not sealed, returns the ordinary ManagedRun under the same native
// write ownership used for replay. On rejection it appends nothing and
// releases both books. The caller must close a successful result.
func OpenManagedRunAt(config ManagedRunConfig, expected ManagedRunAnchor) (*ManagedRun, error) {
	if expected.Version != managedRunAnchorVersion {
		return nil, fmt.Errorf("%w: unsupported version %q", ErrManagedRunAnchorMismatch, expected.Version)
	}
	run, actual, err := restoreManagedRunAnchor(config, true)
	if err != nil {
		return nil, err
	}
	if actual != expected {
		return nil, errors.Join(ErrManagedRunAnchorMismatch, run.Close())
	}
	if actual.Sealed {
		return nil, errors.Join(ErrRunSealed, run.Close())
	}
	return run, nil
}

type hashingMomentControl struct {
	momentControl
	reader io.Reader
}

func (control hashingMomentControl) Read(p []byte) (int, error) {
	return control.reader.Read(p)
}

func restoreManagedRunAnchor(config ManagedRunConfig, writable bool) (*ManagedRun, ManagedRunAnchor, error) {
	digest := sha256.New()
	// Hash the same original bytes the native reader validates through EOF.
	// Keep its descriptor and its append mode; never reopen by path to hash.
	run, err := restoreManagedRunWithControl(config, writable, func(path string, flags int) (momentControl, error) {
		file, err := os.OpenFile(path, flags, 0)
		if err != nil {
			return nil, err
		}
		return hashingMomentControl{momentControl: file, reader: io.TeeReader(file, digest)}, nil
	})
	if err != nil {
		return nil, ManagedRunAnchor{}, err
	}
	state := run.State()
	if state.Open != nil || state.Started || state.Completeness != MomentComplete || state.Latest == nil {
		return nil, ManagedRunAnchor{}, errors.Join(
			fmt.Errorf("%w: carry requires a settled moment ACK at the head", ErrManagedMomentHeld),
			run.Close(),
		)
	}
	return run, ManagedRunAnchor{
		Version:      managedRunAnchorVersion,
		Run:          run.runtime.Run(),
		Aion:         run.runtime.Scripture(),
		Resident:     config.Resident,
		Head:         state.Head,
		MomentDigest: spec.Hash(fmt.Sprintf("sha256:%x", digest.Sum(nil))),
		LatestACK:    state.Latest.ID,
		Sealed:       state.Sealed,
	}, nil
}
