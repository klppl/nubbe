package main

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/webadmin"
)

// Default ports for the web admin UI listeners.
const (
	webAdminHTTPPort  = "8080"
	webAdminHTTPSPort = "8443"
)

// webAdminMaxBodyBytes caps request bodies: the UI only submits small forms.
const webAdminMaxBodyBytes = 1 << 20

// listenAndServeWebAdmin starts the web admin UI on a listen URI with an
// http+admin, http+admin+insecure, https+admin or http+admin+unix scheme. It
// exits the process on invalid configuration. The returned server must be
// closed on shutdown.
//
//   - http+admin://<loopback>[:port] serves plain-text HTTP (default port
//     8080); the host must be loopback.
//   - http+admin+insecure://[host][:port] serves plain-text HTTP on any
//     address, for a TLS-terminating reverse proxy that reaches nubbed over
//     a network (e.g. Cloudflare Tunnel in another container).
//   - https+admin://[host][:port] serves HTTPS with the server's TLS
//     certificate (default port 8443).
//   - http+admin+unix://<path> serves plain-text HTTP on a Unix domain socket,
//     for use behind a TLS-terminating reverse proxy.
func listenAndServeWebAdmin(srv *bouncer.Server, label string, u *url.URL, tlsCfg *tls.Config) *http.Server {
	l, err := parseWebAdminListen(u, tlsCfg)
	if err != nil {
		fatal(err.Error(), "listen", label)
	}
	if l.network == "tcp" && u.Scheme == "http+admin+insecure" {
		warnPlaintextListener(label, u.Hostname())
	}
	network, addr, serverTLS, secureCookies := l.network, l.addr, l.tls, l.secureCookies

	ln, err := net.Listen(network, addr)
	if err != nil {
		fatal("failed to start listener", "listen", label, "err", err)
	}
	if network == "unix" {
		if err := os.Chmod(addr, 0660); err != nil {
			logger.Warn("failed to chmod Unix web admin socket", "err", err)
		}
	}

	uiLogger := logger.With("component", "webadmin", "listen", label)
	h, err := webadmin.New(srv.AdminService(), webadmin.Options{
		Logger:                uiLogger,
		SecureCookies:         secureCookies,
		BasePath:              "/",
		SessionVerifyCacheTTL: 5 * time.Second,
	})
	if err != nil {
		fatal("failed to create web admin UI", "listen", label, "err", err)
	}
	h = http.MaxBytesHandler(h, webAdminMaxBodyBytes)
	h = trustedProxyHandler(srv, h)

	httpSrv := &http.Server{
		Handler:           h,
		TLSConfig:         serverTLS,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}

	go func() {
		var err error
		if serverTLS != nil {
			err = httpSrv.ServeTLS(ln, "", "")
		} else {
			err = httpSrv.Serve(ln)
		}
		if err != nil && err != http.ErrServerClosed {
			logger.Error("failed to serve", "listen", label, "err", err)
		}
	}()

	uiLogger.Info("web admin UI listening", "addr", ln.Addr().String(), "secure_cookies", secureCookies)
	return httpSrv
}

// trustedProxyHandler replaces the request's remote address with the client
// address reported in X-Forwarded-For when the direct peer is a trusted
// reverse proxy (accept-proxy-ip, or accept-proxy-unix for Unix sockets).
// Only the last address is used: it is the one appended by the trusted proxy.
func trustedProxyHandler(srv *bouncer.Server, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" && isTrustedProxy(srv, r.RemoteAddr) {
			parts := strings.Split(xff, ",")
			if ip := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); ip != nil {
				r2 := r.Clone(r.Context())
				r2.RemoteAddr = net.JoinHostPort(ip.String(), "0")
				r = r2
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isTrustedProxy(srv *bouncer.Server, remoteAddr string) bool {
	cfg := srv.Config()
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		// Unix domain socket peers have no IP address
		return cfg.AcceptProxyUnix && (remoteAddr == "" || remoteAddr == "@" || strings.HasPrefix(remoteAddr, "/"))
	}
	ip := net.ParseIP(host)
	return ip != nil && cfg.AcceptProxyIPs.Contains(ip)
}

type webAdminListen struct {
	network, addr string
	tls           *tls.Config
	secureCookies bool
}

// parseWebAdminListen validates a web admin listen URI and returns where and
// how to listen.
func parseWebAdminListen(u *url.URL, tlsCfg *tls.Config) (*webAdminListen, error) {
	l := &webAdminListen{network: "tcp"}
	switch u.Scheme {
	case "http+admin":
		if !isLoopbackHost(u.Hostname()) {
			return nil, fmt.Errorf("plain-text web admin listening host must be loopback (localhost, 127.0.0.0/8 or ::1); use https+admin://, http+admin+unix:// or http+admin+insecure:// behind a reverse proxy instead")
		}
		l.addr = withDefaultPort(u.Host, webAdminHTTPPort)
	case "http+admin+insecure":
		l.addr = withDefaultPort(u.Host, webAdminHTTPPort)
		// Like http+admin+unix: the proxy in front is expected to terminate
		// TLS, so browsers only ever see HTTPS.
		l.secureCookies = true
	case "https+admin":
		if tlsCfg == nil {
			return nil, fmt.Errorf("failed to listen: missing TLS configuration")
		}
		l.addr = withDefaultPort(u.Host, webAdminHTTPSPort)
		// Don't inherit the IRC client certificate settings
		l.tls = &tls.Config{
			GetCertificate: tlsCfg.GetCertificate,
			MinVersion:     tls.VersionTLS12,
		}
		l.secureCookies = true
	case "http+admin+unix":
		l.network, l.addr = "unix", u.Host+u.Path
		if l.addr == "" {
			return nil, fmt.Errorf("failed to listen: missing Unix socket path")
		}
		// The reverse proxy in front is expected to terminate TLS
		l.secureCookies = true
	default:
		return nil, fmt.Errorf("failed to listen: unsupported scheme")
	}
	return l, nil
}
