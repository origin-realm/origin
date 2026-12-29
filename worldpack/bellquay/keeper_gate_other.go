//go:build (!linux && !windows) || android

package bellquay

import "os"

func recheckShiftIntent(_ *os.File) error { return errShiftGatesUnsupported }

func tryShiftGate(_ *os.File, _ shiftGateSlot, _ bool) error {
	return errShiftGatesUnsupported
}
