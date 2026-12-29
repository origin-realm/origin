//go:build linux || darwin || dragonfly || freebsd || netbsd || (openbsd && !ppc64 && !riscv64)

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

func sitTerminal(file *os.File) bool {
	_, err := unix.IoctlGetTermios(int(file.Fd()), sitTermios)
	return err == nil
}
