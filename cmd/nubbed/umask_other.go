//go:build !unix

package main

import "net"

// listenUnixPrivate creates a Unix socket. On platforms without umask the
// caller's chmod after bind is the only protection.
func listenUnixPrivate(path string) (net.Listener, error) {
	return net.Listen("unix", path)
}
