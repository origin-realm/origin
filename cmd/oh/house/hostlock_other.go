//go:build !linux && !windows

package house

import (
	"errors"
	"net"
	"syscall"
)

func lockMachine() (func() error, error) {
	// No protocol listens on this address; it is only a process-lifetime lock.
	socket, err := net.Listen("tcp4", "127.0.0.1:48739")
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, errHostRunning
	}
	if err != nil {
		return nil, err
	}
	return socket.Close, nil
}
