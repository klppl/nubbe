package engine

import (
	"errors"
	"fmt"
	"net"
	"slices"
)

// errPeerCredUnsupported is returned by peerUID on platforms without a
// peer-credential socket option.
var errPeerCredUnsupported = errors.New("peer credentials are not supported on this platform")

// PeerUID returns the user ID of the process at the other end of a Unix
// socket connection.
func PeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var uid int
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		uid, credErr = peerUIDFD(int(fd))
	}); err != nil {
		return 0, err
	}
	return uid, credErr
}

// checkPeer allows a connection only from the engine's own user or from one
// of the allowed user IDs. On platforms without peer credentials, every
// connection is allowed: the socket's 0600 mode is the only protection.
func (e *Engine) checkPeer(conn net.Conn) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return nil
	}
	uid, err := PeerUID(uc)
	if errors.Is(err, errPeerCredUnsupported) {
		return nil
	} else if err != nil {
		return fmt.Errorf("failed to read peer credentials: %w", err)
	}
	if uid == e.uid || slices.Contains(e.options.AllowedUIDs, uid) {
		return nil
	}
	return fmt.Errorf("peer uid %d is not allowed", uid)
}
