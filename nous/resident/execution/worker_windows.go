//go:build windows && (amd64 || arm64)

package execution

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	jobBasicAndIOAccounting = 8
	jobExtendedLimits       = 9
	jobProcessIDList        = 3
	jobLimitFlags           = 0x2000 | 0x0004 | 0x0008 | 0x0100 | 0x0200
	createSuspended         = 0x00000004
	extendedStartupInfo     = 0x00080000
	detachedProcess         = 0x00000008
	attributeHandleList     = 0x00020002
	terminationExitCode     = 0xe0000001
)

var (
	kernelDLL                = syscall.NewLazyDLL("kernel32.dll")
	createJobProc            = kernelDLL.NewProc("CreateJobObjectW")
	setJobProc               = kernelDLL.NewProc("SetInformationJobObject")
	queryJobProc             = kernelDLL.NewProc("QueryInformationJobObject")
	assignJobProc            = kernelDLL.NewProc("AssignProcessToJobObject")
	isInJobProc              = kernelDLL.NewProc("IsProcessInJob")
	terminateJobProc         = kernelDLL.NewProc("TerminateJobObject")
	resumeThreadProc         = kernelDLL.NewProc("ResumeThread")
	initializeAttributesProc = kernelDLL.NewProc("InitializeProcThreadAttributeList")
	updateAttributesProc     = kernelDLL.NewProc("UpdateProcThreadAttribute")
	deleteAttributesProc     = kernelDLL.NewProc("DeleteProcThreadAttributeList")
)

type basicLimitInformation struct {
	ProcessUserTime   int64
	JobUserTime       int64
	Flags             uint32
	MinimumWorkingSet uintptr
	MaximumWorkingSet uintptr
	ActiveProcesses   uint32
	Affinity          uintptr
	PriorityClass     uint32
	SchedulingClass   uint32
}

type ioCounters struct {
	ReadOperations  uint64
	WriteOperations uint64
	OtherOperations uint64
	ReadBytes       uint64
	WriteBytes      uint64
	OtherBytes      uint64
}

type extendedLimitInformation struct {
	Basic             basicLimitInformation
	IO                ioCounters
	ProcessMemory     uintptr
	JobMemory         uintptr
	PeakProcessMemory uintptr
	PeakJobMemory     uintptr
}

type basicAccountingInformation struct {
	UserTime            int64
	KernelTime          int64
	PeriodUserTime      int64
	PeriodKernelTime    int64
	PageFaults          uint32
	TotalProcesses      uint32
	ActiveProcesses     uint32
	TerminatedProcesses uint32
}

type accountingInformation struct {
	Basic basicAccountingInformation
	IO    ioCounters
}

type processIDInformation struct {
	Assigned uint32
	InList   uint32
	IDs      [64]uintptr
}

type startupInformation struct {
	syscall.StartupInfo
	Attributes unsafe.Pointer
}

// launchOperations is deliberately private and per-launch. Tests can make one
// native operation fail without mutating process-global hooks or another launch.
type launchOperations struct {
	supported   func() error
	configure   func(syscall.Handle, Limits) error
	assign      func(syscall.Handle, syscall.Handle) error
	member      func(syscall.Handle, syscall.Handle) (bool, error)
	resume      func(syscall.Handle) error
	afterCreate func() error
	cleanup     cleanupOperations
}

type cleanupOperations struct {
	terminate  func(syscall.Handle, uint32) error
	wait       func(syscall.Handle, uint32) (uint32, error)
	closeToken func(syscall.Token) error
}

func nativeOperations() launchOperations {
	return launchOperations{supported: requireAPIs, configure: configureJob, assign: assignProcess, member: processInJob, resume: resumeThread,
		cleanup: cleanupOperations{terminate: syscall.TerminateProcess, wait: syscall.WaitForSingleObject, closeToken: closeChildToken}}
}

var cleanupSlots = make(chan struct{}, MaxOutstandingCleanups)
var cleanupRegistry = struct {
	sync.Mutex
	entries map[*launchCleanup]struct{}
}{entries: make(map[*launchCleanup]struct{})}

// PendingCleanups returns retained original-handle obligations, including those
// whose LaunchError was discarded. Creation reserves their capacity in advance.
func PendingCleanups() []Cleanup {
	cleanupRegistry.Lock()
	result := make([]Cleanup, 0, len(cleanupRegistry.entries))
	for cleanup := range cleanupRegistry.entries {
		result = append(result, cleanup)
	}
	cleanupRegistry.Unlock()
	sort.Slice(result, func(left, right int) bool { return result[left].Snapshot().PID < result[right].Snapshot().PID })
	return result
}

type launchCleanup struct {
	mu   sync.Mutex
	gate chan struct{}
	job  syscall.Handle
	// token is a child token this launch opened and could not release. It is an
	// original handle of this launch: only a confirmed close releases it, so a
	// failed release keeps the obligation outstanding even after root death.
	token    syscall.Token
	process  syscall.ProcessInformation
	status   CleanupStatus
	retained bool
}

func retainCleanup(cleanup *launchCleanup) {
	cleanup.retained = true
	cleanupRegistry.Lock()
	cleanupRegistry.entries[cleanup] = struct{}{}
	cleanupRegistry.Unlock()
}

