package entry

import (
	"fmt"
	"os"
	"syscall"
)

func localDecisionPhysicalID(book *os.File, info os.FileInfo) (string, error) {
	if !info.IsDir() {
		return "", bad("Could not verify the physical identity of the original local-decision ledger")
	}
	return localPhysicalIdentity(book, info)
}

func localPhysicalIdentity(book *os.File, _ os.FileInfo) (string, error) {
	var id syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(book.Fd()), &id)
	if err != nil || id.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		id.FileIndexHigh == 0 && id.FileIndexLow == 0 {
		return "", bad("Could not verify the physical identity of the original local-decision ledger")
	}
	return fmt.Sprintf("windows:%08x:%08x%08x:%08x%08x", id.VolumeSerialNumber,
		id.FileIndexHigh, id.FileIndexLow, id.CreationTime.HighDateTime, id.CreationTime.LowDateTime), nil
}
