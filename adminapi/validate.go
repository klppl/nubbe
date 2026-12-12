package adminapi

import (
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"

	"github.com/klppl/nubbe/internal/upstreamproxy"
)

// MaxUsernameLen is the longest username the admin API accepts.
const MaxUsernameLen = 64

// ValidateUsername checks a username for a new account. It rejects
// whitespace, control characters, slashes and '@' (which separates the
// username from a client or network suffix at login).
func ValidateUsername(username string) error {
	if username == "" {
		return InvalidError("username is required")
	}
	if len(username) > MaxUsernameLen {
		return InvalidError(fmt.Sprintf("username must be at most %d characters", MaxUsernameLen))
	}
	for _, r := range username {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`/\@`, r) {
			return InvalidError("username contains invalid characters")
		}
	}
	return nil
}

// CheckPasswordParams rejects a password together with DisablePassword.
func CheckPasswordParams(p UserParams) error {
	if p.DisablePassword && p.Password != nil && *p.Password != "" {
		return InvalidError("password and disable-password are mutually exclusive")
	}
	return nil
}

// ValidateNetworkName trims a network name and rejects the reserved name
// "*".
func ValidateNetworkName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "*" {
		return "", InvalidError(fmt.Sprintf("the network name %q is reserved", name))
	}
	return name, nil
}

// ValidateNetworkAddr trims a network address and checks its scheme, if it
// has one.
func ValidateNetworkAddr(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if scheme, _, ok := strings.Cut(addr, "://"); ok {
		switch scheme {
		case "ircs", "irc+insecure", "irc+unix":
		default:
			return "", InvalidError(fmt.Sprintf("unknown scheme %q (supported schemes: ircs, irc+insecure, irc+unix)", scheme))
		}
	}
	return addr, nil
}

// NormalizeCertFP converts a user-supplied certificate fingerprint into the
// stored "sha-256:<hex>" or "sha-512:<hex>" form. Hex digits may be separated
// by colons, and the input may already carry an algorithm prefix (which is
// how existing values are displayed). An empty string clears the pin.
func NormalizeCertFP(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	algo := ""
	for _, prefix := range []string{"sha-256:", "sha-512:"} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			algo, s = strings.TrimSuffix(prefix, ":"), rest
		}
	}
	s = strings.ReplaceAll(s, ":", "")
	if _, err := hex.DecodeString(s); err != nil {
		return "", InvalidError("the certificate fingerprint must be hex-encoded")
	}
	var want string
	switch len(s) {
	case 0:
		if algo != "" {
			return "", InvalidError("the certificate fingerprint must be a SHA256 or SHA512 hash")
		}
		return "", nil
	case 64:
		want = "sha-256"
	case 128:
		want = "sha-512"
	}
	if want == "" || (algo != "" && algo != want) {
		return "", InvalidError("the certificate fingerprint must be a SHA256 or SHA512 hash")
	}
	return want + ":" + s, nil
}

// ResolveProxy returns the proxy URL to store when a client sends input for
// a network whose current proxy is stored. The redacted value the interfaces
// show keeps the stored password when it is sent back unchanged.
func ResolveProxy(stored, input string) (string, error) {
	if stored != "" && strings.TrimSpace(input) == upstreamproxy.Redact(stored) {
		return stored, nil
	}
	proxyURL, err := upstreamproxy.Parse(input)
	if err != nil {
		return "", InvalidError(err.Error())
	}
	return proxyURL, nil
}

// CheckProxyAddr rejects a proxy combined with a Unix socket address.
func CheckProxyAddr(proxy, addr string) error {
	if proxy == "" {
		return nil
	}
	if scheme, _, _ := strings.Cut(addr, "://"); scheme == "irc+unix" || scheme == "unix" {
		return InvalidError("a proxy cannot be used with a Unix socket address")
	}
	return nil
}
