//go:build !windows || (!amd64 && !arm64)

package execution

import "context"

// Worker is unavailable outside the qualified 64-bit Windows Job backend.
type Worker struct{}

func PendingCleanups() []Cleanup { return nil }

func Start(context.Context, Command) (*Worker, error) { return nil, ErrUnsupported }
func (*Worker) Wait(context.Context) (Result, error)  { return Result{}, ErrUnsupported }
func (*Worker) Stop(context.Context) (Result, error)  { return Result{}, ErrUnsupported }
func (*Worker) Snapshot() (Snapshot, error)           { return Snapshot{}, ErrUnsupported }
