package webhook

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var (
	thisNetV4       = netip.MustParsePrefix("0.0.0.0/8")
	cgnatPrefix     = netip.MustParsePrefix("100.64.0.0/10")
	ietfProtoPrefix = netip.MustParsePrefix("192.0.0.0/24")
	docTestNet1V4   = netip.MustParsePrefix("192.0.2.0/24")
	benchPrefix     = netip.MustParsePrefix("198.18.0.0/15")
	docTestNet2V4   = netip.MustParsePrefix("198.51.100.0/24")
	docTestNet3V4   = netip.MustParsePrefix("203.0.113.0/24")
	reservedV4      = netip.MustParsePrefix("240.0.0.0/4")

	nat64WellKnownV6 = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalV6     = netip.MustParsePrefix("64:ff9b:1::/48")
	discardV6        = netip.MustParsePrefix("100::/64")
	teredoV6         = netip.MustParsePrefix("2001::/32")
	docV6            = netip.MustParsePrefix("2001:db8::/32")
	sixToFourV6      = netip.MustParsePrefix("2002::/16")
	doc3fffV6        = netip.MustParsePrefix("3fff::/20")
)

type ipResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

type ssrfError struct {
	reason string
}

func (e *ssrfError) Error() string {
	return e.reason
}

func isSSRFError(err error) bool {
	var se *ssrfError
	return errors.As(err, &se)
}

// isBlockedIP reports whether addr is a loopback, private, link-local,
// unspecified, multicast, or otherwise non-public address.
func isBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		!addr.IsGlobalUnicast() {
		return true
	}
	if addr.Is4() {
		if thisNetV4.Contains(addr) ||
			cgnatPrefix.Contains(addr) ||
			ietfProtoPrefix.Contains(addr) ||
			docTestNet1V4.Contains(addr) ||
			benchPrefix.Contains(addr) ||
			docTestNet2V4.Contains(addr) ||
			docTestNet3V4.Contains(addr) ||
			reservedV4.Contains(addr) {
			return true
		}
	} else if nat64WellKnownV6.Contains(addr) ||
		nat64LocalV6.Contains(addr) ||
		discardV6.Contains(addr) ||
		teredoV6.Contains(addr) ||
		docV6.Contains(addr) ||
		sixToFourV6.Contains(addr) ||
		doc3fffV6.Contains(addr) {
		return true
	}
	return false
}

// validateWebhookURL checks that raw is a valid http or https URL with a host.
// Error messages never include raw.
func validateWebhookURL(raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("webhook URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("invalid webhook URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("webhook URL must use http or https scheme")
	}
	if u.Hostname() == "" {
		return nil, errors.New("webhook URL must include a hostname")
	}
	return u, nil
}

func newHTTPClient(allowPrivate bool, dialTimeout time.Duration, resolver ipResolver) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid target address")
			}

			var ips []netip.Addr
			if ip, err := netip.ParseAddr(host); err == nil {
				ips = []netip.Addr{ip}
			} else {
				ips, err = resolver.LookupNetIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				if len(ips) == 0 {
					return nil, errors.New("no IP addresses resolved for target")
				}
			}

			if !allowPrivate {
				for _, ip := range ips {
					if isBlockedIP(ip) {
						return nil, &ssrfError{reason: "target resolves to a disallowed private or local address"}
					}
				}
			}

			// Dial resolved IP literals directly to prevent DNS rebinding.
			var lastErr error
			for _, ip := range ips {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   dialTimeout,
		ResponseHeaderTimeout: dialTimeout,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return errors.New("redirect to non-http/https scheme refused")
			}
			return nil
		},
	}
}

// sanitizeErr formats err without ever revealing the webhook URL or its
// sensitive components (userinfo, path, query).
func sanitizeErr(err error, rawURL string) string {
	if err == nil {
		return ""
	}
	var se *ssrfError
	if errors.As(err, &se) {
		return se.reason
	}

	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		err = ue.Err
	}

	msg := err.Error()
	if rawURL != "" {
		msg = strings.ReplaceAll(msg, rawURL, "[redacted]")
		if u, parseErr := url.Parse(rawURL); parseErr == nil {
			if u.User != nil {
				if userinfo := u.User.String(); userinfo != "" {
					msg = strings.ReplaceAll(msg, userinfo, "[redacted]")
				}
			}
			if u.RawQuery != "" {
				msg = strings.ReplaceAll(msg, u.RawQuery, "[redacted]")
			}
			if len(u.Path) > 1 {
				msg = strings.ReplaceAll(msg, u.Path, "[redacted]")
			}
			if host := u.Host; host != "" {
				msg = strings.ReplaceAll(msg, host, "[redacted]")
			}
		}
	}
	return msg
}
