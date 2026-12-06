package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/klppl/nubbe"
	"github.com/klppl/nubbe/config"
)

func TestTrustedProxyHandler(t *testing.T) {
	_, trusted, _ := net.ParseCIDR("10.0.0.1/32")
	srv := nubbe.NewServer(nil)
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
