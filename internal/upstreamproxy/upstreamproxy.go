// Package upstreamproxy dials IRC servers through a SOCKS5 proxy. Both
// nubbed and nubbe-engine use it.
//
// Host names are sent to the proxy unresolved, so DNS for the IRC server
// goes through the proxy too and Tor .onion addresses work.
package upstreamproxy

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"

	"golang.org/x/net/proxy"
)

// defaultPort is the SOCKS port used when the URL has none.
const defaultPort = "1080"

// Parse validates a proxy URL and returns it in normal form:
// "socks5://[user[:pass]@]host:port". "socks5h" is accepted as an alias of
// "socks5" (names are always resolved by the proxy). An empty string is
// returned as is: no proxy.
func Parse(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid proxy URL: %v", redactParseError(err))
	}
	switch u.Scheme {
	case "socks5", "socks5h":
	default:
		return "", fmt.Errorf("unsupported proxy scheme %q (supported: socks5)", u.Scheme)
	}
	if u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("proxy URL must be socks5://[user:pass@]host:port")
	}
	host, port := u.Hostname(), u.Port()
	if host == "" {
		return "", fmt.Errorf("proxy URL is missing a host")
	}
	if port == "" {
		port = defaultPort
	}
	if u.User != nil {
		pass, _ := u.User.Password()
		if len(u.User.Username()) > 255 || len(pass) > 255 {
			return "", fmt.Errorf("proxy username and password must be at most 255 bytes")
		}
		if u.User.Username() == "" {
			return "", fmt.Errorf("proxy URL has a password but no username")
		}
	}
	norm := url.URL{Scheme: "socks5", User: u.User, Host: net.JoinHostPort(host, port)}
	return norm.String(), nil
}

// redactParseError drops the input from a url.Parse error, which may hold
// the proxy password.
func redactParseError(err error) error {
	if uerr, ok := err.(*url.Error); ok {
		return uerr.Err
	}
	return err
}

// Redact hides the password of a proxy URL, for display. An invalid URL is
// replaced entirely.
func Redact(s string) string {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return "(invalid)"
	}
	return u.Redacted()
}

// Host returns the proxy's host:port, for logs.
func Host(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return "(invalid)"
	}
	return u.Host
}

// Dial connects to addr (host:port) through the SOCKS5 proxy at proxyURL,
// using forward to reach the proxy.
func Dial(ctx context.Context, proxyURL string, forward *net.Dialer, addr string) (net.Conn, error) {
	norm, err := Parse(proxyURL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(norm)
	if err != nil {
		return nil, err
	}
	var auth *proxy.Auth
	if u.User != nil {
		pass, _ := u.User.Password()
		auth = &proxy.Auth{User: u.User.Username(), Password: pass}
	}
	if forward == nil {
		forward = &net.Dialer{}
	}
	d, err := proxy.SOCKS5("tcp", u.Host, auth, forward)
	if err != nil {
		return nil, err
	}
	conn, err := d.(proxy.ContextDialer).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("proxy %v: %w", u.Host, err)
	}
	return conn, nil
}
