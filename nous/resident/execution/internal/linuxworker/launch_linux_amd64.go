//go:build linux && !android && amd64

// Package linuxworker is the trusted, separately built Linux worker launcher.
package linuxworker

import (
	"debug/elf"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"
)

const (
	MaxImageBytes = 16 << 20
	StatusBytes   = 2048
	guestPath     = "/worker"
)

var namespaceNames = [...]string{"user", "pid", "mnt", "net", "ipc", "uts"}

type Status struct {
	Verified          bool   `json:"verified,omitempty"`
	CPUSeconds        uint64 `json:"cpu_seconds,omitempty"`
	AddressSpaceBytes uint64 `json:"address_space_bytes,omitempty"`
	Error             string `json:"error,omitempty"`
}

func NamespaceIDs() ([]string, error) {
	ids := make([]string, 0, len(namespaceNames))
	for _, name := range namespaceNames {
		id, err := os.Readlink("/proc/self/ns/" + name)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// Launch is called only by the packaged launcher. The parent must provide the
// single image on fd 3, a launch status pipe on fd 4 and its namespace IDs.
func Launch(args []string) int {
	runtime.LockOSThread()
	// All thread-local policy is installed on the thread that calls execve.
	// Successful exec replaces the launcher and discards its other threads.
	syscall.CloseOnExec(4)
	status := os.NewFile(4, "execution status")
	if status == nil {
		return 125
	}
	defer status.Close()
	report := json.NewEncoder(status)
	if err := launch(args, report); err != nil {
		message := err.Error()
		if len(message) > 384 {
			message = message[:384]
		}
		_ = report.Encode(Status{Error: message})
	}
	return 125 // The only successful path never returns from execve.
}

func launch(args []string, report *json.Encoder) error {
	if len(args) < 3+len(namespaceNames) || !filepath.IsAbs(args[0]) || filepath.Clean(args[0]) == "/" {
		return errors.New("invalid launcher arguments")
	}
	cpu, cpuErr := strconv.ParseUint(args[1], 10, 64)
	address, addressErr := strconv.ParseUint(args[2], 10, 64)
	if cpuErr != nil || addressErr != nil || cpu == 0 || cpu > 5 || address < 16<<20 || address > 512<<20 {
		return errors.New("invalid launcher resource limits")
	}
	if os.Getpid() != 1 || os.Geteuid() != 0 {
		return errors.New("launcher is not the namespaced root process")
	}
	actual, err := NamespaceIDs()
	if err != nil {
		return fmt.Errorf("read launcher namespaces: %w", err)
	}
	for index, id := range actual {
		if args[3+index] == "" || id == args[3+index] {
			return fmt.Errorf("launcher did not enter a new %s namespace", namespaceNames[index])
		}
	}
	if err := installGuestRoot(args[0]); err != nil {
		return err
	}
	if err := dropPrivileges(); err != nil {
		return err
	}
	if err := installWorkerFilter(); err != nil {
		return err
	}
	for _, bound := range []struct {
		resource int
		value    uint64
	}{
		{syscall.RLIMIT_CORE, 0},
		{syscall.RLIMIT_CPU, cpu},
		{syscall.RLIMIT_AS, address},
	} {
		required := syscall.Rlimit{Cur: bound.value, Max: bound.value}
		if err := syscall.Setrlimit(bound.resource, &required); err != nil {
			return fmt.Errorf("set worker limit %d: %w", bound.resource, err)
		}
		var observed syscall.Rlimit
		if err := syscall.Getrlimit(bound.resource, &observed); err != nil || observed != required {
			return fmt.Errorf("worker limit %d did not read back exactly", bound.resource)
		}
	}
	if err := report.Encode(Status{Verified: true, CPUSeconds: cpu, AddressSpaceBytes: address}); err != nil {
		return fmt.Errorf("publish launch readback: %w", err)
	}
	argv := append([]string{guestPath}, args[3+len(namespaceNames):]...)
	return fmt.Errorf("execute static worker: %w", syscall.Exec(guestPath, argv, []string{}))
}

func installGuestRoot(scratch string) error {
	// The recursive propagation change is in the fresh namespace only. It
	// prevents setup or teardown mounts from leaking into the parent namespace.
	if err := syscall.Mount("", "/", "", syscall.MS_REC|syscall.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make worker mount namespace private: %w", err)
	}
	flags := uintptr(syscall.MS_NOSUID | syscall.MS_NODEV)
	if err := syscall.Mount("tmpfs", scratch, "tmpfs", flags, "size=17m,mode=0755"); err != nil {
		return fmt.Errorf("mount private worker root: %w", err)
	}
	image := os.NewFile(3, "worker image")
	if image == nil {
		return errors.New("worker image descriptor is absent")
	}
	filename := filepath.Join(scratch, guestPath)
	copyErr := copyImage(image, filename)
	closeErr := image.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		return fmt.Errorf("stage static worker image: %w", err)
	}
	if err := syscall.Mount("", scratch, "", flags|syscall.MS_REMOUNT|syscall.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("remount worker root read-only: %w", err)
	}
	if err := syscall.Chdir(scratch); err != nil {
		return fmt.Errorf("enter worker root: %w", err)
	}
	if err := syscall.Chroot("."); err != nil {
		return fmt.Errorf("install worker root: %w", err)
	}
	if err := syscall.Chdir("/"); err != nil {
		return fmt.Errorf("set worker current directory: %w", err)
	}
	var root syscall.Statfs_t
	const tmpfsMagic = 0x01021994
	const mountReadOnly = 1
	if err := syscall.Statfs("/", &root); err != nil || root.Type != tmpfsMagic || root.Flags&mountReadOnly == 0 {
		return errors.New("worker root did not read back as read-only tmpfs")
	}
	return nil
}

func copyImage(image *os.File, filename string) error {
	output, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0500)
	if err != nil {
		return err
	}
	n, err := io.Copy(output, io.LimitReader(image, MaxImageBytes+1))
	if err := errors.Join(err, output.Close()); err != nil {
		return err
	}
	if n > MaxImageBytes {
		return errors.New("worker image exceeds the admitted size")
	}
	executable, err := elf.Open(filename)
	if err != nil {
		return fmt.Errorf("not a Linux/amd64 ELF image: %w", err)
	}
	defer executable.Close()
	if executable.Machine != elf.EM_X86_64 || executable.Class != elf.ELFCLASS64 || executable.Data != elf.ELFDATA2LSB ||
		(executable.Type != elf.ET_EXEC && executable.Type != elf.ET_DYN) {
		return errors.New("not a Linux/amd64 executable image")
	}
	for _, segment := range executable.Progs {
		if segment.Type == elf.PT_INTERP {
			return errors.New("a dynamically loaded worker is not supported")
		}
	}
	return nil
}

