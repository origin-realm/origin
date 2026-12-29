// Package execution runs bounded helper processes. Windows Start uses a private
// same-user Job; StartConfined additionally requires an AppContainer. The
// separate Linux entry point admits only a static, single-task worker. Stopping
// a process cannot reverse effects it may already have performed.
package execution

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrUnsupported       = errors.New("helper execution is unsupported")
	ErrInvalidCommand    = errors.New("invalid helper command")
	ErrCaptureIncomplete = errors.New("helper output capture is incomplete")
	ErrCleanupCapacity   = errors.New("helper cleanup capacity is exhausted")
	// ErrConfinement means a confined launch was refused: a missing platform
	// facility, an attribute the system would not accept, or a child whose
	// actual token, policy or Job did not match the requested confinement.
	// A refusal is never retried in ordinary Start.
	ErrConfinement = errors.New("confined helper execution is unavailable")
)

const (
	MaxStdinBytes          = 64 << 10
	MaxArgumentBytes       = 24 << 10
	MaxEnvironmentBytes    = 32 << 10
	MaxArguments           = 256
	MaxEnvironment         = 256
	MaxDirectoryBytes      = 4096
	MaxObservedProcessIDs  = 256
	MaxOutstandingCleanups = 8
)

// Command names an absolute executable, without a shell. Environment replaces
// the child environment when non-nil; nil asks Windows to inherit it directly.
// Start copies all caller-owned slices before creating a process.
type Command struct {
	Path        string
	Args        []string
	Directory   string
	Environment []string
	Stdin       []byte
	Limits      Limits
}

// ConfinedCommand names one confined launch: the same owned command, plus the
// package SID of the dedicated pre-provisioned AppContainer profile the child
// must actually receive. The confined mode assigns the private Job as part of
// creation, requests the restricted child-process policy, and refuses to run
// the child until the host has read the actual token, policy and Job back.
// The SID is host configuration; the guest supplies none of it.
type ConfinedCommand struct {
	Command
	PackageSID string
}

// Limits are always bounded: zero fields select DefaultLimits. CPUTime is the
// aggregate Job user-mode CPU time, rounded up to 100 ns, not CPU percentage or
// kernel time. Windows checks it periodically, so it is not an exact cutoff.
// Memory limits bound committed virtual memory, not resident working set.
// OutputBytes bounds the combined captured stdout and stderr; overflow requests
// Job termination and is reported separately from the resulting observation.
type Limits struct {
	WallTime           time.Duration
	CPUTime            time.Duration
	ActiveProcesses    uint32
	ProcessMemoryBytes uint64
	JobMemoryBytes     uint64
	OutputBytes        uint64
}

func DefaultLimits() Limits {
	return Limits{
		WallTime: 30 * time.Second, CPUTime: 5 * time.Second,
		ActiveProcesses: 8, ProcessMemoryBytes: 128 << 20,
		JobMemoryBytes: 256 << 20, OutputBytes: 1 << 20,
	}
}

// ConfinedLimits is the fixed policy a confined launch runs under: one process,
// five seconds of wall time, one second of aggregate user CPU, 128 MiB of
// process commitment, 256 MiB of Job commitment and 4,096 captured output
// bytes. These are admission ceilings, not deterministic fuel, a physical
// memory guarantee or a measured production size, and the confined mode
// refuses a wider policy instead of normalizing one.
func ConfinedLimits() Limits {
	return Limits{
		WallTime: 5 * time.Second, CPUTime: time.Second,
		ActiveProcesses: 1, ProcessMemoryBytes: 128 << 20,
		JobMemoryBytes: 256 << 20, OutputBytes: 4 << 10,
	}
}

type LimitSupport struct {
	WallTime           bool
	CPUTime            bool
	ActiveProcesses    bool
	ProcessMemoryBytes bool
	JobMemoryBytes     bool
	OutputBytes        bool
}

// Enforced contains the concrete private-Job settings and local wall/output
// bounds. Ancestor Jobs may impose stricter limits; these are not relaxed here.
type LimitReport struct {
	Requested         Limits
	Supported         LimitSupport
	Enforced          Limits
	CPUTimeIsPeriodic bool
	MemoryIsCommit    bool
}

