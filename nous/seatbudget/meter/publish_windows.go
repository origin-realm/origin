package meter

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var budgetMove = syscall.NewLazyDLL("kernel32.dll").NewProc("MoveFileExW")

func publishBudgetFile(from, to string) error {
	ptr := func(path string) (*uint16, error) {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		return syscall.UTF16PtrFromString(abs)
	}
	a, err := ptr(from)
	if err != nil {
		return err
	}
	b, err := ptr(to)
	if err != nil {
		return err
	}
	const writeThrough = 8
	ok, _, err := budgetMove.Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), writeThrough)
	if ok == 0 {
		return &os.LinkError{Op: "publish budget record", Old: from, New: to, Err: err}
	}
	return nil
}
