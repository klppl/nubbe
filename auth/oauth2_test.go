package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOAuthDiscoveryRejectsUnsafeMetadata(t *testing.T) {
	for _, tc := range []struct{ name, issuer, endpoint string }{
		{"wrong issuer", "https://other.invalid", "https://example.invalid/introspect"},
		{"plaintext", "", "http://example.invalid/introspect"},
		{"oversized", "", "https://example.invalid/" + strings.Repeat("x", maxOAuthJSONBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				issuer := tc.issuer
				if issuer == "" {
					issuer = "https://" + r.Host
				}
				fmt.Fprintf(w, `{"issuer":%q,"introspection_endpoint":%q}`, issuer, tc.endpoint)
			}))
			defer srv.Close()
			transport := oauthHTTPClient.Transport
			oauthHTTPClient.Transport = srv.Client().Transport
			defer func() { oauthHTTPClient.Transport = transport }()
			if _, err := newOAuth2(t.Context(), srv.URL); err == nil {
				t.Fatal("accepted unsafe OAuth discovery metadata")
			}
		})
	}
}

func TestOAuthRejectsOversizedIntrospectionAndPlaintextRedirect(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			fmt.Fprintf(w, `{"issuer":"https://%s","introspection_endpoint":"https://%s/token"}`, r.Host, r.Host)
		case "/token":
			if r.FormValue("token") == "redirect" {
				http.Redirect(w, r, "http://"+r.Host+"/other", http.StatusTemporaryRedirect)
				return
			}
			fmt.Fprint(w, `{"active":true,"username":"alice"}`+strings.Repeat(" ", maxOAuthJSONBytes))
		}
	}))
	defer srv.Close()
	transport := oauthHTTPClient.Transport
	oauthHTTPClient.Transport = srv.Client().Transport
	defer func() { oauthHTTPClient.Transport = transport }()
	auth, err := newOAuth2(t.Context(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ token, message string }{{"oversized", "response exceeds"}, {"redirect", "unsafe OAuth 2.0 redirect"}} {
		if _, err := auth.OAuthBearer.AuthOAuthBearer(t.Context(), nil, tc.token); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%s: got %v, want %q", tc.token, err, tc.message)
		}
	}
}

func TestOAuthDiscoveryHonorsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := newOAuth2(ctx, "https://example.invalid"); err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("expected context.Canceled error, got %v", err)
	}
}

func TestHTTPAuthUsesTimeoutClient(t *testing.T) {
	if authHTTPClient == http.DefaultClient || authHTTPClient.Timeout <= 0 {
		t.Fatalf("authHTTPClient must be a dedicated client with a positive timeout")
	}

	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(block)
		srv.Close()
	})

	a := &httpAuth{
		url:    srv.URL,
		client: &http.Client{Timeout: 50 * time.Millisecond},
	}
	err := a.AuthPlain(t.Context(), nil, "alice", "secret")
	if err == nil {
		t.Fatal("expected timeout error from slow HTTP auth server")
	}
	var authErr *Error
	if errors.As(err, &authErr) {
		t.Fatalf("timeout should not be reported as invalid credentials: %v", err)
	}
}
