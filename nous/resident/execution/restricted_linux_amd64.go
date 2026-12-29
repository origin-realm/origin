//go:build linux && !android && amd64

package execution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/origin-realm/origin/nous/resident/execution/internal/linuxworker"
)

func validateLinuxCommand(command LinuxCommand) (LinuxCommand, error) {
	for _, path := range []string{command.Path, command.Launcher, command.ScratchDirectory} {
		if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) || len(path) > MaxDirectoryBytes {
			return command, fmt.Errorf("%w: expected bounded absolute paths", ErrInvalidCommand)
		}
	}
	if len(command.Args) > MaxArguments || len(command.Stdin) > MaxStdinBytes {
		return command, fmt.Errorf("%w: too many arguments or stdin bytes", ErrInvalidCommand)
	}
	argumentBytes := len(command.Path)
	for _, argument := range command.Args {
		argumentBytes += len(argument) + 1
		if argumentBytes > MaxArgumentBytes || strings.ContainsRune(argument, 0) {
			return command, fmt.Errorf("%w: invalid or oversized argument", ErrInvalidCommand)
		}
	}
	limits := &command.Limits
	if limits.WallTime == 0 {
		limits.WallTime = 5 * time.Second
	}
	if limits.CPUSeconds == 0 {
		limits.CPUSeconds = 1
	}
	if limits.AddressSpaceBytes == 0 {
		limits.AddressSpaceBytes = 128 << 20
	}
	if limits.OutputBytes == 0 {
		limits.OutputBytes = 4 << 10
	}
	if limits.WallTime < 0 || limits.WallTime > 30*time.Second || limits.CPUSeconds > 5 ||
		limits.AddressSpaceBytes < 16<<20 || limits.AddressSpaceBytes > 512<<20 || limits.OutputBytes > 1<<20 {
		return command, fmt.Errorf("%w: unrepresentable Linux worker limits", ErrInvalidCommand)
	}
	command.Args = slices.Clone(command.Args)
	command.Stdin = slices.Clone(command.Stdin)
	return command, nil
}

