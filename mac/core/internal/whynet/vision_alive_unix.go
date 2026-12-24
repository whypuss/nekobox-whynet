//go:build unix

package whynet

import (
	"net"
	"syscall"
)

type netConnUnwrapper interface {
	NetConn() net.Conn
}

// isConnAlive performs a non-blocking 1-byte MSG_PEEK on the underlying TCP socket
// to detect idle connections already closed by NATs, firewalls, or the remote peer
// without consuming TLS records (e.g. TLS 1.3 NewSessionTicket).
func isConnAlive(conn net.Conn) bool {
	if conn == nil {
		return false
	}
	raw := conn
	for i := 0; i < 4; i++ {
		u, ok := raw.(netConnUnwrapper)
		if !ok {
			break
		}
		inner := u.NetConn()
		if inner == nil || inner == raw {
			break
		}
		raw = inner
	}
	sc, ok := raw.(syscall.Conn)
	if !ok {
		return true
	}
	rc, err := sc.SyscallConn()
	if err != nil {
		return true
	}
	alive := true
	_ = rc.Read(func(fd uintptr) bool {
		var b [1]byte
		n, _, rerr := syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		if rerr == syscall.EAGAIN || rerr == syscall.EWOULDBLOCK || rerr == syscall.EINTR {
			alive = true
		} else if rerr != nil {
			alive = false
		} else if n == 0 {
			alive = false
		} else {
			alive = true
		}
		return true
	})
	return alive
}