func prctl(option, value, data uintptr) (uintptr, error) {
	result, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, option, value, data, 0, 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return result, nil
}

func dropPrivileges() error {
	const (
		setSecurebits     = 28
		getSecurebits     = 27
		noRootAndLock     = 3
		setNoNewPrivs     = 38
		getNoNewPrivs     = 39
		capabilityVersion = 0x20080522
	)
	if _, err := prctl(setSecurebits, noRootAndLock, 0); err != nil {
		return fmt.Errorf("disable namespace-root capability gain: %w", err)
	}
	if observed, err := prctl(getSecurebits, 0, 0); err != nil || observed != noRootAndLock {
		return errors.New("worker securebits did not read back exactly")
	}
	if _, err := prctl(setNoNewPrivs, 1, 0); err != nil {
		return fmt.Errorf("set worker no-new-privileges: %w", err)
	}
	if observed, err := prctl(getNoNewPrivs, 0, 0); err != nil || observed != 1 {
		return errors.New("worker no-new-privileges did not read back")
	}
	header := [2]uint32{capabilityVersion, 0}
	var capabilities [6]uint32 // two sets of effective, permitted, inheritable
	if _, _, errno := syscall.RawSyscall(syscall.SYS_CAPSET, uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&capabilities)), 0); errno != 0 {
		return fmt.Errorf("drop worker capabilities: %w", errno)
	}
	if _, _, errno := syscall.RawSyscall(syscall.SYS_CAPGET, uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&capabilities)), 0); errno != 0 || capabilities != [6]uint32{} {
		return errors.New("worker capabilities did not read back empty")
	}
	return nil
}

