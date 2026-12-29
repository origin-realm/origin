//go:build !(windows || linux || darwin || freebsd || openbsd || netbsd || dragonfly)

package main

import "os"

func writerLock(string) (*os.File, error) { return nil, os.ErrInvalid }
