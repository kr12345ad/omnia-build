//go:build !unix

package remote

import "syscall"

// reuseAddrControl is a best-effort no-op on platforms without the unix
// sockopt helpers; UDP discovery bind failures are tolerated by the host.
func reuseAddrControl(network, address string, c syscall.RawConn) error {
	return nil
}
