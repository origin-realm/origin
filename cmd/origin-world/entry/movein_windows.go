//go:build windows

package entry

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	moveInKernel        = syscall.NewLazyDLL("kernel32.dll")
	moveInDriveType     = moveInKernel.NewProc("GetDriveTypeW")
	moveInCreateMutex   = moveInKernel.NewProc("CreateMutexW")
	moveInReleaseMutex  = moveInKernel.NewProc("ReleaseMutex")
	moveInCreateJob     = moveInKernel.NewProc("CreateJobObjectW")
	moveInSetJob        = moveInKernel.NewProc("SetInformationJobObject")
	moveInInitAttrs     = moveInKernel.NewProc("InitializeProcThreadAttributeList")
	moveInUpdateAttr    = moveInKernel.NewProc("UpdateProcThreadAttribute")
	moveInDeleteAttrs   = moveInKernel.NewProc("DeleteProcThreadAttributeList")
	moveInSystemWindows = moveInKernel.NewProc("GetSystemWindowsDirectoryW")
)

// Deny renames/deletions of the mutable directories, while allowing the Oh
// ledger to update its children normally. Keep the actual executable and
// original open without write/delete sharing until the child is gone.
func (l *localResidence) pinMoveIn(files moveInFiles) (func(), error) {
	if l.checkPath() != nil || !files.current() {
		return nil, moveInStale
	}
	if !l.moveInExecutableCurrent() {
		return nil, moveInNoTool
	}
	dirCaps := map[string]syscall.Handle{}
	var handles []syscall.Handle
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			_ = syscall.CloseHandle(handles[i])
		}
	}
	pin := func(path string, directory bool) (syscall.Handle, bool) {
		if directory {
			if handle, ok := dirCaps[path]; ok {
				return handle, true
			}
		}
		handle, ok := moveInOpenStablePath(path, directory)
		if ok {
			handles = append(handles, handle)
			if directory {
				dirCaps[path] = handle
			}
		}
		return handle, ok
	}
	// Start with ancestors and descend one segment at a time so a junction
	// cannot appear below a pinned component without itself being rejected.
	for _, leaf := range []string{files.archive.path, filepath.Dir(l.moveInOH)} {
		var ancestors []string
		root := leaf
		for filepath.Dir(root) != root {
			ancestors = append(ancestors, root)
			root = filepath.Dir(root)
		}
		if !moveInLocalDrive(root) {
			closeAll()
			return nil, moveInStale
		}
		for i := len(ancestors) - 1; i >= 0; i-- {
			if _, ok := pin(ancestors[i], true); !ok {
				closeAll()
				return nil, moveInStale
			}
		}
	}
	if _, ok := pin(files.original.path, false); !ok || !files.current() {
		closeAll()
		return nil, moveInStale
	}
	if _, ok := pin(l.moveInOH, false); !ok || !l.moveInExecutableCurrent() {
		closeAll()
		return nil, moveInNoTool
	}

	var info syscall.ByHandleFileInformation
	if h, found := dirCaps[files.volume.path]; !found || syscall.GetFileInformationByHandle(h, &info) != nil {
		closeAll()
		return nil, moveInStale
	}
	release, err := lockMoveInVolume(info)
	if err != nil {
		closeAll()
		return nil, err
	}
	return func() { release(); closeAll() }, nil
}

func moveInLocalDrive(root string) bool {
	if len(filepath.VolumeName(root)) != 2 || !filepath.IsAbs(root) {
		return false
	}
	ptr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	drive, _, _ := moveInDriveType.Call(uintptr(unsafe.Pointer(ptr)))
	return drive == 2 || drive == 3 // removable and fixed local disk
}

func moveInOpenStablePath(path string, directory bool) (syscall.Handle, bool) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, false
	}
	access, share := uint32(syscall.GENERIC_READ), uint32(syscall.FILE_SHARE_READ)
	if directory {
		const readAttributes = 0x80
		access, share = readAttributes, share|syscall.FILE_SHARE_WRITE
	}
	handle, err := syscall.CreateFile(ptr, access, share, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, false
	}
	var info syscall.ByHandleFileInformation
	if syscall.GetFileInformationByHandle(handle, &info) != nil ||
		info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		_ = syscall.CloseHandle(handle)
		return 0, false
	}
	return handle, true
}