// Worker owns only its private Job, its newly created process and its pipe ends.
// A monitor remains responsible for cleanup even when callers abandon Wait.
type Worker struct {
	mu               sync.Mutex
	job              syscall.Handle
	process          syscall.Handle
	started          time.Time
	result           Result
	stopRequested    bool
	terminationSent  bool
	firstStopFailure time.Time
	failure          error
	done             chan struct{}
	input            *os.File
	output           *os.File
	errorOutput      *os.File
	ioWait           sync.WaitGroup
	ioDone           chan struct{}
}

func requireAPIs() error {
	for _, procedure := range []*syscall.LazyProc{
		createJobProc, setJobProc, queryJobProc, assignJobProc, isInJobProc,
		terminateJobProc, resumeThreadProc, initializeAttributesProc,
		updateAttributesProc, deleteAttributesProc,
	} {
		if err := procedure.Find(); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrUnsupported, procedure.Name, err)
		}
	}
	return nil
}

func nativeError(err error) error {
	if err == nil || err == syscall.Errno(0) {
		return syscall.EINVAL
	}
	return err
}

// Preserve pointer lifetime and heap placement across this extra syscall layer;
// a bare uintptr wrapper would hide them from compiler escape analysis.
//
//go:uintptrescapes
func callBoolean(procedure *syscall.LazyProc, arguments ...uintptr) error {
	value, _, err := procedure.Call(arguments...)
	if value == 0 {
		return fmt.Errorf("%s: %w", procedure.Name, nativeError(err))
	}
	return nil
}

func queryJob(job syscall.Handle, class uint32, value unsafe.Pointer, size uintptr) error {
	return callBoolean(queryJobProc, uintptr(job), uintptr(class), uintptr(value), size, 0)
}

func configureJob(job syscall.Handle, limits Limits) error {
	information := extendedLimitInformation{
		Basic:         basicLimitInformation{JobUserTime: int64(limits.CPUTime / (100 * time.Nanosecond)), Flags: jobLimitFlags, ActiveProcesses: limits.ActiveProcesses},
		ProcessMemory: uintptr(limits.ProcessMemoryBytes), JobMemory: uintptr(limits.JobMemoryBytes),
	}
	if err := callBoolean(setJobProc, uintptr(job), jobExtendedLimits, uintptr(unsafe.Pointer(&information)), unsafe.Sizeof(information)); err != nil {
		return fmt.Errorf("%w: requested Job limits: %w", ErrUnsupported, err)
	}
	var observed extendedLimitInformation
	if err := queryJob(job, jobExtendedLimits, unsafe.Pointer(&observed), unsafe.Sizeof(observed)); err != nil {
		return err
	}
	if !jobLimitsMatch(observed, limits) {
		return fmt.Errorf("%w: configured Job limits did not read back exactly", ErrUnsupported)
	}
	return nil
}

// readBackJobLimits reads the private Job back and requires the exact required
// extended limits. It runs again immediately before a confined child is
// resumed, so the confined mode never resumes on a request it did not re-read.
func readBackJobLimits(job syscall.Handle, limits Limits) error {
	var observed extendedLimitInformation
	if err := queryJob(job, jobExtendedLimits, unsafe.Pointer(&observed), unsafe.Sizeof(observed)); err != nil {
		return err
	}
	if !jobLimitsMatch(observed, limits) {
		return errors.New("confined Job limits did not read back exactly")
	}
	return nil
}

func assignProcess(job, process syscall.Handle) error {
	return callBoolean(assignJobProc, uintptr(job), uintptr(process))
}

func processInJob(process, job syscall.Handle) (bool, error) {
	var member int32
	err := callBoolean(isInJobProc, uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&member)))
	return member != 0, err
}

// jobLimitsMatch reports whether an observed extended-limit block carries
// exactly the required settings. It is the one comparison both the ordinary
// configuration readback and the confined pre-resume readback use, so a Job
// that silently lost a limit cannot pass either.
func jobLimitsMatch(observed extendedLimitInformation, limits Limits) bool {
	return observed.Basic.Flags == jobLimitFlags && observed.Basic.JobUserTime == int64(limits.CPUTime/(100*time.Nanosecond)) &&
		observed.Basic.ActiveProcesses == limits.ActiveProcesses && observed.ProcessMemory == uintptr(limits.ProcessMemoryBytes) && observed.JobMemory == uintptr(limits.JobMemoryBytes)
}

// initializeAttributes allocates a list sized for exactly count attributes.
// The size query is answered by Windows; a zero or absurd answer is refused
// before the list is trusted.
func initializeAttributes(count uint32) ([]byte, error) {
	var attributeBytes uintptr
	initializeAttributesProc.Call(0, uintptr(count), 0, uintptr(unsafe.Pointer(&attributeBytes)))
	if attributeBytes == 0 || attributeBytes > 1<<20 {
		return nil, fmt.Errorf("%w: invalid attribute-list size", ErrUnsupported)
	}
	attributes := make([]byte, attributeBytes)
	if err := callBoolean(initializeAttributesProc, uintptr(unsafe.Pointer(&attributes[0])), uintptr(count), 0, uintptr(unsafe.Pointer(&attributeBytes))); err != nil {
		return nil, err
	}
	return attributes, nil
}

// updateThreadAttribute inserts one attribute value into an initialized list.
// The value buffer must outlive the list, not merely this call.
//
//go:uintptrescapes
func updateThreadAttribute(list []byte, attribute uintptr, value unsafe.Pointer, size uintptr) error {
	return callBoolean(updateAttributesProc, uintptr(unsafe.Pointer(&list[0])), 0, attribute, uintptr(value), size, 0, 0)
}

