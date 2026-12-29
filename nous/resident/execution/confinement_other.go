//go:build !windows || (!amd64 && !arm64)

package execution

import "context"

// PackageSID exists only where the documented AppContainer resolution API does.
// Every other platform answers no SID rather than guessing one.
func PackageSID(string) (string, error) { return "", ErrUnsupported }

// StartConfined is unavailable outside the qualified 64-bit Windows Job and
// AppContainer backends. The refusal happens before any file, Job or process
// work, exactly as ordinary Start refuses on this platform.
func StartConfined(context.Context, ConfinedCommand) (*Worker, ConfinementEvidence, error) {
	return nil, ConfinementEvidence{}, ErrUnsupported
}
