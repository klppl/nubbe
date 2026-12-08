package webadmin_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/webadmin"
)

func TestBrowserSessionInventoryAndRevocation(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	admin, csrf := env.login(t, "", "admin", "adminpass")
	first, _ := env.login(t, "", "alice", "alicepass")
	second, _ := env.login(t, "", "alice", "alicepass")
	const path = "/users/alice/sessions"
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(admin)
	res := env.do(req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "Revoke all sessions") {
		t.Fatalf("inventory = %d, %s", res.Code, res.Body)
	}
	if strings.Contains(res.Body.String(), first.Value) || strings.Contains(res.Body.String(), second.Value) {
		t.Fatal("inventory exposed a session cookie")
	}
	sessions, err := env.svc.ListSessions(t.Context(), "alice")
	if err != nil || len(sessions) != 2 || sessions[0].IP == "" || sessions[0].Since.IsZero() {
		t.Fatalf("sessions = %+v, %v", sessions, err)
	}
	revoke := func(id string, want int, token string) {
		t.Helper()
		form := url.Values{"csrf_token": {token}}
		req := httptest.NewRequest(http.MethodPost, path+"/"+id, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(admin)
		if res := env.do(req); res.Code != want {
			t.Fatalf("revoke %q status = %d, want %d", id, res.Code, want)
		}
	}
	revoke(sessions[0].ID, http.StatusForbidden, "")
	revoke(sessions[0].ID, http.StatusSeeOther, csrf)
	if remaining, err := env.svc.ListSessions(t.Context(), "alice"); err != nil || len(remaining) != 1 || remaining[0].ID != sessions[1].ID {
		t.Fatalf("remaining = %+v, %v", remaining, err)
	}
	revoke("all", http.StatusSeeOther, csrf)
	for _, cookie := range []*http.Cookie{first, second} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(cookie)
		if res := env.do(req); res.Code != http.StatusSeeOther {
			t.Fatalf("revoked session status = %d", res.Code)
		}
	}
}
