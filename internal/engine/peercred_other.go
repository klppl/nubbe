//go:build !linux && !darwin && !freebsd

package engine

func peerUIDFD(fd int) (int, error) {
	return 0, errPeerCredUnsupported
}
