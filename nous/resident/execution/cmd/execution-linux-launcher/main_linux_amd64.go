//go:build linux && !android && amd64

// execution-linux-launcher is a trusted companion to execution.RunLinuxRestricted.
// It is not an entry point for user commands.
package main

import (
	"os"

	"github.com/origin-realm/origin/nous/resident/execution/internal/linuxworker"
)

func main() {
	os.Exit(linuxworker.Launch(os.Args[1:]))
}
