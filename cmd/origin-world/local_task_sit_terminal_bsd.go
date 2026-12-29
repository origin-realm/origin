//go:build darwin || dragonfly || freebsd || netbsd || (openbsd && !ppc64 && !riscv64)

package main

import "golang.org/x/sys/unix"

const sitTermios = unix.TIOCGETA
