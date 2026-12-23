//go:build !linux

package main

import "net"

func enableQuickAck(conn net.Conn) net.Conn { return conn }
