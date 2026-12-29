package localmodel

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	startupLimit         = 90 * time.Second
	jobMemoryLimit       = 4_000_000_000
	killOnClose          = 0x2000
	limitJobMemory       = 0x0200
	limitActiveProcesses = 0x0008
)

var (
	managedProcess    atomic.Bool
	createJob         = kernel32.NewProc("CreateJobObjectW")
	setJobInfo        = kernel32.NewProc("SetInformationJobObject")
	initAttrs         = kernel32.NewProc("InitializeProcThreadAttributeList")
	updateAttr        = kernel32.NewProc("UpdateProcThreadAttribute")
	deleteAttrs       = kernel32.NewProc("DeleteProcThreadAttributeList")
	windowsDir        = kernel32.NewProc("GetSystemWindowsDirectoryW")
	queryImagePath    = kernel32.NewProc("QueryFullProcessImageNameW")
	resumeThread      = kernel32.NewProc("ResumeThread")
	errProcess        = errors.New("Windows could not create the local model process; check llama-server.exe, runtime libraries, and system compatibility")
	errImageBinding   = errors.New("Could not confirm that Windows loaded the selected llama-server.exe; process not started")
	errResumeEngine   = errors.New("Windows could not start the verified local model process")
	errJob            = errors.New("Could not create a single-process, 4 GB Windows job for the local model; process not started")
	errEarlyExit      = errors.New("Local model process exited early; check the llama-server version, CPU support, and 4 GB memory limit")
	errStartupTimeout = errors.New("Local model was not ready within 90 seconds; check the weights and local resources")
)

// Start launches a user-selected Windows engine in its own job. The context
// bounds startup only; after success the caller owns the service until Close.
func Start(ctx context.Context, executable, weights, cacheDir string) (*Service, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	pair, err := SelectPair(executable, weights)
	if err != nil {
		return nil, err
	}
	defer pair.Close()
	return pair.Start(ctx, cacheDir)
}

// Start consumes the pinned pair exactly once. It neither reopens a supplied
// selection nor transfers the pins to any process other than its own service.
func (p *Pair) Start(ctx context.Context, cacheDir string) (*Service, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, startupLimit, errStartupTimeout)
	defer cancel()
	exe, model := p.take()
	if exe == nil {
		return nil, errors.New("Select a new local model pair")
	}
	var cache *pinnedPath
	ownsProcess := false
	stopUnconfirmed := false
	defer func() {
		if !ownsProcess {
			model.close()
			exe.close()
			if cache != nil {
				cache.close()
			}
		}
	}()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if !managedProcess.CompareAndSwap(false, true) {
		return nil, errors.New("A local model process is already starting or running; stop it first")
	}
	defer func() {
		if !ownsProcess && !stopUnconfirmed {
			managedProcess.Store(false)
		}
	}()

	var err error
	cache, err = pinPath(cacheDir, true, errCache)
	if err != nil {
		return nil, err
	}
	alias, err := weightAlias(ctx, p.name, model)
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		return nil, err
	}
	port, err := availablePort()
	if err != nil {
		return nil, err
	}
	env, err := engineEnvironment(cache.path)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	job, process, err := launchInJob(ctx, exe, engineArgs(model.path, alias, port), cache.path, env)
	if err != nil {
		stopUnconfirmed = errors.Is(err, ErrStopUnconfirmed)
		return nil, err
	}
	ownsProcess = true
	service := &Service{
		port: port, pid: int(process.ProcessId), model: alias,
		shutdown: func() error {
			err := stopProcess(job, process.Process)
			cache.close()
			model.close()
			exe.close()
			if err == nil {
				managedProcess.Store(false)
			}
			return err
		},
	}
	if err := awaitEngine(ctx, service, process.Process); err != nil {
		return nil, errors.Join(err, service.Close())
	}
	return service, nil
}