// buildHandleListAttributes is the one creation attribute ordinary Start uses:
// exactly the inherited child pipe handles, so a concurrent generic launcher
// cannot widen what this child inherits. The list is adopted before the first
// insertion, so a failed insertion is still this launch's to delete.
func buildHandleListAttributes(list *attributeList, inherited []syscall.Handle) error {
	attributes, err := initializeAttributes(1)
	if err != nil {
		return err
	}
	list.bytes = attributes
	// The handle buffer is the value this attribute points at: the list keeps it
	// alive through its own deferred deletion.
	list.holds = inherited
	return updateThreadAttribute(list.bytes, attributeHandleList, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0]))
}

// attributeList owns one initialized attribute list. The launch registers its
// deletion before the list exists, so an initialization or insertion failure
// can never leave an initialized list behind; the confined path deletes it as
// soon as creation has consumed it while the ordinary path deletes on return.
// Windows refuses a second deletion of the same list, so deletion is once-only.
//
// A list stores raw pointers, so holds names the typed value owner this list
// points into — the inherited handles, or the confined attribute values. The
// deletion keeps that owner reachable through the actual native call, because a
// value the list pointed at must outlive the list, not merely the creation that
// read it.
type attributeList struct {
	bytes   []byte
	holds   any
	discard func(*attributeList)
	deleted bool
}

func (list *attributeList) delete() {
	if list.deleted || list.bytes == nil {
		return
	}
	list.deleted = true
	discard := list.discard
	if discard == nil {
		discard = deleteAttributes
	}
	discard(list)
	runtime.KeepAlive(list.holds)
}

func deleteAttributes(list *attributeList) {
	deleteAttributesProc.Call(uintptr(unsafe.Pointer(&list.bytes[0])))
}

func resumeThread(thread syscall.Handle) error {
	previous, _, err := resumeThreadProc.Call(uintptr(thread))
	if uint32(previous) == math.MaxUint32 {
		return nativeError(err)
	}
	if previous != 1 {
		return fmt.Errorf("unexpected suspended-thread count %d", previous)
	}
	return nil
}

func validateCommand(command Command) (Command, Limits, error) {
	invalid := func(reason string) (Command, Limits, error) {
		return Command{}, Limits{}, fmt.Errorf("%w: %s", ErrInvalidCommand, reason)
	}
	if !filepath.IsAbs(command.Path) || !strings.EqualFold(filepath.Ext(command.Path), ".exe") || strings.ContainsRune(command.Path, 0) {
		return invalid("Path must name an absolute .exe file without NUL")
	}
	if len(command.Args) > MaxArguments || len(command.Stdin) > MaxStdinBytes || len(command.Directory) > MaxDirectoryBytes {
		return invalid("argument, stdin or directory bound exceeded")
	}
	if command.Directory != "" && (!filepath.IsAbs(command.Directory) || strings.ContainsRune(command.Directory, 0)) {
		return invalid("Directory must be absolute and contain no NUL")
	}
	argumentBytes := len(command.Path)
	if argumentBytes > MaxArgumentBytes {
		return invalid("argument byte bound exceeded")
	}
	for _, argument := range command.Args {
		if strings.ContainsRune(argument, 0) || len(argument) > MaxArgumentBytes-argumentBytes {
			return invalid("argument byte bound exceeded or NUL present")
		}
		argumentBytes += len(argument)
	}
	if len(command.Environment) > MaxEnvironment {
		return invalid("environment count bound exceeded")
	}
	environmentBytes := 0
	names := make(map[string]bool, len(command.Environment))
	for _, entry := range command.Environment {
		name, _, found := strings.Cut(entry, "=")
		if !found || name == "" || strings.ContainsRune(entry, 0) || len(entry)+1 > MaxEnvironmentBytes-environmentBytes {
			return invalid("invalid or excessive environment entry")
		}
		name = strings.ToUpper(name)
		if names[name] {
			return invalid("duplicate environment name")
		}
		names[name] = true
		environmentBytes += len(entry) + 1
	}
	limits := command.Limits
	defaults := DefaultLimits()
	if limits.WallTime == 0 {
		limits.WallTime = defaults.WallTime
	}
	if limits.CPUTime == 0 {
		limits.CPUTime = defaults.CPUTime
	}
	if limits.ActiveProcesses == 0 {
		limits.ActiveProcesses = defaults.ActiveProcesses
	}
	if limits.ProcessMemoryBytes == 0 {
		limits.ProcessMemoryBytes = defaults.ProcessMemoryBytes
	}
	if limits.JobMemoryBytes == 0 {
		limits.JobMemoryBytes = defaults.JobMemoryBytes
	}
	if limits.OutputBytes == 0 {
		limits.OutputBytes = defaults.OutputBytes
	}
	if limits.WallTime <= 0 || limits.WallTime > 10*time.Minute || limits.CPUTime <= 0 || limits.CPUTime > 5*time.Minute ||
		limits.ActiveProcesses > 32 || limits.ProcessMemoryBytes < 16<<20 || limits.ProcessMemoryBytes > 512<<20 ||
		limits.JobMemoryBytes < 16<<20 || limits.JobMemoryBytes > 1<<30 || limits.OutputBytes > 4<<20 {
		return invalid("limits exceed the bounded helper envelope")
	}
	limits.CPUTime = ((limits.CPUTime + 99*time.Nanosecond) / (100 * time.Nanosecond)) * (100 * time.Nanosecond)
	command.Args = slices.Clone(command.Args)
	command.Environment = slices.Clone(command.Environment)
	command.Stdin = slices.Clone(command.Stdin)
	return command, limits, nil
}

