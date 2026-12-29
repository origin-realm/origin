//go:build windows

package supervision

import (
	"fmt"
	"os"
	"syscall"
)

// carrierLinkCount answers how many directory entries name the carrier that file
// holds open. The count comes from the handle rather than the path spelling, so
// the carrier that was counted is the carrier the caller then reads.
//
// GetFileInformationByHandle and ByHandleFileInformation.NumberOfLinks are the
// installed standard-library interface on this platform; the count covers every
// name on the filesystem, inside the source directory or not.
func carrierLinkCount(file *os.File) (uint64, error) {
	var information syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &information); err != nil {
		return 0, fmt.Errorf("link count for the open carrier: %w", err)
	}
	return uint64(information.NumberOfLinks), nil
}