func availablePort() (int, error) {
	listener, err := net.Listen("tcp4", loopback+":0")
	if err != nil {
		return 0, errors.New("No available local model port")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	if !validPort(port) {
		return 0, errPort
	}
	// llama-server cannot inherit a prebound socket. awaitEngine must reject
	// a listener that wins the race after this socket has been released.
	return port, nil
}

func engineArgs(weights, alias string, port int) []string {
	return []string{
		"--model", weights, "--host", loopback, "--port", strconv.Itoa(port), "--alias", alias,
		"--threads", "2", "--threads-batch", "2", "--device", "none", "--n-gpu-layers", "0",
		"--ctx-size", "2048", "--parallel", "1", "--batch-size", "256", "--ubatch-size", "64",
		"--jinja", "--reasoning", "off", "--load-mode", "none", "--no-ui", "--no-slots", "--no-cache-prompt",
	}
}

func engineEnvironment(cache string) ([]uint16, error) {
	systemRoot := systemWindowsPath()
	if systemRoot == "" {
		return nil, errors.New("Could not determine the local Windows system directory")
	}
	// Explicit allowlist: no caller environment, proxy, identity, or credential.
	// Win32 expects a case-insensitively sorted, double-NUL-terminated block.
	return utf16.Encode([]rune(strings.Join([]string{
		"APPDATA=" + cache,
		"CUDA_CACHE_PATH=" + cache,
		"CUDA_VISIBLE_DEVICES=-1",
		"HOME=" + cache,
		"LLAMA_CACHE=" + cache,
		"LOCALAPPDATA=" + cache,
		"SystemRoot=" + systemRoot,
		"TEMP=" + cache,
		"TMP=" + cache,
		"USERPROFILE=" + cache,
		"WINDIR=" + systemRoot,
	}, "\x00") + "\x00\x00")), nil
}

func systemWindowsPath() string {
	var path [1024]uint16
	n, _, _ := windowsDir.Call(uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) {
		return ""
	}
	return syscall.UTF16ToString(path[:n])
}

func newJob() (syscall.Handle, error) {
	handle, _, _ := createJob.Call(0, 0) // anonymous, non-inheritable
	if handle == 0 {
		return 0, errJob
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION has different SIZE_T and padding
	// on 32-bit Windows. Only set LimitFlags, ActiveProcessLimit, JobMemoryLimit.
	limits := make([]byte, 144)
	const flags = killOnClose | limitJobMemory | limitActiveProcesses
	binary.LittleEndian.PutUint32(limits[16:20], flags)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		limits = limits[:112]
		binary.LittleEndian.PutUint32(limits[28:32], 1)
		binary.LittleEndian.PutUint32(limits[100:104], jobMemoryLimit)
	} else {
		binary.LittleEndian.PutUint32(limits[40:44], 1)
		binary.LittleEndian.PutUint64(limits[120:128], jobMemoryLimit)
	}
	const extendedLimitInfo = 9
	ok, _, _ := setJobInfo.Call(handle, extendedLimitInfo, uintptr(unsafe.Pointer(&limits[0])), uintptr(len(limits)))
	if ok == 0 {
		syscall.CloseHandle(syscall.Handle(handle))
		return 0, errJob
	}
	return syscall.Handle(handle), nil
}

func launchInJob(ctx context.Context, executable *pinnedPath, args []string, cwd string, environment []uint16) (syscall.Handle, syscall.ProcessInformation, error) {
	var empty syscall.ProcessInformation
	image := executable.nativePath()
	if image == "" || !executable.driveStillBound() {
		return 0, empty, errImageBinding
	}
	job, err := newJob()
	if err != nil {
		return 0, empty, err
	}
	// The Windows PE activation loader needs a DOS drive-letter path for some
	// executables (notably MSVC-built llama-server). Keep the volume-GUID
	// handles pinned and check the kernel's actual image before resuming.
	info, err := createEngineProcess(job, executable.dos, args, cwd, environment)
	if err != nil {
		syscall.CloseHandle(job)
		return 0, empty, err
	}
	defer syscall.CloseHandle(info.Thread)
	if !matchingImage(info.Process, image) || !executable.driveStillBound() {
		return 0, empty, errors.Join(errImageBinding, stopProcess(job, info.Process))
	}
	if ctx.Err() != nil {
		return 0, empty, errors.Join(context.Cause(ctx), stopProcess(job, info.Process))
	}
	previous, _, resumeErr := resumeThread.Call(uintptr(info.Thread))
	if uint32(previous) != 1 {
		return 0, empty, errors.Join(processWindowsError(errResumeEngine, resumeErr), stopProcess(job, info.Process))
	}
	info.Thread = 0 // closed by the deferred call; only the process remains owned.
	return job, info, nil
}

func matchingImage(process syscall.Handle, expected string) bool {
	var actual [32768]uint16
	size := uint32(len(actual))
	const processNameNative = 1
	ok, _, _ := queryImagePath.Call(uintptr(process), processNameNative, uintptr(unsafe.Pointer(&actual[0])), uintptr(unsafe.Pointer(&size)))
	return ok != 0 && size < uint32(len(actual)) && strings.EqualFold(syscall.UTF16ToString(actual[:size]), expected)
}

func processWindowsError(message, cause error) error {
	var code syscall.Errno
	if errors.As(cause, &code) && code != 0 {
		return fmt.Errorf("%w (Windows error %d)", message, uintptr(code))
	}
	return message
}

func createEngineProcess(job syscall.Handle, executable string, args []string, cwd string, environment []uint16) (syscall.ProcessInformation, error) {
	var info syscall.ProcessInformation
	app, appErr := syscall.UTF16PtrFromString(executable)
	dir, dirErr := syscall.UTF16PtrFromString(cwd)
	quoted := []string{syscall.EscapeArg(executable)}
	for _, arg := range args {
		quoted = append(quoted, syscall.EscapeArg(arg))
	}
	command, commandErr := syscall.UTF16FromString(strings.Join(quoted, " "))
	if appErr != nil || dirErr != nil || commandErr != nil {
		return info, errProcess
	}

	// Windows 10+: assign the job at creation, with no interval in which a
	// process could execute or survive a parent crash outside the job.
	var size uintptr
	initAttrs.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 || size > 64<<10 {
		return info, errJob
	}
	data := make([]byte, size)
	attr := unsafe.Pointer(&data[0])
	ok, _, attrErr := initAttrs.Call(uintptr(attr), 1, 0, uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return info, processWindowsError(errJob, attrErr)
	}
	var pinned runtime.Pinner
	pinned.Pin(&job)
	defer pinned.Unpin()
	defer func() {
		deleteAttrs.Call(uintptr(attr))
		runtime.KeepAlive(data)
	}()
	const jobListAttribute = 0x0002000d // PROC_THREAD_ATTRIBUTE_JOB_LIST
	ok, _, attrErr = updateAttr.Call(uintptr(attr), 0, jobListAttribute, uintptr(unsafe.Pointer(&job)), unsafe.Sizeof(job), 0, 0)
	if ok == 0 {
		return info, processWindowsError(errJob, attrErr)
	}
	options := struct {
		syscall.StartupInfo
		list unsafe.Pointer
	}{list: attr}
	options.Cb = uint32(unsafe.Sizeof(options))
	options.Flags = syscall.STARTF_USESHOWWINDOW
	options.ShowWindow = syscall.SW_HIDE
	const (
		noWindow        = 0x08000000
		extendedInfo    = 0x00080000
		createSuspended = 0x00000004
	)
	err := syscall.CreateProcess(app, &command[0], nil, nil, false,
		noWindow|extendedInfo|createSuspended|syscall.CREATE_UNICODE_ENVIRONMENT, &environment[0], dir, &options.StartupInfo, &info)
	if err != nil {
		return info, processWindowsError(errProcess, err)
	}
	return info, nil
}

func awaitEngine(ctx context.Context, service *Service, process syscall.Handle) error {
	tick := time.NewTicker(125 * time.Millisecond)
	defer tick.Stop()
	dial := ownedDial(service.port, service.pid)
	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		state, err := syscall.WaitForSingleObject(process, 0)
		if err == nil && state == syscall.WAIT_OBJECT_0 {
			var exitCode uint32
			if syscall.GetExitCodeProcess(process, &exitCode) == nil {
				return fmt.Errorf("%w (exit code 0x%08X)", errEarlyExit, exitCode)
			}
		}
		if err != nil || state != syscall.WAIT_TIMEOUT {
			return errEarlyExit
		}
		switch err := CheckOwner(service.port, service.pid); err {
		case nil:
			body, err := getLocalJSON(ctx, service.port, "/health", dial)
			var health struct{ Status string }
			if err == nil && json.Unmarshal(body, &health) == nil && health.Status == "ok" {
				names, err := probe(ctx, service.port, dial)
				if err == nil && slices.Contains(names, service.model) {
					if ctx.Err() != nil {
						return context.Cause(ctx)
					}
					return CheckOwner(service.port, service.pid)
				}
			}
		case errNoListener:
			// The process is still starting.
		default:
			return err
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-tick.C:
		}
	}
}

func stopProcess(job, process syscall.Handle) error {
	syscall.CloseHandle(job)
	state, waitErr := syscall.WaitForSingleObject(process, 5_000)
	syscall.CloseHandle(process)
	if waitErr != nil || state != syscall.WAIT_OBJECT_0 {
		return ErrStopUnconfirmed
	}
	return nil
}
