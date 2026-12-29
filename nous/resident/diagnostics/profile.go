package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	MaxProfileDuration = 5 * time.Minute
	MaxProfileBytes    = 32 * 1024 * 1024
)

var (
	ErrCaptureActive        = errors.New("a diagnostics profile capture is already active")
	ErrProfileOutputLimit   = errors.New("diagnostics profile output limit reached")
	errProfileDurationLimit = errors.New("diagnostics collection duration limit reached")
	profileLease            = make(chan struct{}, 1)
)

type ProfileKind string

const (
	ProfileCPU         ProfileKind = "cpu"
	ProfileAllocations ProfileKind = "allocations"
	ProfileHeap        ProfileKind = "heap"
	ProfileTrace       ProfileKind = "trace"
)

type ProfileState string

const (
	ProfileCompleted ProfileState = "completed"
	ProfileTruncated ProfileState = "truncated"
	ProfileDisabled  ProfileState = "disabled"
	ProfileFailed    ProfileState = "failed"
)

type ProfileStopReason string

const (
	ProfileWorkloadReturned ProfileStopReason = "workload-returned"
	ProfileDurationLimit    ProfileStopReason = "duration-limit"
	ProfileCancelled        ProfileStopReason = "cancelled"
	ProfileOutputLimit      ProfileStopReason = "output-limit"
	ProfileCollectorError   ProfileStopReason = "collector-error"
	ProfileNotStarted       ProfileStopReason = "not-started"
)

type ProfileConfig struct {
	Kind        ProfileKind
	Path        string
	MaxDuration time.Duration
	MaxBytes    int64
}

// ProfileReport distinguishes a bounded observation from a stopped workload.
// OutputComplete describes stream finalization, not completeness of the workload
// or exclusivity of process-wide samples. A time-limited CPU/trace file can be
// finalized and usable while Truncated is true. A byte-limited file is incomplete.
// ProfileCancelled includes caller deadlines; ProfileDurationLimit identifies
// only the collector's own timeout, even if the caller expires later.
// WorkloadReturnedBeforeStop records what the watcher saw when it requested
// the stop. It can be true even on a duration limit if the watcher ran late.
type ProfileReport struct {
	Version                    uint16            `json:"version"`
	Kind                       ProfileKind       `json:"kind"`
	Path                       string            `json:"path"`
	Scope                      string            `json:"scope"`
	State                      ProfileState      `json:"state"`
	StopReason                 ProfileStopReason `json:"stop_reason"`
	MaxDuration                time.Duration     `json:"max_duration_ns"`
	MaxBytes                   int64             `json:"max_bytes"`
	Bytes                      int64             `json:"bytes"`
	StartedAt                  time.Time         `json:"started_at"`
	StopRequestedAt            time.Time         `json:"stop_requested_at"`
	StoppedAt                  time.Time         `json:"stopped_at"`
	WorkloadReturnedAt         time.Time         `json:"workload_returned_at"`
	WorkloadReturned           bool              `json:"workload_returned"`
	WorkloadReturnedBeforeStop bool              `json:"workload_returned_before_stop"`
	OutputComplete             bool              `json:"output_complete"`
	Truncated                  bool              `json:"truncated"`
	CollectionError            string            `json:"collection_error,omitempty"`
	WorkloadError              string            `json:"workload_error,omitempty"`
}

// Capture calls run synchronously with the caller's context unchanged. Collector
// duration and output limits never cancel that business context. The callback
// must eventually return; Capture neither detaches nor kills a workload.
// The package lease is held until run returns and the output is closed, even if
// the collection window ends earlier. Recursive Capture therefore refuses.
//
// CPU and trace stop requests have a separate bounded watcher. Runtime shutdown
// and file finalization are observed, not promised to take zero time. Allocation
// and heap captures are end-of-window process-wide sampled snapshots; allocation
// samples are cumulative, and heap requests one GC before in-use sampling. They
// do not isolate allocations made by run, reset runtime sampling, or alter its
// sample rate. An expired window skips a not-yet-started snapshot. A snapshot
// already inside runtime GC/profile serialization cannot be preempted, but its
// output checks cancellation and always respects the byte limit.
//
// All callers using process-global runtime profiling must coordinate externally
// with this API; the lease excludes other Capture calls, not unrelated direct
// runtime/pprof users. Existing CPU/trace collectors are never stopped on a failed
// start. Path must name a new file in an existing directory. No file is replaced.
func Capture(ctx context.Context, config ProfileConfig, run func(context.Context) error) (ProfileReport, error) {
	return captureProfile(ctx, config, run, collectProfile)
}

type profileCollector func(context.Context, context.CancelFunc, ProfileKind, *profileWriter, <-chan struct{}) collectionResult

