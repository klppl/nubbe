package webadmin_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/webadmin"
)

func seedOpsData(t *testing.T, e *testEnv) {
	t.Helper()
	e.svc.SetServerInfo(adminapi.ServerInfo{
		Hostname:          "irc.example.test",
		Title:             "Test Ops Bouncer",
		Listeners:         []string{"ircs://:6697", "http+admin://127.0.0.1:8080"},
		MaxUserNetworks:   10,
		MOTD:              "Maintenance Sunday 03:00 UTC",
		UpstreamTLSPolicy: "admin-only",
		DatabaseDriver:    "sqlite3",
		MessageStore:      "db",
	})
	e.svc.SetPlugins([]adminapi.PluginInfo{
		{
			Name:     "highlight",
			Hooks:    []string{"upstream-message"},
			Commands: []string{"highlight add", "highlight list"},
			Disabled: false,
		},
		{
			Name:     "flaky",
			Hooks:    []string{"connection"},
			Disabled: true,
		},
	})
	nets, err := e.svc.ListNetworks(t.Context(), "alice")
	if err != nil || len(nets) == 0 {
		t.Fatalf("ListNetworks alice: %v", err)
	}
	if err := e.svc.SetNetworkTraffic("alice", nets[0].ID, 2*1024*1024, 512*1024, 1500, 320, time.Date(2026, 6, 1, 8, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("SetNetworkTraffic: %v", err)
	}
}

func TestOpsPagesAdmin(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	seedOpsData(t, env)
	cookie, csrf := env.login(t, "", "admin", "adminpass")

	// GET /server (Info)
	req := httptest.NewRequest(http.MethodGet, "/server", nil)
	req.AddCookie(cookie)
	rec := env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /server = %d, want 200", rec.Code)
	}
	assertSecurityHeaders(t, rec.Header())
	body := rec.Body.String()
	for _, want := range []string{"Test Ops Bouncer", "ircs://:6697", "admin-only", "sqlite3", "Maintenance Sunday 03:00 UTC"} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /server missing %q", want)
		}
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "style=") {
		t.Errorf("GET /server contains inline script or style")
	}
	if strings.Contains(body, `<h2 class="section-title">Engine</h2>`) {
		t.Errorf("GET /server showed Engine card when engine is not configured")
	}

	// GET /server with reachable engine and sessions
	env.svc.SetServerInfo(adminapi.ServerInfo{
		Hostname: "irc.example.test",
		Version:  "0.7.0",
		Engine: &adminapi.EngineInfo{
			Version:     "0.6.1",
			VersionNote: "Update it at your next planned engine restart.",
			Socket:      "/run/nubbe-engine/engine.sock",
			Reachable:   true,
			Sessions: []adminapi.EngineSession{
				{
					Session:        "u1/n1",
					Username:       "alice",
					NetworkID:      1,
					NetworkName:    "Libera",
					Addr:           "irc.libera.chat:6697",
					Nick:           "alice",
					Attached:       true,
					ConnectedSince: time.Now().UTC().Add(-2 * time.Hour),
					Channels:       4,
				},
				{
					Session:        "u1/n2",
					Username:       "alice",
					NetworkID:      2,
					NetworkName:    "OFTC",
					Addr:           "irc.oftc.net:6697",
					Nick:           "alice_",
					Attached:       false,
					ConnectedSince: time.Now().UTC().Add(-5 * time.Hour),
					DetachedSince:  time.Now().UTC().Add(-3 * time.Minute),
					Channels:       2,
					Buffered:       37,
					Gap:            true,
				},
			},
		},
	})
	req = httptest.NewRequest(http.MethodGet, "/server", nil)
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /server (engine reachable) = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	for _, want := range []string{
		`<h2 class="section-title">Engine</h2>`,
		"0.7.0", "0.6.1", "Update it at your next planned engine restart.",
		"Reachable", "/run/nubbe-engine/engine.sock", "2 sessions",
		"irc.libera.chat:6697", "Attached", "irc.oftc.net:6697", "Detached", "37", "Gap",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /server (engine reachable) missing %q", want)
		}
	}
	if strings.Contains(body, "<script>") || strings.Contains(body, "style=") {
		t.Errorf("GET /server (engine reachable) contains inline script or style")
	}

	// GET /server with unreachable engine shows status and error
	env.svc.SetServerInfo(adminapi.ServerInfo{
		Hostname: "irc.example.test",
		Engine: &adminapi.EngineInfo{
			Socket:    "/run/nubbe-engine/engine.sock",
			Reachable: false,
			Error:     "dial unix /run/nubbe-engine/engine.sock: connection refused",
		},
	})
	req = httptest.NewRequest(http.MethodGet, "/server", nil)
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /server (engine unreachable) = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	for _, want := range []string{"Unreachable", "/run/nubbe-engine/engine.sock", "connection refused"} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /server (engine unreachable) missing %q", want)
		}
	}

	// GET /server/plugins
	req = httptest.NewRequest(http.MethodGet, "/server/plugins", nil)
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /server/plugins = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	for _, want := range []string{"highlight", "upstream-message", "highlight add", "flaky", "disabled"} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /server/plugins missing %q", want)
		}
	}

	// GET /server/traffic
	req = httptest.NewRequest(http.MethodGet, "/server/traffic", nil)
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /server/traffic = %d, want 200", rec.Code)
	}
	body = rec.Body.String()
	for _, want := range []string{"2.0 MiB", "512.0 KiB", "2.5 MiB", "alice", "Libera", "Totals per user"} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /server/traffic missing %q", want)
		}
	}

	// GET /fragments/server/traffic?username=alice (htmx fragment)
	req = httptest.NewRequest(http.MethodGet, "/fragments/server/traffic?username=alice", nil)
	req.AddCookie(cookie)
	req.Header.Set("HX-Request", "true")
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /fragments/server/traffic = %d, want 200", rec.Code)
	}
	fragBody := rec.Body.String()
	if strings.Contains(fragBody, "<html") {
		t.Errorf("traffic fragment should not render full layout")
	}
	if !strings.Contains(fragBody, "2.0 MiB") || !strings.Contains(fragBody, "Libera") {
		t.Errorf("traffic fragment missing expected metrics:\n%s", fragBody)
	}

	// GET /server/broadcast
	req = httptest.NewRequest(http.MethodGet, "/server/broadcast", nil)
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /server/broadcast = %d, want 200", rec.Code)
	}
	if gotCSRF := extractCSRF(t, rec.Body.String()); gotCSRF != csrf {
		t.Errorf("broadcast form CSRF mismatch")
	}

	// POST /server/broadcast with invalid empty text returns 400 and error banner.
	form := url.Values{"csrf_token": {csrf}, "text": {"   "}}
	req = httptest.NewRequest(http.MethodPost, "/server/broadcast", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /server/broadcast empty = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "broadcast message is required") {
		t.Errorf("expected validation error message in body")
	}

	// POST /server/broadcast valid redirects to confirmation page.
	form = url.Values{"csrf_token": {csrf}, "text": {"Restarting in 5 minutes"}}
	req = httptest.NewRequest(http.MethodPost, "/server/broadcast", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /server/broadcast = %d, want 303", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if loc != "/server/broadcast?sent=1" {
		t.Fatalf("Location = %q, want /server/broadcast?sent=1", loc)
	}
	if got := env.svc.Broadcasts(); !slices.Equal(got, []string{"Restarting in 5 minutes"}) {
		t.Fatalf("Broadcasts() = %v", got)
	}

	// Following redirect displays confirmation flash message.
	req = httptest.NewRequest(http.MethodGet, loc, nil)
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", loc, rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Broadcast notice sent") {
		t.Errorf("expected confirmation banner on %s", loc)
	}
}

