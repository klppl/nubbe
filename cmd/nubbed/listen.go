package main

import (
	"net"
	"strings"
)

// isLoopbackHost reports whether host (without port) designates the local
// machine only: "localhost" or a loopback IP (127.0.0.0/8, ::1). An empty host
// means all interfaces and is not loopback.
func isLoopbackHost(host string) bool {
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	// Strip an IPv6 zone, e.g. "::1%lo0"
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// warnPlaintextListener logs a warning if a plain-text listener is bound to
// a non-loopback address.
func warnPlaintextListener(listen, host string) {
	if !isLoopbackHost(host) {
		logger.Warn("listener accepts plain-text connections on a non-loopback address", "listen", listen)
	}
}
