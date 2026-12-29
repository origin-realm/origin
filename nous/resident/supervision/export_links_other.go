//go:build !windows && !unix

package supervision

import (
	"fmt"
	"os"
)

// carrierLinkCount fails closed on a build that ships no installed interface for
// counting a file's directory entries. Without the count the single-link
// admission rule cannot be enforced, so the carrier is refused rather than
// admitted unqualified.
func carrierLinkCount(*os.File) (uint64, error) {
	return 0, fmt.Errorf("link count is unavailable on this platform, so the single-link carrier rule cannot be enforced")
}