func TestOpsNonAdminForbidden(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	seedOpsData(t, env)
	cookie, csrf := env.login(t, "", "alice", "alicepass")

	for _, path := range []string{
		"/server",
		"/server/plugins",
		"/server/traffic",
		"/fragments/server/traffic",
		"/server/broadcast",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		rec := env.do(req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-admin GET %s = %d, want 403", path, rec.Code)
		}
	}

	// Non-admin POST /server/broadcast must be rejected with 403 and must not broadcast.
	form := url.Values{"csrf_token": {csrf}, "text": {"Unauthorized notice"}}
	req := httptest.NewRequest(http.MethodPost, "/server/broadcast", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := env.do(req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin POST /server/broadcast = %d, want 403", rec.Code)
	}
	if got := env.svc.Broadcasts(); len(got) != 0 {
		t.Errorf("non-admin broadcast leaked through: %v", got)
	}
}

func TestOpsBroadcastCSRFRequired(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	cookie, _ := env.login(t, "", "admin", "adminpass")

	// Missing CSRF token.
	form := url.Values{"text": {"No CSRF"}}
	req := httptest.NewRequest(http.MethodPost, "/server/broadcast", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec := env.do(req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST /server/broadcast without CSRF = %d, want 403", rec.Code)
	}

	// Wrong CSRF token.
	form = url.Values{"csrf_token": {"wrong-token"}, "text": {"Bad CSRF"}}
	req = httptest.NewRequest(http.MethodPost, "/server/broadcast", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST /server/broadcast wrong CSRF = %d, want 403", rec.Code)
	}

	if got := env.svc.Broadcasts(); len(got) != 0 {
		t.Errorf("CSRF-rejected broadcast was delivered: %v", got)
	}
}

func TestOpsBasePath(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{BasePath: "/admin"})
	seedOpsData(t, env)
	cookie, csrf := env.login(t, "/admin", "admin", "adminpass")

	req := httptest.NewRequest(http.MethodGet, "/admin/server", nil)
	req.AddCookie(cookie)
	rec := env.do(req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/server = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `href="/admin/server/plugins"`) {
		t.Errorf("expected prefixed subnav link in /admin/server")
	}

	form := url.Values{"csrf_token": {csrf}, "text": {"BasePath broadcast"}}
	req = httptest.NewRequest(http.MethodPost, "/admin/server/broadcast", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = env.do(req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/server/broadcast?sent=1" {
		t.Fatalf("POST /admin/server/broadcast = %d loc=%q", rec.Code, rec.Header().Get("Location"))
	}
}
