//go:build unix

package supervision

import (
	"fmt"
	"os"
	"syscall"
)

// carrierLinkCount answers how many directory entries name the carrier that file
// holds open. The count comes from the open file's own stat structure rather
// than from a path lookup, so the carrier that was counted is the carrier the
// caller then reads.
//
// syscall.Stat_t.Nlink is the installed standard-library interface on this
// platform; the count covers every name on the filesystem, inside the source
// directory or not.
func carrierLinkCount(file *os.File) (uint64, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, fmt.Errorf("link count for the open carrier: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("link count for the open carrier: stat structure is not available")
	}
	return uint64(stat.Nlink), nil
}
