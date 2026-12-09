//go:build !unix

package engine

// setUmask is a no-op where the platform has no umask.
func setUmask(mask int) int {
	return 0
}
