//go:build !windows

package main

import "context"

func prepareSeparateGates(context.Context, separateConfig, []string, *separateState) error {
	return nil
}
func lockSeparateGate(context.Context, string, bool) (func(), error) { return nil, nil }
func checkSeparateWaitGate(context.Context, string) error            { return nil }

func separateGateBusy(error) bool { return false }
