//go:build unix

package main

import (
	"net"
	"sync"
	"syscall"
)

var umaskMu sync.Mutex

// listenUnixPrivate creates a Unix socket that is never accessible to other
// users, not even briefly: the umask is tightened around bind. The umask is
// process-wide, so other files created during this window get stricter
// permissions, which fails safe.
func listenUnixPrivate(path string) (net.Listener, error) {
	umaskMu.Lock()
	defer umaskMu.Unlock()
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	return net.Listen("unix", path)
}