// A named Windows mutex is volume-specific, cross-process, automatically
// abandoned on crash, and writes no sidecar. Ownership is thread-affine.
func lockMoveInVolume(info syscall.ByHandleFileInformation) (func(), error) {
	name := fmt.Sprintf(`Global\Origin.MoveIn.%08x.%08x%08x`, info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	ptr, _ := syscall.UTF16PtrFromString(name)
	handle, _, _ := moveInCreateMutex.Call(0, 0, uintptr(unsafe.Pointer(ptr)))
	if handle == 0 {
		return nil, moveInBusy
	}
	runtime.LockOSThread()
	result, err := syscall.WaitForSingleObject(syscall.Handle(handle), 0)
	const abandoned = 0x80
	if err != nil || (result != syscall.WAIT_OBJECT_0 && result != abandoned) {
		_ = syscall.CloseHandle(syscall.Handle(handle))
		runtime.UnlockOSThread()
		return nil, moveInBusy
	}
	return func() {
		moveInReleaseMutex.Call(handle)
		_ = syscall.CloseHandle(syscall.Handle(handle))
		runtime.UnlockOSThread()
	}, nil
}

func (l *localResidence) moveInChild(ctx context.Context, consent moveInConsent, digest string) error {
	args := moveInChildArgs(l.dir, consent, digest)
	job, err := moveInJob()
	if err != nil {
		return err
	}
	process, err := launchMoveInChild(ctx, job, l.moveInOH, args)
	if err != nil {
		_ = syscall.CloseHandle(job)
		return err
	}
	return waitForMoveInChild(ctx, job, process)
}

func waitForMoveInChild(ctx context.Context, job, process syscall.Handle) error {
	// Closing the job requests termination; only the process becoming
	// signaled proves it has stopped. Keep the volume lock and busy state
	// until then, even when a Stop or disconnected client canceled the run.
	defer func() {
		_ = syscall.CloseHandle(job)
		for {
			result, err := syscall.WaitForSingleObject(process, syscall.INFINITE)
			if err == nil && result == syscall.WAIT_OBJECT_0 {
				break
			}
			// An abnormal wait is not evidence of exit. Keep holding the
			// volume, without spinning, until the kernel signals the process.
			time.Sleep(100 * time.Millisecond)
		}
		_ = syscall.CloseHandle(process)
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := syscall.WaitForSingleObject(process, 100)
		if err != nil {
			return moveInNoTool
		}
		if result == syscall.WAIT_OBJECT_0 {
			var code uint32
			if syscall.GetExitCodeProcess(process, &code) != nil || code != 0 {
				return errors.New("The local move-in program exited early")
			}
			return nil
		}
	}
}

func moveInChildArgs(dir string, consent moveInConsent, digest string) []string {
	args := []string{"--ledger", dir, "--material", "resident", "once", "--by", moveInBy, "--family", moveInFamily,
		"--model", consent.target.model, "--port", strconv.Itoa(consent.target.port),
		"--text-sha256", string(consent.original), "--at-digest", digest}
	if consent.afterReturn != "" {
		args = append(args, "--after-return", string(consent.afterReturn))
	}
	return args
}

func moveInJob() (syscall.Handle, error) {
	job, _, _ := moveInCreateJob.Call(0, 0)
	if job == 0 {
		return 0, moveInNoTool
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION: only Allow one child and kill it
	// if the desktop stops. This job never affects the independent service.
	const killOnClose, limitActiveProcesses, extendedLimit = 0x2000, 0x0008, 9
	limits := make([]byte, 144)
	processCountOffset := 40
	if unsafe.Sizeof(uintptr(0)) == 4 {
		limits = limits[:112]
		processCountOffset = 28
	}
	binary.LittleEndian.PutUint32(limits[16:20], killOnClose|limitActiveProcesses)
	binary.LittleEndian.PutUint32(limits[processCountOffset:], 1)
	ok, _, _ := moveInSetJob.Call(job, extendedLimit, uintptr(unsafe.Pointer(&limits[0])), uintptr(len(limits)))
	if ok == 0 {
		_ = syscall.CloseHandle(syscall.Handle(job))
		return 0, moveInNoTool
	}
	return syscall.Handle(job), nil
}

func launchMoveInChild(ctx context.Context, job syscall.Handle, executable string, args []string) (syscall.Handle, error) {
	app, appErr := syscall.UTF16PtrFromString(executable)
	dir, dirErr := syscall.UTF16PtrFromString(filepath.Dir(executable))
	quoted := []string{syscall.EscapeArg(executable)}
	for _, arg := range args {
		quoted = append(quoted, syscall.EscapeArg(arg))
	}
	command, cmdErr := syscall.UTF16FromString(strings.Join(quoted, " "))
	var root [32768]uint16
	n, _, _ := moveInSystemWindows.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(len(root)))
	if appErr != nil || dirErr != nil || cmdErr != nil || n == 0 || n >= uintptr(len(root)) {
		return 0, moveInNoTool
	}
	environment := utf16.Encode([]rune("SYSTEMROOT=" + syscall.UTF16ToString(root[:n]) + "\x00\x00"))

	// Route all three standard streams to the null device. Allow inheritance
	// of that one handle only; in particular never pass the host's output or
	// captured material, arguments beyond the fixed list, or environment.
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return 0, moveInNoTool
	}
	defer null.Close()
	var nullHandle syscall.Handle
	me, _ := syscall.GetCurrentProcess()
	if syscall.DuplicateHandle(me, syscall.Handle(null.Fd()), me, &nullHandle, 0, true, syscall.DUPLICATE_SAME_ACCESS) != nil {
		return 0, moveInNoTool
	}
	defer syscall.CloseHandle(nullHandle)

	var size uintptr
	moveInInitAttrs.Call(0, 2, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 || size > 64<<10 {
		return 0, moveInNoTool
	}
	data := make([]byte, size)
	list := unsafe.Pointer(&data[0])
	ok, _, _ := moveInInitAttrs.Call(uintptr(list), 2, 0, uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return 0, moveInNoTool
	}
	defer moveInDeleteAttrs.Call(uintptr(list))
	var pinned runtime.Pinner
	pinned.Pin(&job)
	pinned.Pin(&nullHandle)
	defer pinned.Unpin()
	// Assign the job at creation (Windows 10+) so even a crash during launch
	// cannot orphan an unowned child or lead to replay on restart.
	const jobListAttr, handleListAttr = 0x0002000d, 0x00020002
	ok, _, _ = moveInUpdateAttr.Call(uintptr(list), 0, jobListAttr, uintptr(unsafe.Pointer(&job)), unsafe.Sizeof(job), 0, 0)
	if ok == 0 {
		return 0, moveInNoTool
	}
	ok, _, _ = moveInUpdateAttr.Call(uintptr(list), 0, handleListAttr, uintptr(unsafe.Pointer(&nullHandle)), unsafe.Sizeof(nullHandle), 0, 0)
	if ok == 0 {
		return 0, moveInNoTool
	}
	options := struct {
		syscall.StartupInfo
		attr unsafe.Pointer
	}{attr: list}
	options.Cb = uint32(unsafe.Sizeof(options))
	options.Flags = syscall.STARTF_USESTDHANDLES
	options.StdInput, options.StdOutput, options.StdErr = nullHandle, nullHandle, nullHandle
	var process syscall.ProcessInformation
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	const noWindow, extendedStartup = 0x08000000, 0x00080000
	err = syscall.CreateProcess(app, &command[0], nil, nil, true, noWindow|extendedStartup|syscall.CREATE_UNICODE_ENVIRONMENT,
		&environment[0], dir, &options.StartupInfo, &process)
	runtime.KeepAlive(data)
	if err != nil {
		return 0, moveInNoTool
	}
	_ = syscall.CloseHandle(process.Thread)
	return process.Process, nil
}
