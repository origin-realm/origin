package keeperfile

import (
	"os"
	"syscall"
)

func Plain(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return ok && stat.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func singleLink(file *os.File, _ os.FileInfo) bool {
	var stat syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &stat)
	return err == nil && stat.NumberOfLinks == 1 && stat.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
