//go:build !linux && !windows

package keeperfile

import "os"

// Fail closed where the keeper carrier link check is not qualified.
func Plain(info os.FileInfo) bool               { return info.Mode()&os.ModeSymlink == 0 }
func singleLink(_ *os.File, _ os.FileInfo) bool { return false }
