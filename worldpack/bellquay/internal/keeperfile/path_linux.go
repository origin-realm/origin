//go:build linux

package keeperfile

import (
	"os"
	"syscall"
)

func Plain(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink == 0
}

func singleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
