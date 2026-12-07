package main

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/internal/bouncer"
)

func TestTrustedProxyHandler(t *testing.T) {
	_, trusted, _ := net.ParseCIDR("10.0.0.1/32")
	srv := bouncer.NewServer(nil)
	cfg := *srv.Config()
	cfg.AcceptProxyIPs = config.IPSet{trusted}
	cfg.AcceptProxyUnix = true
	srv.SetConfig(&cfg)

	var got string
	h := trustedProxyHandler(srv, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.RemoteAddr
	}))

	for _, tc := range []struct {
		remote, xff, want string
	}{
		{"10.0.0.1:1234", "203.0.113.9", "203.0.113.9:0"},
		{"10.0.0.1:1234", "198.51.100.1, 203.0.113.9", "203.0.113.9:0"},
		{"10.0.0.1:1234", "garbage", "10.0.0.1:1234"},
		{"10.0.0.2:1234", "203.0.113.9", "10.0.0.2:1234"},
		{"10.0.0.1:1234", "", "10.0.0.1:1234"},
		{"@", "203.0.113.9", "203.0.113.9:0"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = tc.remote
		if tc.xff != "" {
			req.Header.Set("X-Forwarded-For", tc.xff)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if got != tc.want {
			t.Errorf("remote %q, XFF %q: got %q, want %q", tc.remote, tc.xff, got, tc.want)
		}
	}
}

func TestParseWebAdminListen(t *testing.T) {
	tlsCfg := &tls.Config{}
	for _, tc := range []struct {
		uri     string
		tls     *tls.Config
		network string
		addr    string
		secure  bool
		wantErr bool
	}{
		{uri: "http+admin://localhost", network: "tcp", addr: "localhost:8080"},
		{uri: "http+admin://127.0.0.1:9000", network: "tcp", addr: "127.0.0.1:9000"},
		{uri: "http+admin://0.0.0.0:8080", wantErr: true},
		// Behind Cloudflare Tunnel in another container: any host, Secure cookies.
		{uri: "http+admin+insecure://0.0.0.0", network: "tcp", addr: "0.0.0.0:8080", secure: true},
		{uri: "http+admin+insecure://:9000", network: "tcp", addr: ":9000", secure: true},
		{uri: "https+admin://", tls: tlsCfg, network: "tcp", addr: ":8443", secure: true},
		{uri: "https+admin://", wantErr: true},
		{uri: "http+admin+unix:///run/nubbe/admin.sock", network: "unix", addr: "/run/nubbe/admin.sock", secure: true},
		{uri: "http+admin+unix://", wantErr: true},
	} {
		u, err := url.Parse(tc.uri)
		if err != nil {
			t.Fatal(err)
		}
		l, err := parseWebAdminListen(u, tc.tls)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%v: want error", tc.uri)
			}
			continue
		}
		if err != nil {
			t.Errorf("%v: %v", tc.uri, err)
			continue
		}
		if l.network != tc.network || l.addr != tc.addr || l.secureCookies != tc.secure {
			t.Errorf("%v: got %v %v secure=%v, want %v %v secure=%v", tc.uri, l.network, l.addr, l.secureCookies, tc.network, tc.addr, tc.secure)
		}
	}
}