func commandLine(command Command) ([]uint16, error) {
	arguments := append([]string{command.Path}, command.Args...)
	for index := range arguments {
		arguments[index] = syscall.EscapeArg(arguments[index])
	}
	line, err := syscall.UTF16FromString(strings.Join(arguments, " "))
	if err != nil || len(line) > 32767 {
		return nil, fmt.Errorf("%w: encoded Windows command line exceeds its bound", ErrInvalidCommand)
	}
	return line, nil
}

func environmentBlock(environment []string) []uint16 {
	if environment == nil {
		return nil
	}
	sort.Slice(environment, func(left, right int) bool {
		return strings.ToUpper(environment[left]) < strings.ToUpper(environment[right])
	})
	var block []uint16
	for _, entry := range environment {
		block = append(block, utf16.Encode([]rune(entry))...)
		block = append(block, 0)
	}
	if len(block) == 0 {
		block = append(block, 0)
	}
	return append(block, 0)
}

// Start creates the process suspended, assigns and independently verifies its
// private Job membership, and only then resumes its first thread. The supplied
// context governs the worker lifetime. Canceling a Wait context only ends that
// caller's wait and does not request termination.
func Start(ctx context.Context, command Command) (*Worker, error) {
	return startWithOperations(ctx, command, nativeOperations())
}

func startWithOperations(ctx context.Context, command Command, operations launchOperations) (*Worker, error) {
	worker, _, err := startCommand(ctx, command, operations, nil)
	return worker, err
}

