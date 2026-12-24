//go:build !unix

package whynet

import "net"

func isConnAlive(conn net.Conn) bool {
	return conn != nil
}
