package execution

import (
	"context"
	"time"
)

// LinuxCommand runs one static Linux/amd64 executable with no access to the
// caller's filesystem or network namespace. Launcher is the absolute path to
// the trusted execution-linux-launcher binary. ScratchDirectory is an existing
// operator-chosen directory; a private mount covers it in the child only.
// Neither field is guest input. No host directory or environment is inherited.
type LinuxCommand struct {
	Launcher         string
	ScratchDirectory string
	Path             string
	Args             []string
	Stdin            []byte
	Limits           LinuxLimits
}

// LinuxLimits are deliberately separate from Windows Job limits. CPUSeconds
// is the kernel's whole-second process CPU limit (user plus system CPU), and
// AddressSpaceBytes bounds virtual address space, not committed memory or RSS.
// A worker can create neither process nor thread. Zero selects the default;
// nonzero settings outside the supported envelope are refused, not rounded.
type LinuxLimits struct {
	WallTime          time.Duration
	CPUSeconds        uint64
	AddressSpaceBytes uint64
	OutputBytes       uint64
}

// LinuxObservation describes what the trusted launcher read back from Linux
// before exec: namespace IDs, rlimits, no-new-privileges and seccomp mode.
// Verified means that this setup readback matched. It does not prove the
// worker started or completed, and these values are limits, not usage. A
// refused launch has a zero observation.
type LinuxObservation struct {
	Verified          bool
	CPUSeconds        uint64
	AddressSpaceBytes uint64
}

// LinuxHostBounds contains the wall deadline and combined capture ceiling
// applied by the Go host, including defaults. These are not Linux readbacks
// or observed usage. A call that never created the launcher has zero bounds.
type LinuxHostBounds struct {
	WallTime    time.Duration
	OutputBytes uint64
}

// LinuxResult separates configured host bounds, pre-exec readback and actual
// process/output observations. Stopped confirms reaping, not useful work. A
// caller checks the error, stop reason, signal/exit code, and expected output
// independently; neither a nil error nor StopExited proves a successful job.
type LinuxResult struct {
	HostBounds      LinuxHostBounds
	Observation     LinuxObservation
	Stopped         bool
	ExitCode        int
	Signal          int
	StopReason      StopReason
	WallTime        time.Duration
	OutputTruncated bool
	Stdout          []byte
	Stderr          []byte
}

// RunLinuxRestricted owns the process until its exit is observed, including on
// cancellation. It never falls back to an ordinary process. The legacy Start
// and StartConfined entry points retain their Windows semantics.
func RunLinuxRestricted(ctx context.Context, command LinuxCommand) (LinuxResult, error) {
	return runLinuxRestricted(ctx, command)
}
