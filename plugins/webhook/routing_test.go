package webhook

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

type routedReq struct {
	path    string
	headers http.Header
	body    string
}

func TestPerNetworkAndPerChannelRoutingAndHeaders(t *testing.T) {
	var mu sync.Mutex
	var reqs []routedReq
	gotCh := make(chan routedReq, 16)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rec := routedReq{
			path:    r.URL.Path,
			headers: r.Header.Clone(),
			body:    string(b),
		}
		mu.Lock()
		reqs = append(reqs, rec)
		mu.Unlock()
		gotCh <- rec
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	env := plugintest.New(t, New, map[string][]string{"allow-private-targets": {"true"}})
	env.Backend.NetworkNames["alice"] = []string{"libera", "work"}
	env.Connected("alice", "libera", "alice")
	env.Connected("alice", "work", "alice")
	ctx := context.Background()

	// Configure user default URL + Authorization header.
	if err := env.Host.SetSetting(ctx, "alice", "", "url", srv.URL+"/default"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Command("alice", "libera", false, "webhook", "header", "set", "Authorization", "Bearer", "user-tok"); err != nil {
		t.Fatalf("user header set: %v", err)
	}
	if _, err := env.Command("alice", "libera", false, "webhook", "header", "set", "X-Shared", "from-user"); err != nil {
		t.Fatalf("user header set 2: %v", err)
	}

	// Configure network override on "work" with ntfy format and overridden Authorization header.
	if err := env.Host.SetSetting(ctx, "alice", "work", "network-url", srv.URL+"/work"); err != nil {
		t.Fatal(err)
	}
	if err := env.Host.SetSetting(ctx, "alice", "work", "network-format", "ntfy"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Command("alice", "work", false, "webhook", "header", "set", "-network", "work", "Authorization", "Bearer", "work-tok"); err != nil {
		t.Fatalf("network header set: %v", err)
	}

	// Configure channel routes on "work": exact #ops and glob #prod-*.
	if _, err := env.Command("alice", "work", false, "webhook", "route", "set", "-network", "work", "-format", "slack", "-header", "X-Gotify-Key: ops-secret", "#ops", srv.URL+"/ops-chan"); err != nil {
		t.Fatalf("route set #ops: %v", err)
	}
	if _, err := env.Command("alice", "work", false, "webhook", "route", "set", "-network", "work", "#prod-*", srv.URL+"/prod-glob"); err != nil {
		t.Fatalf("route set #prod-*: %v", err)
	}

	waitReq := func() routedReq {
		t.Helper()
		select {
		case r := <-gotCh:
			return r
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for webhook request")
			return routedReq{}
		}
	}

	// 1. Highlight on libera -> user default URL & user headers.
	env.Upstream("alice", "libera", ":bob!b@h PRIVMSG #chat :hey alice")
	r1 := waitReq()
	if r1.path != "/default" || r1.headers.Get("Authorization") != "Bearer user-tok" || r1.headers.Get("X-Shared") != "from-user" {
		t.Fatalf("libera default delivery = %+v", r1)
	}

	// 2. Highlight on work/#general -> network override URL, ntfy format, merged headers (network wins Authorization).
	env.Upstream("alice", "work", ":bob!b@h PRIVMSG #general :hey alice")
	r2 := waitReq()
	if r2.path != "/work" || r2.headers.Get("Authorization") != "Bearer work-tok" || r2.headers.Get("X-Shared") != "from-user" || r2.headers.Get("Title") == "" {
		t.Fatalf("work network delivery = %+v", r2)
	}

	// 3. Highlight on work/#ops -> exact channel route, slack format, route header + inherited headers.
	env.Upstream("alice", "work", ":bob!b@h PRIVMSG #ops :alice alert")
	r3 := waitReq()
	if r3.path != "/ops-chan" || r3.headers.Get("X-Gotify-Key") != "ops-secret" || r3.headers.Get("Authorization") != "Bearer work-tok" || !strings.Contains(r3.body, `"text":`) {
		t.Fatalf("work #ops route delivery = %+v", r3)
	}

	// 4. Highlight on work/#prod-eu -> glob channel route, inherits network ntfy format.
	env.Upstream("alice", "work", ":bob!b@h PRIVMSG #prod-eu :alice deploy")
	r4 := waitReq()
	if r4.path != "/prod-glob" || r4.headers.Get("Title") == "" {
		t.Fatalf("work #prod-eu glob route delivery = %+v", r4)
	}

	// Verify secrets are never leaked in route/header list or Web Admin panels.
	replies, err := env.Command("alice", "work", false, "webhook", "route", "list", "-network", "work")
	if err != nil || len(replies) != 2 {
		t.Fatalf("route list = %v, %v", replies, err)
	}
	joined := strings.Join(replies, "\n")
	if strings.Contains(joined, "ops-secret") || strings.Contains(joined, "/ops-chan") {
		t.Fatalf("route list leaked secret URL path or header value: %s", joined)
	}
	if !strings.Contains(joined, "X-Gotify-Key") {
		t.Fatalf("route list missing header name: %s", joined)
	}

	panels, _, err := env.Manager.PluginUI(ctx, pluginName, plugin.UIRequest{
		Scope:   plugin.ScopeNetwork,
		User:    "alice",
		Network: "work",
	})
	if err != nil || len(panels) != 2 || len(panels[0].Rows) != 2 || len(panels[1].Rows) != 1 {
		t.Fatalf("network panels = %+v, err=%v", panels, err)
	}
	for _, panel := range panels {
		for _, row := range panel.Rows {
			for _, cell := range row.Cells {
				if strings.Contains(cell, "work-tok") || strings.Contains(cell, "ops-secret") || strings.Contains(cell, "/ops-chan") {
					t.Fatalf("panel leaked secret: %q", cell)
				}
			}
		}
	}

	// Test forbidden headers and invalid header values are rejected.
	if _, err := env.Command("alice", "work", false, "webhook", "header", "set", "Host", "evil.example"); err == nil {
		t.Fatal("expected error overriding Host header")
	}
	if _, err := env.Command("alice", "work", false, "webhook", "header", "set", "Content-Length", "10"); err == nil {
		t.Fatal("expected error overriding Content-Length header")
	}

	// Delete route and header via commands.
	if _, err := env.Command("alice", "work", false, "webhook", "route", "del", "-network", "work", "#ops"); err != nil {
		t.Fatalf("route del: %v", err)
	}
	if _, err := env.Command("alice", "work", false, "webhook", "header", "del", "-network", "work", "Authorization"); err != nil {
		t.Fatalf("header del: %v", err)
	}
}

func TestQuietHoursAndTimezone(t *testing.T) {
	gotCh := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCh <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var mu sync.Mutex
	// 2026-01-15 21:30 UTC == 22:30 Europe/Stockholm (CET = UTC+1)
	curTime := time.Date(2026, 1, 15, 21, 30, 0, 0, time.UTC)

	factory := func() plugin.Plugin {
		p := New().(*Plugin)
		p.nowFn = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return curTime
		}
		return p
	}
	env := plugintest.New(t, factory, map[string][]string{"allow-private-targets": {"true"}})
	env.Connected("alice", "libera", "alice")
	ctx := context.Background()

	if err := env.Host.SetSetting(ctx, "alice", "", "url", srv.URL+"/hook"); err != nil {
		t.Fatal(err)
	}

	// Invalid quiet window and timezone rejected by command.
	if _, err := env.Command("alice", "libera", false, "webhook", "quiet", "25:00-08:00"); err == nil {
		t.Fatal("expected error for invalid quiet window")
	}
	if _, err := env.Command("alice", "libera", false, "webhook", "quiet", "22:00-08:00", "Mars/Olympus"); err == nil {
		t.Fatal("expected error for invalid timezone")
	}

	// Set overnight quiet hours 22:00-08:00 in Europe/Stockholm.
	replies, err := env.Command("alice", "libera", false, "webhook", "quiet", "22:00-08:00", "Europe/Stockholm")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "Europe/Stockholm") {
		t.Fatalf("webhook quiet set: %v, %v", replies, err)
	}

	// At 21:30 UTC (22:30 Stockholm): inside quiet hours -> suppressed!
	env.Upstream("alice", "libera", ":bob!b@h PRIVMSG #dev :hey alice during quiet")
	select {
	case <-gotCh:
		t.Fatal("notification should have been suppressed during quiet hours")
	case <-time.After(150 * time.Millisecond):
	}

	// webhook quiet status reports active now.
	replies, err = env.Command("alice", "libera", false, "webhook", "quiet")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "active now") {
		t.Fatalf("webhook quiet status = %v, %v", replies, err)
	}

	// webhook test still works during quiet hours and notes quiet hours are active.
	replies, err = env.Command("alice", "libera", false, "webhook", "test")
	if err != nil || !strings.Contains(strings.Join(replies, "\n"), "quiet hours are currently active") {
		t.Fatalf("webhook test during quiet hours = %v, %v", replies, err)
	}
	select {
	case <-gotCh:
	case <-time.After(2 * time.Second):
		t.Fatal("webhook test did not deliver during quiet hours")
	}

	// Advance to 07:00 UTC (08:00 Stockholm, exclusive end) -> outside quiet hours!
	mu.Lock()
	curTime = time.Date(2026, 1, 16, 7, 0, 0, 0, time.UTC)
	mu.Unlock()

	env.Upstream("alice", "libera", ":bob!b@h PRIVMSG #dev :good morning alice")
	select {
	case <-gotCh:
	case <-time.After(2 * time.Second):
		t.Fatal("notification after quiet hours end was not delivered")
	}

	// Disable quiet hours via command.
	if _, err := env.Command("alice", "libera", false, "webhook", "quiet", "off"); err != nil {
		t.Fatalf("webhook quiet off: %v", err)
	}

	if got := env.Backend.CounterValue(pluginName, "quiet_suppressed_total"); got != 1 {
		t.Fatalf("quiet_suppressed_total = %d, want 1", got)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if env.Backend.CounterValue(pluginName, "sent_total") == 2 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("sent_total = %d, want 2", env.Backend.CounterValue(pluginName, "sent_total"))
}

func TestTimezoneCacheUsesConfiguredName(t *testing.T) {
	stockholm, err := loadTimezone("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	again, err := loadTimezone(" Europe/Stockholm ")
	if err != nil || stockholm != again {
		t.Fatalf("cached location = %v, %v", again, err)
	}
	london, err := loadTimezone("Europe/London")
	if err != nil || london == stockholm || london.String() != "Europe/London" {
		t.Fatalf("updated location = %v, %v", london, err)
	}
}
