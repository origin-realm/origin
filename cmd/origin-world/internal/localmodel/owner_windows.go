package localmodel

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

const (
	tcpListeners   = 3 // TCP_TABLE_OWNER_PID_LISTENER
	tcpConnections = 4 // TCP_TABLE_OWNER_PID_CONNECTIONS
	tcpRowSize     = 24
)

var (
	errTCPTable   = errors.New("Could not verify which process owns the local model port")
	errNoListener = errors.New("Owned model process is not listening yet")
	errOtherOwner = errors.New("Port is not exclusively held by the owned model process; retry startup")
)

var tcpTableProc = sync.OnceValues(func() (*syscall.Proc, error) {
	root := systemWindowsPath()
	if root == "" {
		return nil, errTCPTable
	}
	// Do not search the portable installation or current work directory for an
	// OS DLL that supplies the process identity check.
	dll, err := syscall.LoadDLL(filepath.Join(root, "System32", "iphlpapi.dll"))
	if err != nil {
		return nil, errTCPTable
	}
	proc, err := dll.FindProc("GetExtendedTcpTable")
	if err != nil {
		dll.Release()
		return nil, errTCPTable
	}
	return proc, nil
})

// CheckOwner requires that the exact IPv4 loopback listener exists, that it
// belongs to pid, and that no IPv4 wildcard listener also claims that port.
func CheckOwner(port, pid int) error {
	if !validPort(port) {
		return errPort
	}
	if pid <= 0 || uint64(pid) > uint64(^uint32(0)) {
		return errOtherOwner
	}
	rows, err := tcpTable(tcpListeners)
	if err != nil {
		return err
	}
	found := false
	for len(rows) >= tcpRowSize {
		row := rows[:tcpRowSize]
		rows = rows[tcpRowSize:]
		if int(binary.BigEndian.Uint16(row[8:10])) != port {
			continue
		}
		ip := [4]byte(row[4:8])
		owner := binary.LittleEndian.Uint32(row[20:24])
		switch ip {
		case [4]byte{127, 0, 0, 1}:
			if owner != uint32(pid) || found {
				return errOtherOwner
			}
			found = true
		case [4]byte{}:
			return errOtherOwner
		default:
			if owner == uint32(pid) {
				return errOtherOwner
			}
		}
	}
	if !found {
		return errNoListener
	}
	return nil
}

func tcpTable(class uintptr) ([]byte, error) {
	queryTCP, err := tcpTableProc()
	if err != nil {
		return nil, err
	}
	var size uint32 = 16 << 10
	for range 3 {
		data := make([]byte, size)
		result, _, _ := queryTCP.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)),
			0, syscall.AF_INET, class, 0)
		if result == uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) && size <= 4<<20 {
			continue
		}
		if result != 0 || size < 4 || size > uint32(len(data)) {
			return nil, errTCPTable
		}
		count := binary.LittleEndian.Uint32(data[:4])
		if count > (size-4)/tcpRowSize {
			return nil, errTCPTable
		}
		return data[4 : 4+count*tcpRowSize], nil
	}
	return nil, errTCPTable
}

// A listener snapshot alone does not tell us which process accepted an HTTP
// connection. Check the server-side socket of each request before using it.
func ownedDial(port, pid int) dialContext {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := loopbackDial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		clientPort := conn.LocalAddr().(*net.TCPAddr).Port
		rows, err := tcpTable(tcpConnections)
		if err == nil {
			for len(rows) >= tcpRowSize {
				row := rows[:tcpRowSize]
				rows = rows[tcpRowSize:]
				if binary.LittleEndian.Uint32(row[:4]) == 5 && // MIB_TCP_STATE_ESTAB
					[4]byte(row[4:8]) == [4]byte{127, 0, 0, 1} &&
					[4]byte(row[12:16]) == [4]byte{127, 0, 0, 1} &&
					int(binary.BigEndian.Uint16(row[8:10])) == port &&
					int(binary.BigEndian.Uint16(row[16:18])) == clientPort &&
					binary.LittleEndian.Uint32(row[20:24]) == uint32(pid) {
					return conn, nil
				}
			}
		}
		conn.Close()
		return nil, errOtherOwner
	}
}