// startCommand owns the one launch pipeline: owned copies and bounded limits,
// a configured private Job read back from the system, three owned pipe pairs,
// the creation attributes this mode requires, a suspended child, the
// post-create proof this mode requires, and only then a resumed first thread.
//
// confinement is nil for the ordinary same-user launch. When it is present the
// private Job is assigned by creation, no post-create assignment is attempted,
// and the actual child token, child-process policy and Job are read back before
// the thread is resumed: a child the attributes did not reach is refused here
// rather than repaired by an assignment.
func startCommand(ctx context.Context, command Command, operations launchOperations, confinement *confinementRequest) (worker *Worker, evidence ConfinementEvidence, launchErr error) {
	if ctx == nil {
		return nil, evidence, fmt.Errorf("%w: nil context", ErrInvalidCommand)
	}
	if err := ctx.Err(); err != nil {
		return nil, evidence, err
	}
	command, limits, err := validateCommand(command)
	if err != nil {
		return nil, evidence, err
	}
	if confinement != nil {
		// The confined policy is fixed by this package, and an absent
		// environment is refused rather than replaced by the ambient one: the
		// guest receives exactly what the host wrote down.
		if command.Environment == nil {
			return nil, evidence, fmt.Errorf("%w: confined launch requires an explicit environment", ErrInvalidCommand)
		}
		if command.Limits != (Limits{}) && command.Limits != ConfinedLimits() {
			return nil, evidence, fmt.Errorf("%w: confined launch uses the fixed confined limits", ErrInvalidCommand)
		}
		limits = ConfinedLimits()
	}
	line, err := commandLine(command)
	if err != nil {
		return nil, evidence, err
	}
	if err := operations.supported(); err != nil {
		if confinement != nil {
			err = fmt.Errorf("%w: %w", ErrConfinement, err)
		}
		return nil, evidence, err
	}
	select {
	case cleanupSlots <- struct{}{}:
	default:
		return nil, evidence, ErrCleanupCapacity
	}
	reservationOwned := true
	defer func() {
		if reservationOwned {
			<-cleanupSlots
		}
	}()
	stage := "create_job"
	var process syscall.ProcessInformation
	var job syscall.Handle
	var pipes []*os.File
	var inherited []syscall.Handle
	// unreleasedToken is a child token this launch opened and could not close:
	// it is an original handle of this launch, so the cleanup below owns it.
	var unreleasedToken syscall.Token
	defer func() {
		for _, handle := range inherited {
			_ = syscall.CloseHandle(handle)
		}
		if launchErr == nil {
			return
		}
		cleanup := &launchCleanup{gate: make(chan struct{}, 1), job: job, process: process, token: unreleasedToken, status: CleanupStatus{PID: process.ProcessId, Outstanding: true}}
		cleanupContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		status, cleanupErr := cleanup.attempt(cleanupContext, operations.cleanup)
		cancel()
		var outstanding Cleanup
		if !status.Confirmed {
			retainCleanup(cleanup)
			reservationOwned = false
			outstanding = cleanup
		}
		for _, pipe := range pipes {
			_ = pipe.Close()
		}
		launchErr = &LaunchError{Stage: stage, PID: process.ProcessId, CleanupConfirmed: status.Confirmed, Cleanup: outstanding, Err: errors.Join(launchErr, cleanupErr)}
	}()
	jobValue, _, err := createJobProc.Call(0, 0)
	if jobValue == 0 {
		return nil, evidence, nativeError(err)
	}
	job = syscall.Handle(jobValue)
	stage = "configure_job"
	if err := operations.configure(job, limits); err != nil {
		return nil, evidence, err
	}
	stage = "create_pipes"
	for range 3 {
		read, write, err := ownedPipe()
		if err != nil {
			return nil, evidence, err
		}
		pipes = append(pipes, read, write)
	}
	current, err := syscall.GetCurrentProcess()
	if err != nil {
		return nil, evidence, err
	}
	for _, pipe := range []*os.File{pipes[0], pipes[3], pipes[5]} {
		var duplicate syscall.Handle
		if err := syscall.DuplicateHandle(current, syscall.Handle(pipe.Fd()), current, &duplicate, 0, true, syscall.DUPLICATE_SAME_ACCESS); err != nil {
			return nil, evidence, err
		}
		inherited = append(inherited, duplicate)
	}
	stage = "handle_allowlist"
	list := &attributeList{}
	defer list.delete()
	var holds *confinedAttributes
	if confinement == nil {
		err = buildHandleListAttributes(list, inherited)
	} else {
		stage = "confined_attributes"
		holds, err = buildConfinedAttributes(list, job, confinement.sid, inherited, confinement.operations)
	}
	if err != nil {
		return nil, evidence, err
	}
	startup := startupInformation{Attributes: unsafe.Pointer(&list.bytes[0])}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	startup.Flags = syscall.STARTF_USESTDHANDLES | syscall.STARTF_USESHOWWINDOW
	startup.ShowWindow = syscall.SW_HIDE
	startup.StdInput, startup.StdOutput, startup.StdErr = inherited[0], inherited[1], inherited[2]
	application, _ := syscall.UTF16PtrFromString(command.Path)
	var directory *uint16
	if command.Directory != "" {
		directory, _ = syscall.UTF16PtrFromString(command.Directory)
	}
	environment := environmentBlock(command.Environment)
	var environmentPointer *uint16
	if environment != nil {
		environmentPointer = &environment[0]
	}
	// A detached console process uses only our standard pipes. CREATE_NO_WINDOW
	// can still create a conhost process that consumes the Job's process budget.
	flags := uint32(createSuspended | extendedStartupInfo | detachedProcess | syscall.CREATE_UNICODE_ENVIRONMENT)
	stage = "create_suspended"
	if confinement == nil {
		err = syscall.CreateProcess(application, &line[0], nil, nil, true, flags, environmentPointer, directory, &startup.StartupInfo, &process)
		runtime.KeepAlive(list)
		runtime.KeepAlive(inherited)
	} else {
		process, err = confinement.operations.create(job, confinementCreation{application: application, line: line, directory: directory, environment: environmentPointer, flags: flags, startup: startup})
		// The list is deleted as soon as creation has consumed it, and every
		// buffer it points to stays live through that deletion rather than only
		// through the creation call.
		list.delete()
		runtime.KeepAlive(holds)
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrConfinement, err)
		}
	}
	if err != nil {
		return nil, evidence, err
	}
	if operations.afterCreate != nil {
		if err := operations.afterCreate(); err != nil {
			return nil, evidence, err
		}
	}
	// A handle allowlist constrains this child, not concurrent generic launches
	// by the Host. Shorten that inheritance window, but still bound pipe drain.
	for _, handle := range inherited {
		_ = syscall.CloseHandle(handle)
	}
	inherited = nil
	if confinement == nil {
		stage = "assign_job"
		if err := operations.assign(job, process.Process); err != nil {
			return nil, evidence, err
		}
	}
	stage = "verify_membership"
	member, err := operations.member(process.Process, job)
	if err != nil {
		return nil, evidence, err
	}
	if !member {
		return nil, evidence, errors.New("new process is outside its private Job")
	}
	if confinement != nil {
		stage = "verify_token"
		readback, tokenErr := verifyChildToken(process.Process, confinement, confinement.operations)
		// A token this launch could not release travels to the deferred cleanup
		// even when the readback also refused: the handle is still ours.
		unreleasedToken = readback.unreleased
		if tokenErr != nil {
			return nil, evidence, tokenErr
		}
		stage = "verify_child_policy"
		policy, policyErr := verifyChildProcessPolicy(process.Process, confinement.operations)
		if policyErr != nil {
			return nil, evidence, policyErr
		}
		stage = "verify_job_limits"
		if err := confinement.operations.limits(job, limits); err != nil {
			return nil, evidence, fmt.Errorf("%w: %w", ErrConfinement, err)
		}
		evidence = ConfinementEvidence{
			PackageSID: readback.evidence.packageSID, AppContainer: readback.evidence.appContainer, LessPrivilegedAppContainer: readback.evidence.lessPrivileged,
			CapabilityCount: readback.evidence.capabilities, NoChildProcessCreation: policy.restricted, AllowsSecureProcessCreation: policy.allowsSecure,
		}
	}
	parentMember, err := processInJob(current, job)
	if err != nil {
		return nil, evidence, err
	}
	if parentMember {
		return nil, evidence, errors.New("parent unexpectedly belongs to the helper Job")
	}
	if err := ctx.Err(); err != nil {
		return nil, evidence, err
	}
	stage = "resume_thread"
	started := time.Now()
	if err := operations.resume(process.Thread); err != nil {
		if confinement != nil {
			return nil, evidence, fmt.Errorf("%w: %w", ErrConfinement, err)
		}
		return nil, evidence, err
	}
	_ = syscall.CloseHandle(process.Thread)
	process.Thread = 0
	_ = pipes[0].Close()
	_ = pipes[3].Close()
	_ = pipes[5].Close()
	evidence.JobMember = true
	worker = &Worker{
		job: job, process: process.Process, started: started, done: make(chan struct{}), ioDone: make(chan struct{}),
		input: pipes[1], output: pipes[2], errorOutput: pipes[4],
		result: Result{PID: process.ProcessId, MembershipVerified: true, ObservedProcessIDs: []uint32{process.ProcessId},
			Limits: LimitReport{Requested: command.Limits, Enforced: limits, Supported: LimitSupport{true, true, true, true, true, true}, CPUTimeIsPeriodic: true, MemoryIsCommit: true}},
	}
	worker.ioWait.Add(3)
	go worker.readOutput(worker.output, false)
	go worker.readOutput(worker.errorOutput, true)
	go func() {
		defer worker.ioWait.Done()
		written, _ := worker.input.Write(command.Stdin)
		worker.mu.Lock()
		worker.result.Accounting.InputBytes = uint64(written)
		worker.result.InputIncomplete = written != len(command.Stdin)
		worker.mu.Unlock()
		_ = worker.input.Close()
	}()
	go func() { worker.ioWait.Wait(); close(worker.ioDone) }()
	go worker.monitor(ctx)
	return worker, evidence, nil
}