func captureProfile(ctx context.Context, config ProfileConfig, run func(context.Context) error, collect profileCollector) (ProfileReport, error) {
	report := ProfileReport{Version: Version, Kind: config.Kind, State: ProfileDisabled,
		StopReason: ProfileNotStarted, MaxDuration: config.MaxDuration, MaxBytes: config.MaxBytes}
	if err := validateProfileConfig(ctx, config, run); err != nil {
		report.CollectionError = boundedErrorText(err)
		return report, err
	}
	absolutePath, err := filepath.Abs(config.Path)
	if err != nil {
		report.CollectionError = boundedErrorText(err)
		return report, err
	}
	report.Path = absolutePath
	report.Scope = profileScope(config.Kind)
	select {
	case profileLease <- struct{}{}:
		defer func() { <-profileLease }()
	default:
		report.CollectionError = ErrCaptureActive.Error()
		return report, ErrCaptureActive
	}
	if err := profileContextFailure(ctx); err != nil {
		report.CollectionError = boundedErrorText(err)
		return report, err
	}
	if trace.IsEnabled() {
		err := errors.New("an external runtime trace is active")
		report.CollectionError = err.Error()
		return report, err
	}
	file, err := os.OpenFile(absolutePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		report.CollectionError = boundedErrorText(err)
		return report, err
	}
	defer file.Close()
	collectionContext, cancel := context.WithTimeoutCause(ctx, config.MaxDuration, errProfileDurationLimit)
	defer cancel()
	var writeContext context.Context
	if config.Kind == ProfileAllocations || config.Kind == ProfileHeap {
		writeContext = collectionContext
	}
	output := newProfileWriter(file, config.MaxBytes, writeContext)
	report.StartedAt = time.Now()
	switch config.Kind {
	case ProfileCPU:
		err = pprof.StartCPUProfile(output)
	case ProfileTrace:
		err = trace.Start(output)
	}
	if err != nil {
		report.CollectionError = boundedErrorText(err)
		return report, err
	}
	workloadDone := make(chan struct{})
	collected := make(chan collectionResult, 1)
	go func() {
		collected <- collect(collectionContext, cancel, config.Kind, output, workloadDone)
	}()
	var finishOnce sync.Once
	finishWorkload := func() { finishOnce.Do(func() { close(workloadDone) }) }
	var result collectionResult
	var collectOnce sync.Once
	finishCollection := func() { collectOnce.Do(func() { result = <-collected }) }
	// A callback panic still stops our collector and releases our lease before
	// propagating to its caller. No abandoned callback goroutine remains behind.
	defer func() {
		finishWorkload()
		finishCollection()
	}()
	workloadError := run(ctx)
	report.WorkloadReturned = true
	report.WorkloadReturnedAt = time.Now()
	finishWorkload()
	finishCollection()
	syncError := file.Sync()
	closeError := file.Close()
	writerBytes, writerError := output.status()
	collectionError := errors.Join(result.err, writerError, syncError, closeError)
	report.Bytes = writerBytes
	report.StopRequestedAt = result.requestedAt
	report.StoppedAt = result.stoppedAt
	report.StopReason = result.reason
	report.WorkloadReturnedBeforeStop = result.workloadReturned
	report.OutputComplete = result.outputComplete && writerError == nil && syncError == nil && closeError == nil
	report.Truncated = result.reason == ProfileDurationLimit || result.reason == ProfileCancelled || result.reason == ProfileOutputLimit
	switch {
	case result.disabled:
		report.State = ProfileDisabled
	case report.Truncated:
		report.State = ProfileTruncated
	case collectionError != nil:
		report.State = ProfileFailed
	default:
		report.State = ProfileCompleted
	}
	report.CollectionError = boundedErrorText(collectionError)
	report.WorkloadError = boundedErrorText(workloadError)
	return report, errors.Join(workloadError, collectionError)
}

type collectionResult struct {
	requestedAt      time.Time
	stoppedAt        time.Time
	reason           ProfileStopReason
	workloadReturned bool
	outputComplete   bool
	disabled         bool
	err              error
}

