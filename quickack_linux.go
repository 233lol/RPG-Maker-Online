//go:build linux

package main

import (
	"net"
	"syscall"
)

// quickAckConn enables TCP_QUICKACK before each read. Some S3-compatible
// servers (notably Garage) send small Range response headers and bodies in
// separate segments; on a persistent connection Linux's delayed ACK otherwise
// adds ~40ms before the small body is released. TCP_QUICKACK is not sticky, so
// it is re-armed for each read.
type quickAckConn struct {
	*net.TCPConn
	raw syscall.RawConn
}

func (c *quickAckConn) Read(b []byte) (int, error) {
	if c.raw != nil {
		_ = c.raw.Control(func(fd uintptr) {
			_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_QUICKACK, 1)
		})
	}
	return c.TCPConn.Read(b)
}

func enableQuickAck(conn net.Conn) net.Conn {
	tc, ok := conn.(*net.TCPConn)
	if !ok {
		return conn
	}
	raw, err := tc.SyscallConn()
	if err != nil {
		return conn
	}
	return &quickAckConn{TCPConn: tc, raw: raw}
}
