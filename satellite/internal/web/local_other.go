//go:build !linux

package web

import "net"

// peerIsRoot: only Linux says who is at the other end; elsewhere nobody is.
func peerIsRoot(*net.UnixConn) bool { return false }
