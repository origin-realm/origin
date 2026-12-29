//go:build !windows

package entry

func pinSharedProgram(_ string) ([3]string, func(), error) {
	return [3]string{}, nil, sharedWorkUnavailable
}

func pinSharedVolume(_ string, _ bool) (string, func(), error) {
	return "", nil, sharedWorkUnavailable
}