func ownedPipe() (*os.File, *os.File, error) {
	var read, write syscall.Handle
	// os.Pipe marks Windows handles inheritable. Create the originals with
	// nil security attributes so only the explicit child duplicates inherit.
	if err := syscall.CreatePipe(&read, &write, nil, 4096); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(read), "execution-pipe-read"), os.NewFile(uintptr(write), "execution-pipe-write"), nil
}

func (cleanup *launchCleanup) Snapshot() CleanupStatus {
	cleanup.mu.Lock()
	defer cleanup.mu.Unlock()
	return cleanup.status
}

func (cleanup *launchCleanup) Retry(ctx context.Context) (CleanupStatus, error) {
	if ctx == nil {
		return cleanup.Snapshot(), fmt.Errorf("%w: nil cleanup context", ErrInvalidCommand)
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return cleanup.attempt(bounded, cleanupOperations{terminate: syscall.TerminateProcess, wait: syscall.WaitForSingleObject, closeToken: closeChildToken})
}

func (cleanup *launchCleanup) attempt(ctx context.Context, operations cleanupOperations) (CleanupStatus, error) {
	select {
	case cleanup.gate <- struct{}{}:
		defer func() { <-cleanup.gate }()
	case <-ctx.Done():
		return cleanup.Snapshot(), ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return cleanup.Snapshot(), err
	}
	cleanup.mu.Lock()
	if cleanup.status.Confirmed {
		status := cleanup.status
		cleanup.mu.Unlock()
		return status, nil
	}
	cleanup.status.Attempts++
	cleanup.mu.Unlock()
	var failures []error
	if cleanup.process.Process != 0 {
		// A root that is already gone needs no termination, and this cleanup
		// observes that directly before asking. A termination call that is made
		// and then refused keeps its answer: death seen afterwards does not
		// unmake the error the caller already met.
		observed, observeErr := operations.wait(cleanup.process.Process, 0)
		switch {
		case observeErr != nil:
			failures = append(failures, fmt.Errorf("observe the launch root: %w", observeErr))
		case observed != syscall.WAIT_OBJECT_0:
			if err := operations.terminate(cleanup.process.Process, terminationExitCode); err != nil {
				failures = append(failures, err)
			}
		}
		if cleanup.job != 0 {
			if err := callBoolean(terminateJobProc, uintptr(cleanup.job), terminationExitCode); err != nil {
				failures = append(failures, err)
			}
		}
		deadline, _ := ctx.Deadline()
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return cleanup.Snapshot(), errors.Join(append(failures, context.DeadlineExceeded)...)
		}
		milliseconds := uint32(min(int64(5000), max(int64(1), int64((remaining+time.Millisecond-1)/time.Millisecond))))
		event, err := operations.wait(cleanup.process.Process, milliseconds)
		if err != nil {
			return cleanup.Snapshot(), errors.Join(append(failures, fmt.Errorf("failed launch root death unconfirmed: event %d: %w", event, err))...)
		}
		if event != syscall.WAIT_OBJECT_0 {
			return cleanup.Snapshot(), errors.Join(append(failures, fmt.Errorf("failed launch root death unconfirmed: event %d", event))...)
		}
	}
	for cleanup.job != 0 {
		var accounting accountingInformation
		if err := queryJob(cleanup.job, jobBasicAndIOAccounting, unsafe.Pointer(&accounting), unsafe.Sizeof(accounting)); err != nil {
			return cleanup.Snapshot(), errors.Join(append(failures, err)...)
		}
		if accounting.Basic.ActiveProcesses == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return cleanup.Snapshot(), errors.Join(append(failures, ctx.Err())...)
		case <-time.After(5 * time.Millisecond):
		}
	}
	// Only confirmed root death and an empty Job permit release of the original
	// process/thread/job handles and the pre-creation cleanup reservation.
	var closeErrors []error
	for _, handle := range []syscall.Handle{cleanup.process.Thread, cleanup.process.Process, cleanup.job} {
		if handle != 0 {
			closeErrors = append(closeErrors, syscall.CloseHandle(handle))
		}
	}
	cleanup.process.Thread, cleanup.process.Process, cleanup.job = 0, 0, 0
	// A token this host opened is released here too, exactly once. A release
	// failure keeps the obligation outstanding: the handle is still ours, and
	// reporting death without it would abandon an owned resource.
	if cleanup.token != 0 {
		if err := operations.closeToken(cleanup.token); err != nil {
			closeErrors = append(closeErrors, err)
		} else {
			cleanup.token = 0
		}
	}
	cleanup.mu.Lock()
	cleanup.status.Confirmed = cleanup.token == 0
	cleanup.status.Outstanding = cleanup.token != 0
	status := cleanup.status
	cleanup.mu.Unlock()
	if cleanup.retained && status.Confirmed {
		cleanupRegistry.Lock()
		delete(cleanupRegistry.entries, cleanup)
		cleanupRegistry.Unlock()
		cleanup.retained = false
		<-cleanupSlots
	}
	// A confirmed release still answers every cause it met on the way: a
	// termination that failed before the process died anyway, and a close that
	// failed, are both evidence the caller must keep even though the obligation
	// is over.
	return status, errors.Join(append(failures, closeErrors...)...)
}

