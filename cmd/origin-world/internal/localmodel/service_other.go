//go:build !windows

package localmodel

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("This system does not support starting or verifying an owned local model process")

// Pair is a Windows-only native file selection.
type Pair struct{}

// SelectPair is only supported on Windows.
func SelectPair(executable, weights string) (*Pair, error) { return nil, errUnsupported }

// Start is only supported on Windows.
func (*Pair) Start(ctx context.Context, cacheDir string) (*Service, error) {
	return nil, errUnsupported
}

// Close releases an unused selection.
func (*Pair) Close() {}

// ValidatePair is only supported on Windows.
func ValidatePair(executable, weights string) error { return errUnsupported }

// CheckOwner refuses when the listener's owner cannot be verified.
func CheckOwner(port, pid int) error { return errUnsupported }

// Start is only supported on Windows.
func Start(ctx context.Context, executable, weights, cacheDir string) (*Service, error) {
	return nil, errUnsupported
}
