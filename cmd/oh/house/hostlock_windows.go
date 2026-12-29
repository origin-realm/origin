package house

import (
	"errors"
	"syscall"
	"unsafe"
)

func lockMachine() (func() error, error) {
	name, err := syscall.UTF16PtrFromString(`Global\ORIGIN-Oh-Host`)
	if err != nil {
		return nil, err
	}
	create := syscall.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW")
	handle, _, status := create.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return nil, status
	}
	if errors.Is(status, syscall.ERROR_ALREADY_EXISTS) {
		_ = syscall.CloseHandle(syscall.Handle(handle))
		return nil, errHostRunning
	}
	// The kernel object lives as long as we hold this handle, including
	// across goroutines. The kernel closes it if the process is ended.
	return func() error { return syscall.CloseHandle(syscall.Handle(handle)) }, nil
}