// Accounting is observed OS Job accounting, plus local elapsed time and bytes
// actually read from the two owned pipes. InputBytes counts completed pipe
// writes, not bytes proven consumed by the helper. ProcessIDs is a separately sampled
// current Job list, not a complete process-creation journal. CPU and I/O totals
// include exited processes. Peak memory is the native reported commitment peak,
// not heap or RSS, and is not a sum of successful application allocations.
type Accounting struct {
	ActiveProcesses uint32
	TotalProcesses  uint32
	// TerminatedProcesses is the native count of limit-violation terminations,
	// not every process that exited or was explicitly stopped.
	TerminatedProcesses    uint32
	ProcessIDs             []uint32
	UserTime               time.Duration
	KernelTime             time.Duration
	PeakProcessMemoryBytes uint64
	PeakJobMemoryBytes     uint64
	ReadBytes              uint64
	WriteBytes             uint64
	InputBytes             uint64
	OutputBytes            uint64
	WallTime               time.Duration
	ObservedAt             time.Time
}

type StopReason string

const (
	StopExited      StopReason = "exited"
	StopRequested   StopReason = "requested"
	StopContext     StopReason = "start_context_canceled"
	StopWallLimit   StopReason = "wall_limit"
	StopOutputLimit StopReason = "output_limit"
	StopObservation StopReason = "observation_failed"
)

// Result separates a stop request from observed process death. Stopped requires
// a signaled root process and a queried Job active-process count of zero. A
// nonzero exit code alone is not classified as a particular resource violation.
// CaptureIncomplete is independent of Stopped: after death, owned output pipes
// drain for at most 250 ms before they are closed if another writer keeps them
// open. In that case Wait/Stop return ErrCaptureIncomplete with Stopped=true.
type Result struct {
	PID                 uint32
	ExitCode            uint32
	ExitCodeKnown       bool
	MembershipVerified  bool
	Stopped             bool
	StopReason          StopReason
	OutputTruncated     bool
	CaptureIncomplete   bool
	InputIncomplete     bool
	Stdout              []byte
	Stderr              []byte
	ObservedProcessIDs  []uint32
	ProcessIDsTruncated bool
	Accounting          Accounting
	Limits              LimitReport
}

type Snapshot struct {
	Result
	StopRequested bool
}

// ConfinementEvidence is what the host read back from the actual confined
// child before it was allowed to run. Every field is an observation of this
// child: a requested attribute, a valid SID string or a Windows version is
// never reported here as if it were a verified token, policy or Job. A refused
// launch returns no evidence.
type ConfinementEvidence struct {
	// PackageSID is the canonical text of the package SID the child token
	// actually carries.
	PackageSID string
	// AppContainer and LessPrivileged report the token's own classification.
	AppContainer               bool
	LessPrivilegedAppContainer bool
	// CapabilityCount is the number of capabilities the child token actually
	// carries; a confined guest is admitted with none.
	CapabilityCount uint32
	// NoChildProcessCreation and AllowsSecureProcessCreation are the actual
	// child-process mitigation policy bits of the child after creation.
	NoChildProcessCreation      bool
	AllowsSecureProcessCreation bool
	// JobMember is the actual private-Job membership of the child; ParentMember
	// is the creating process's own membership, which must be false.
	JobMember    bool
	ParentMember bool
}

// LaunchError identifies a failed pre-execution stage and whether cleanup of
// the newly created, still-owned process was independently observed.
type LaunchError struct {
	Stage            string
	PID              uint32
	CleanupConfirmed bool
	Cleanup          Cleanup
	Err              error
}

// Cleanup retains the original launch handles while death is unconfirmed.
// Retry never reacquires a process by PID. PendingCleanups preserves discoverable
// custody even when a caller discards the LaunchError. Retry attempts are
// serialized and bounded by the caller's deadline or five seconds, whichever is
// earlier. Cancellation does not abandon custody or imply process death.
type Cleanup interface {
	Snapshot() CleanupStatus
	Retry(context.Context) (CleanupStatus, error)
}

type CleanupStatus struct {
	PID         uint32
	Confirmed   bool
	Outstanding bool
	Attempts    uint32
}

func (err *LaunchError) Error() string {
	return fmt.Sprintf("helper launch %s (pid %d, cleanup confirmed %t): %v", err.Stage, err.PID, err.CleanupConfirmed, err.Err)
}

func (err *LaunchError) Unwrap() error { return err.Err }
