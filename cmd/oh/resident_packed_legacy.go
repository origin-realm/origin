//go:build !windows && !linux && (!unix || !go1.25)

package main

import (
	"errors"
	"os"
)

const packedOfflineSupported = false

// On these builds the standard library cannot publish through an anchored
// directory handle. Fail closed instead of following a replaceable path.
func openOfflinePackedDirectory(string, os.FileInfo) (offlinePackedDirectory, error) {
	return nil, errors.New("stable packed file publication is unavailable in this build")
}