func collectProfile(ctx context.Context, cancel context.CancelFunc, kind ProfileKind, output *profileWriter, workloadDone <-chan struct{}) collectionResult {
	select {
	case <-workloadDone:
	case <-ctx.Done():
	case <-output.failed:
	}
	result := collectionResult{requestedAt: time.Now(), reason: ProfileWorkloadReturned}
	select {
	case <-workloadDone:
		result.workloadReturned = true
	default:
	}
	_, writerError := output.status()
	switch {
	case writerError != nil:
		result.reason = profileErrorReason(writerError)
		result.err = writerError
	case ctx.Err() != nil:
		result.err = profileContextFailure(ctx)
		result.reason = profileErrorReason(result.err)
	}
	if result.reason != ProfileWorkloadReturned {
		cancel()
	}
	switch kind {
	case ProfileCPU:
		pprof.StopCPUProfile()
		result.outputComplete = true
	case ProfileTrace:
		trace.Stop()
		result.outputComplete = true
	case ProfileAllocations, ProfileHeap:
		if result.reason != ProfileWorkloadReturned {
			result.disabled = true
			break
		}
		name := "allocs"
		if kind == ProfileHeap {
			runtime.GC()
			name = "heap"
		}
		if err := profileContextFailure(ctx); err != nil {
			result.err = err
			result.reason = profileErrorReason(err)
			result.disabled = true
			break
		}
		result.err = pprof.Lookup(name).WriteTo(output, 0)
		result.outputComplete = result.err == nil
	}
	_, writerError = output.status()
	if writerError != nil {
		result.err = errors.Join(result.err, writerError)
		result.reason = profileErrorReason(writerError)
		result.outputComplete = false
		cancel()
	} else if result.err != nil && result.reason == ProfileWorkloadReturned {
		result.reason = profileErrorReason(result.err)
	}
	result.stoppedAt = time.Now()
	return result
}

func validateProfileConfig(ctx context.Context, config ProfileConfig, run func(context.Context) error) error {
	if ctx == nil || run == nil {
		return errors.New("profile capture requires a context and workload")
	}
	if config.Kind != ProfileCPU && config.Kind != ProfileAllocations && config.Kind != ProfileHeap && config.Kind != ProfileTrace {
		return fmt.Errorf("unsupported diagnostic profile kind %q", config.Kind)
	}
	if config.Path == "" || config.MaxDuration <= 0 || config.MaxDuration > MaxProfileDuration || config.MaxBytes < 1 || config.MaxBytes > MaxProfileBytes {
		return errors.New("diagnostic profile configuration is outside fixed bounds")
	}
	return nil
}

func profileErrorReason(err error) ProfileStopReason {
	var contextError *profileContextError
	if errors.As(err, &contextError) {
		return contextError.reason
	}
	switch {
	case errors.Is(err, ErrProfileOutputLimit):
		return ProfileOutputLimit
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return ProfileCancelled
	default:
		return ProfileCollectorError
	}
}

type profileContextError struct {
	reason ProfileStopReason
	err    error
}

func (failure *profileContextError) Error() string { return failure.err.Error() }
func (failure *profileContextError) Unwrap() error { return failure.err }

func profileContextFailure(ctx context.Context) error {
	failure := ctx.Err()
	if failure == nil {
		return nil
	}
	// Cause is fixed by the first cancellation. Rechecking the caller after a
	// slow workload returns could wrongly relabel an earlier collector timeout.
	cause := context.Cause(ctx)
	reason := ProfileCancelled
	if cause == errProfileDurationLimit {
		reason = ProfileDurationLimit
	}
	if cause != nil && cause != failure {
		failure = errors.Join(failure, cause)
	}
	// Preserve origin outside the error chain: a caller's cause may itself wrap
	// a diagnostic error without making that diagnostic budget the stopping source.
	return &profileContextError{reason: reason, err: failure}
}

func profileScope(kind ProfileKind) string {
	switch kind {
	case ProfileCPU:
		return "process-wide sampled CPU during collection window"
	case ProfileAllocations:
		return "process-wide cumulative sampled allocations; no per-workload reset"
	case ProfileHeap:
		return "process-wide sampled in-use heap after a requested GC"
	case ProfileTrace:
		return "process-wide runtime trace during collection window"
	default:
		return ""
	}
}

type profileWriter struct {
	mu      sync.Mutex
	writer  io.Writer
	context context.Context
	limit   int64
	written int64
	err     error
	failed  chan struct{}
}

func newProfileWriter(writer io.Writer, limit int64, ctx context.Context) *profileWriter {
	return &profileWriter{writer: writer, context: ctx, limit: limit, failed: make(chan struct{})}
}

func (output *profileWriter) Write(data []byte) (int, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	if output.err != nil {
		return 0, output.err
	}
	if output.context != nil {
		if err := profileContextFailure(output.context); err != nil {
			output.fail(err)
			return 0, output.err
		}
	}
	remaining := output.limit - output.written
	truncated := int64(len(data)) > remaining
	if truncated {
		data = data[:int(remaining)]
	}
	written, err := output.writer.Write(data)
	output.written += int64(written)
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil && truncated {
		err = ErrProfileOutputLimit
	}
	if err != nil {
		output.fail(err)
	}
	return written, err
}

func (output *profileWriter) fail(err error) {
	if output.err == nil {
		output.err = err
		close(output.failed)
	}
}

func (output *profileWriter) status() (int64, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.written, output.err
}

func boundedErrorText(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 512 {
		text = text[:512]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		text += "..."
	}
	return text
}
