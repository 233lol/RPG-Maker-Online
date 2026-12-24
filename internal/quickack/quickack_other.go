//go:build !linux

package quickack

import "net"

func Enable(conn net.Conn) net.Conn { return conn }