func runLinuxRestricted(ctx context.Context, requested LinuxCommand) (LinuxResult, error) {
	if ctx == nil {
		return LinuxResult{}, fmt.Errorf("%w: nil context", ErrInvalidCommand)
	}
	command, err := validateLinuxCommand(requested)
	if err != nil {
		return LinuxResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return LinuxResult{}, err
	}
	if os.Geteuid() == 0 || os.Getuid() != os.Geteuid() || os.Getgid() != os.Getegid() {
		return LinuxResult{}, fmt.Errorf("%w: requires an ordinary unprivileged account", ErrConfinement)
	}
	image, err := os.OpenFile(command.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return LinuxResult{}, fmt.Errorf("%w: open worker image: %w", ErrConfinement, err)
	}
	defer image.Close()
	info, err := image.Stat()
	if err != nil {
		return LinuxResult{}, fmt.Errorf("%w: stat worker image: %w", ErrConfinement, err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > linuxworker.MaxImageBytes {
		return LinuxResult{}, fmt.Errorf("%w: expected a bounded regular worker image", ErrConfinement)
	}
	scratch, err := filepath.EvalSymlinks(command.ScratchDirectory)
	if err != nil || scratch == "/" {
		return LinuxResult{}, fmt.Errorf("%w: scratch must resolve to a dedicated directory", ErrConfinement)
	}
	namespaces, err := linuxworker.NamespaceIDs()
	if err != nil {
		return LinuxResult{}, fmt.Errorf("%w: observe parent namespaces: %w", ErrConfinement, err)
	}
	readStatus, writeStatus, err := os.Pipe()
	if err != nil {
		return LinuxResult{}, fmt.Errorf("%w: create launch-observation pipe: %w", ErrConfinement, err)
	}
	defer readStatus.Close()
	defer writeStatus.Close()

	started := time.Now()
	hostBounds := LinuxHostBounds{WallTime: command.Limits.WallTime, OutputBytes: command.Limits.OutputBytes}
	wall, cancelWall := context.WithTimeout(ctx, hostBounds.WallTime)
	defer cancelWall()
	lifetime, cancel := context.WithCancel(wall)
	defer cancel()
	arguments := []string{scratch, strconv.FormatUint(command.Limits.CPUSeconds, 10), strconv.FormatUint(command.Limits.AddressSpaceBytes, 10)}
	arguments = append(arguments, namespaces...)
	arguments = append(arguments, command.Args...)
	cmd := exec.CommandContext(lifetime, command.Launcher, arguments...)
	cmd.Env = []string{"GOMAXPROCS=2"}
	cmd.ExtraFiles = []*os.File{image, writeStatus}
	cmd.Stdin = bytes.NewReader(command.Stdin)
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWNS | syscall.CLONE_NEWNET | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		Pdeathsig:   syscall.SIGKILL,
	}
	capture := &linuxCapture{remaining: hostBounds.OutputBytes, cancel: cancel}
	cmd.Stdout = linuxOutput{capture: capture, destination: &capture.stdout}
	cmd.Stderr = linuxOutput{capture: capture, destination: &capture.stderr}
	cmd.Cancel = func() error {
		if err := cmd.Process.Kill(); err != nil {
			return err
		}
		capture.mu.Lock()
		defer capture.mu.Unlock()
		switch {
		case capture.truncated:
			capture.reason = StopOutputLimit
		case ctx.Err() != nil:
			capture.reason = StopContext
		default:
			capture.reason = StopWallLimit
		}
		return nil
	}
	// Linux binds the parent-death signal to the creating thread, not the
	// process. Keep that thread until the synchronous operation has reaped.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Start(); err != nil {
		return LinuxResult{}, fmt.Errorf("%w: create namespaced worker: %w", ErrConfinement, err)
	}
	_ = writeStatus.Close()
	_ = image.Close()
	waitErr := cmd.Wait()
	result := LinuxResult{HostBounds: hostBounds, Stopped: cmd.ProcessState != nil, ExitCode: -1, StopReason: capture.reason, WallTime: time.Since(started),
		OutputTruncated: capture.truncated, Stdout: capture.stdout.Bytes(), Stderr: capture.stderr.Bytes()}
	if result.StopReason == "" {
		result.StopReason = StopExited
	}
	if result.Stopped {
		result.ExitCode = cmd.ProcessState.ExitCode()
		if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			result.Signal = int(status.Signal())
		}
	}
	if capture.truncated {
		result.StopReason = StopOutputLimit
	}
	observation, err := linuxLaunchObservation(readStatus, command.Limits)
	if err != nil {
		return result, errors.Join(fmt.Errorf("%w: %w", ErrConfinement, err), ctx.Err())
	}
	result.Observation = observation
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		return result, ErrCaptureIncomplete
	}
	if result.StopReason == StopContext {
		return result, ctx.Err()
	}
	var exit *exec.ExitError
	if waitErr != nil && !errors.Is(waitErr, context.DeadlineExceeded) && !errors.Is(waitErr, context.Canceled) && !errors.As(waitErr, &exit) {
		return result, waitErr
	}
	return result, nil
}

func linuxLaunchObservation(pipe io.Reader, limits LinuxLimits) (LinuxObservation, error) {
	decoder := json.NewDecoder(io.LimitReader(pipe, linuxworker.StatusBytes))
	var status linuxworker.Status
	if err := decoder.Decode(&status); err != nil {
		return LinuxObservation{}, fmt.Errorf("missing launch readback: %w", err)
	}
	if status.Error != "" {
		return LinuxObservation{}, errors.New(status.Error)
	}
	if !status.Verified || status.CPUSeconds != limits.CPUSeconds || status.AddressSpaceBytes != limits.AddressSpaceBytes {
		return LinuxObservation{}, errors.New("actual launch limits did not match")
	}
	var followup linuxworker.Status
	if err := decoder.Decode(&followup); !errors.Is(err, io.EOF) {
		if err == nil && followup.Error != "" {
			return LinuxObservation{}, errors.New(followup.Error)
		}
		return LinuxObservation{}, errors.New("unexpected data after launch readback")
	}
	return LinuxObservation{Verified: true, CPUSeconds: status.CPUSeconds, AddressSpaceBytes: status.AddressSpaceBytes}, nil
}

type linuxCapture struct {
	mu        sync.Mutex
	remaining uint64
	truncated bool
	reason    StopReason
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	cancel    context.CancelFunc
}

type linuxOutput struct {
	capture     *linuxCapture
	destination *bytes.Buffer
}

func (writer linuxOutput) Write(data []byte) (int, error) {
	capture := writer.capture
	capture.mu.Lock()
	defer capture.mu.Unlock()
	retained := min(uint64(len(data)), capture.remaining)
	_, _ = writer.destination.Write(data[:retained])
	capture.remaining -= retained
	if retained != uint64(len(data)) && !capture.truncated {
		capture.truncated = true
		capture.cancel()
	}
	return len(data), nil
}