func installWorkerFilter() error {
	const (
		loadWordAbsolute  = 0x20
		jumpEqual         = 0x15
		returnConstant    = 0x06
		amd64AuditArch    = 0xc000003e
		allow             = 0x7fff0000
		deny              = 0x00050000 | uint32(syscall.EPERM)
		getSeccomp        = 21
		setSeccomp        = 22
		modeSeccompFilter = 2
		prlimit64         = 302
		getrandom         = 318
		rseq              = 334
	)
	filter := []syscall.SockFilter{
		{Code: loadWordAbsolute, K: 4}, // seccomp_data.arch
		{Code: jumpEqual, Jt: 1, K: amd64AuditArch},
		{Code: returnConstant, K: deny},
		{Code: loadWordAbsolute, K: 0}, // seccomp_data.nr
	}
	// The profile is for a single-task, static byte-in/byte-out program. Among
	// other operations, it does not grant process creation, sockets, namespace
	// changes, mounts, filesystem writes, io_uring, or kernel instrumentation.
	for _, number := range []uint32{
		syscall.SYS_READ, syscall.SYS_WRITE, syscall.SYS_READV, syscall.SYS_WRITEV, syscall.SYS_CLOSE,
		syscall.SYS_EXIT, syscall.SYS_EXIT_GROUP, syscall.SYS_EXECVE, syscall.SYS_FSTAT, syscall.SYS_NEWFSTATAT,
		syscall.SYS_LSEEK, syscall.SYS_READLINK, syscall.SYS_READLINKAT, syscall.SYS_GETCWD,
		syscall.SYS_MMAP, syscall.SYS_MUNMAP, syscall.SYS_MPROTECT, syscall.SYS_MADVISE, syscall.SYS_BRK,
		syscall.SYS_GETPID, syscall.SYS_GETTID, syscall.SYS_GETUID, syscall.SYS_GETEUID, syscall.SYS_GETGID, syscall.SYS_GETEGID,
		syscall.SYS_RT_SIGACTION, syscall.SYS_RT_SIGPROCMASK, syscall.SYS_RT_SIGRETURN, syscall.SYS_SIGALTSTACK,
		syscall.SYS_FUTEX, syscall.SYS_SCHED_YIELD, syscall.SYS_SET_TID_ADDRESS, syscall.SYS_SET_ROBUST_LIST, syscall.SYS_ARCH_PRCTL,
		syscall.SYS_PRCTL, syscall.SYS_GETRLIMIT, syscall.SYS_SETRLIMIT, syscall.SYS_CLOCK_GETTIME, syscall.SYS_NANOSLEEP,
		syscall.SYS_CLOCK_NANOSLEEP, syscall.SYS_POLL, syscall.SYS_PPOLL, prlimit64, getrandom, rseq,
	} {
		filter = append(filter, syscall.SockFilter{Code: jumpEqual, Jf: 1, K: number}, syscall.SockFilter{Code: returnConstant, K: allow})
	}
	filter = append(filter, syscall.SockFilter{Code: returnConstant, K: deny})
	program := syscall.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	if _, err := prctl(setSeccomp, modeSeccompFilter, uintptr(unsafe.Pointer(&program))); err != nil {
		return fmt.Errorf("install worker syscall filter: %w", err)
	}
	runtime.KeepAlive(program)
	if observed, err := prctl(getSeccomp, 0, 0); err != nil || observed != modeSeccompFilter {
		return errors.New("worker seccomp mode did not read back")
	}
	return nil
}
