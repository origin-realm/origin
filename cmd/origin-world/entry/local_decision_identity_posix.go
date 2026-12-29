//go:build !windows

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

func localPhysicalIdentity(_ *os.File, info os.FileInfo) (string, error) {
	id, ok := info.Sys().(*syscall.Stat_t)
	if !ok || id.Ino == 0 {
		return "", bad("Could not verify the physical identity of the original local-decision ledger")
	}
	return fmt.Sprintf("posix:%x:%x", id.Dev, id.Ino), nil
}