func (worker *Worker) readOutput(pipe *os.File, stderr bool) {
	defer worker.ioWait.Done()
	buffer := make([]byte, 4096)
	for {
		count, err := pipe.Read(buffer)
		if count > 0 {
			worker.mu.Lock()
			worker.result.Accounting.OutputBytes += uint64(count)
			captured := uint64(len(worker.result.Stdout) + len(worker.result.Stderr))
			remaining := worker.result.Limits.Enforced.OutputBytes - captured
			keep := min(uint64(count), remaining)
			if stderr {
				worker.result.Stderr = append(worker.result.Stderr, buffer[:keep]...)
			} else {
				worker.result.Stdout = append(worker.result.Stdout, buffer[:keep]...)
			}
			overflow := uint64(count) > remaining
			worker.result.OutputTruncated = worker.result.OutputTruncated || overflow
			worker.mu.Unlock()
			if overflow {
				_ = worker.requestStop(StopOutputLimit)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, os.ErrClosed) {
				worker.mu.Lock()
				worker.failure = errors.Join(worker.failure, fmt.Errorf("helper output read: %w", err))
				worker.mu.Unlock()
			}
			return
		}
	}
}

func durationFromTicks(ticks int64) time.Duration {
	if ticks < 0 {
		return 0
	}
	if ticks > math.MaxInt64/100 {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(ticks) * 100 * time.Nanosecond
}

func (worker *Worker) observeLocked() (bool, error) {
	var accounting accountingInformation
	if err := queryJob(worker.job, jobBasicAndIOAccounting, unsafe.Pointer(&accounting), unsafe.Sizeof(accounting)); err != nil {
		return false, err
	}
	var memory extendedLimitInformation
	if err := queryJob(worker.job, jobExtendedLimits, unsafe.Pointer(&memory), unsafe.Sizeof(memory)); err != nil {
		return false, err
	}
	var processes processIDInformation
	if err := queryJob(worker.job, jobProcessIDList, unsafe.Pointer(&processes), unsafe.Sizeof(processes)); err != nil {
		return false, err
	}
	if processes.InList > uint32(len(processes.IDs)) {
		return false, errors.New("Job process list exceeded its bounded buffer")
	}
	currentIDs := make([]uint32, 0, processes.InList)
	for _, process := range processes.IDs[:processes.InList] {
		if process > math.MaxUint32 {
			return false, errors.New("invalid Windows process identifier")
		}
		identifier := uint32(process)
		currentIDs = append(currentIDs, identifier)
		if !slices.Contains(worker.result.ObservedProcessIDs, identifier) {
			if len(worker.result.ObservedProcessIDs) < MaxObservedProcessIDs {
				worker.result.ObservedProcessIDs = append(worker.result.ObservedProcessIDs, identifier)
			} else {
				worker.result.ProcessIDsTruncated = true
			}
		}
	}
	slices.Sort(currentIDs)
	slices.Sort(worker.result.ObservedProcessIDs)
	observedAt := time.Now()
	worker.result.Accounting = Accounting{
		ActiveProcesses: accounting.Basic.ActiveProcesses, TotalProcesses: accounting.Basic.TotalProcesses, TerminatedProcesses: accounting.Basic.TerminatedProcesses,
		ProcessIDs: currentIDs, UserTime: durationFromTicks(accounting.Basic.UserTime), KernelTime: durationFromTicks(accounting.Basic.KernelTime),
		PeakProcessMemoryBytes: uint64(memory.PeakProcessMemory), PeakJobMemoryBytes: uint64(memory.PeakJobMemory),
		ReadBytes: accounting.IO.ReadBytes, WriteBytes: accounting.IO.WriteBytes, OutputBytes: worker.result.Accounting.OutputBytes,
		InputBytes: worker.result.Accounting.InputBytes,
		WallTime:   observedAt.Sub(worker.started), ObservedAt: observedAt,
	}
	event, err := syscall.WaitForSingleObject(worker.process, 0)
	if err != nil {
		return false, err
	}
	if event == syscall.WAIT_OBJECT_0 {
		if err := syscall.GetExitCodeProcess(worker.process, &worker.result.ExitCode); err != nil {
			return false, err
		}
		worker.result.ExitCodeKnown = true
		return accounting.Basic.ActiveProcesses == 0, nil
	}
	if event != syscall.WAIT_TIMEOUT {
		return false, fmt.Errorf("unexpected process wait event %d", event)
	}
	return false, nil
}

func (worker *Worker) monitor(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.NewTimer(worker.result.Limits.Enforced.WallTime)
	defer deadline.Stop()
	contextDone := ctx.Done()
	var firstObservationFailure time.Time
	for {
		worker.mu.Lock()
		stopped, err := worker.observeLocked()
		if stopped {
			worker.result.Stopped = true
			if worker.result.StopReason == "" {
				worker.result.StopReason = StopExited
			}
			worker.mu.Unlock()
			worker.finish()
			return
		}
		if err != nil {
			worker.failure = errors.Join(worker.failure, err)
			if firstObservationFailure.IsZero() {
				firstObservationFailure = time.Now()
			}
		}
		stopFailureExpired := !worker.firstStopFailure.IsZero() && time.Since(worker.firstStopFailure) >= time.Second
		worker.mu.Unlock()
		if stopFailureExpired {
			worker.finish()
			return
		}
		if err != nil {
			_ = worker.requestStop(StopObservation)
			if time.Since(firstObservationFailure) >= time.Second {
				// Closing the private Job is the final containment action. Without
				// the query we retain Stopped=false, even if the root has exited.
				worker.finish()
				return
			}
		}
		select {
		case <-contextDone:
			_ = worker.requestStop(StopContext)
			contextDone = nil
		case <-deadline.C:
			_ = worker.requestStop(StopWallLimit)
		case <-ticker.C:
		}
	}
}

func (worker *Worker) requestStop(reason StopReason) error {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.result.Stopped || worker.job == 0 {
		return worker.failure
	}
	worker.stopRequested = true
	if worker.result.StopReason == "" {
		worker.result.StopReason = reason
	}
	if worker.terminationSent {
		return nil
	}
	if err := callBoolean(terminateJobProc, uintptr(worker.job), terminationExitCode); err != nil {
		worker.failure = errors.Join(worker.failure, err)
		if worker.firstStopFailure.IsZero() {
			worker.firstStopFailure = time.Now()
		}
		return err
	}
	worker.terminationSent = true
	return nil
}

func (worker *Worker) finish() {
	worker.mu.Lock()
	if worker.job != 0 {
		worker.failure = errors.Join(worker.failure, syscall.CloseHandle(worker.job))
		worker.job = 0
	}
	if worker.process != 0 {
		worker.failure = errors.Join(worker.failure, syscall.CloseHandle(worker.process))
		worker.process = 0
	}
	worker.mu.Unlock()
	_ = worker.input.Close()
	// Another Host launcher may have inherited a transient child duplicate.
	// Job death cannot establish EOF for that external writer; it remains outside
	// our termination scope. Bound capture separately and close only our ends.
	worker.mu.Lock()
	stopped := worker.result.Stopped
	worker.mu.Unlock()
	closeCapture := func() {
		worker.mu.Lock()
		worker.result.CaptureIncomplete = true
		worker.failure = errors.Join(worker.failure, ErrCaptureIncomplete)
		worker.mu.Unlock()
		_ = worker.output.Close()
		_ = worker.errorOutput.Close()
	}
	if !stopped {
		closeCapture()
	}
	drainTimer := time.NewTimer(250 * time.Millisecond)
	defer drainTimer.Stop()
	select {
	case <-worker.ioDone:
	case <-drainTimer.C:
		closeCapture()
		<-worker.ioDone
	}
	_ = worker.output.Close()
	_ = worker.errorOutput.Close()
	close(worker.done)
}

func (worker *Worker) resultLocked() Result {
	result := worker.result
	result.Stdout = slices.Clone(result.Stdout)
	result.Stderr = slices.Clone(result.Stderr)
	result.ObservedProcessIDs = slices.Clone(result.ObservedProcessIDs)
	result.Accounting.ProcessIDs = slices.Clone(result.Accounting.ProcessIDs)
	return result
}

func (worker *Worker) Snapshot() (Snapshot, error) {
	worker.mu.Lock()
	defer worker.mu.Unlock()
	if worker.job != 0 {
		if _, err := worker.observeLocked(); err != nil {
			return Snapshot{Result: worker.resultLocked(), StopRequested: worker.stopRequested}, err
		}
	}
	return Snapshot{Result: worker.resultLocked(), StopRequested: worker.stopRequested}, worker.failure
}

func (worker *Worker) Wait(ctx context.Context) (Result, error) {
	if ctx == nil {
		return Result{}, fmt.Errorf("%w: nil context", ErrInvalidCommand)
	}
	select {
	case <-worker.done:
		worker.mu.Lock()
		defer worker.mu.Unlock()
		return worker.resultLocked(), worker.failure
	default:
	}
	select {
	case <-worker.done:
		worker.mu.Lock()
		defer worker.mu.Unlock()
		return worker.resultLocked(), worker.failure
	case <-ctx.Done():
		snapshot, err := worker.Snapshot()
		return snapshot.Result, errors.Join(ctx.Err(), err)
	}
}

// Stop requests termination only of this private Job and waits for observed
// zero active processes. A deadline returns an incomplete observation; it does
// not transfer process ownership or cancel the monitor's cleanup obligation.
func (worker *Worker) Stop(ctx context.Context) (Result, error) {
	if ctx == nil {
		return Result{}, fmt.Errorf("%w: nil context", ErrInvalidCommand)
	}
	if err := worker.requestStop(StopRequested); err != nil {
		snapshot, snapshotErr := worker.Snapshot()
		return snapshot.Result, errors.Join(err, snapshotErr)
	}
	return worker.Wait(ctx)
}
