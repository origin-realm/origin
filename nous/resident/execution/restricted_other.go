//go:build !linux || android || !amd64

package execution

import "context"

func runLinuxRestricted(context.Context, LinuxCommand) (LinuxResult, error) {
	return LinuxResult{}, ErrUnsupported
}
