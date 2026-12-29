//go:build !windows

package entry

const humanSeatOnWindows = false

func pinHumanSeatVolume(_ string, _ bool) (string, func(), error) {
	// This desktop flow relies on the same physical lock and path pinning as MoveIn.
	return "", nil, humanSeatUnavailable
}

func pinHumanReleaseVolume(_ string, _ bool) (string, func(), error) {
	return "", nil, humanSeatUnavailable
}

func pinHumanSeatStateDirectory(_ string, _ bool) (func(), error) {
	return nil, humanSeatUnavailable
}

func moveHumanSeatFile(_, _ string, _ uintptr) error { return humanSeatUnavailable }
