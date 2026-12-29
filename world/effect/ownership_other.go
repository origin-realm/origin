//go:build !linux && !windows

package effect

import (
	"errors"
	"os"
)

func openOwnedFile(string, bool) (*os.File, error) {
	return nil, errors.New("effect: native journal ownership is unsupported on this platform")
}

func syncParent(string) error { return nil }
