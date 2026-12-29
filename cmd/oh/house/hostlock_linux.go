package house

import (
	"errors"
	"net"
	"syscall"
)

func lockMachine() (func() error, error) {
	socket, err := net.ListenUnix("unix", &net.UnixAddr{Name: "@origin-oh-host", Net: "unix"})
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, errHostRunning
	}
	if err != nil {
		return nil, err
	}
	return socket.Close, nil
}
