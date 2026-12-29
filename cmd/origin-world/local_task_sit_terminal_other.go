//go:build !windows && !linux && !darwin && !dragonfly && !freebsd && !netbsd && (!openbsd || ppc64 || riscv64)

package main

import "os"

// Unknown targets fail closed; a character device alone is not a terminal.
func sitTerminal(*os.File) bool { return false }
