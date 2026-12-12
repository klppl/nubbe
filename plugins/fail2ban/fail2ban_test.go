package fail2ban

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestAuth(t *testing.T) {
	var g *Plugin
	env := plugintest.New(t, func() plugin.Plugin {
		g = New().(*Plugin)
		return g
	}, map[string][]string{
		"count": {"3"}, "timeout": {"5m"}, "window": {"4m"},
		"allow": {"2001:db8::/32", "::ffff:192.0.2.1"},
	})
	ctx := context.Background()
	now := time.Now()
	g.nowFn = func() time.Time { return now }
	fail := func(ip string) {
		env.Manager.AuthResult(ctx, &plugin.AuthEvent{RemoteIP: ip, Err: errors.New("bad credentials")})
	}
	check := func(ip string, expected plugin.Verdict) {
		t.Helper()
		if got := env.Manager.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: ip}); got != expected {
			t.Errorf("verdict for %s = %v, want %v", ip, got, expected)
		}
	}

	for _, ip := range []string{"::1", "127.1.1.1", "2001:db8::ff", "192.0.2.1"} {
		for range 3 {
			fail(ip)
		}
		check(ip, plugin.Continue)
	}

	const ip = "192.0.2.200"
	fail(ip)
	now = now.Add(3 * time.Minute)
	fail(ip)
	now = now.Add(2 * time.Minute)
	fail(ip)
	check(ip, plugin.Continue)
	fail("::ffff:" + ip)
	check(ip, plugin.Drop)
	env.Manager.AuthResult(ctx, &plugin.AuthEvent{RemoteIP: ip})
	check(ip, plugin.Drop)
	if _, err := env.Command("user", "", false, "fail2ban", "list"); err == nil {
		t.Error("non-admin used list")
	}
	list, err := env.Command("admin", "", true, "fail2ban", "list")
	if err != nil || len(list) != 1 || !strings.HasPrefix(list[0], ip+" until ") {
		t.Fatalf("unexpected ban list: %v, %v", list, err)
	}
	now = now.Add(5 * time.Minute)
	check(ip, plugin.Continue)

	fail(ip)
	fail(ip)
	env.Manager.AuthResult(ctx, &plugin.AuthEvent{RemoteIP: ip})
	fail(ip)
	check(ip, plugin.Continue)
	fail(ip)
	fail(ip)
	check(ip, plugin.Drop)
	if _, err := env.Command("admin", "", true, "fail2ban", "unban", ip); err != nil {
		t.Fatal(err)
	}
	check(ip, plugin.Continue)
}

func TestTrackingCap(t *testing.T) {
	g := New().(*Plugin)
	ctx := context.Background()
	now := time.Now()
	g.nowFn = func() time.Time { return now }
	ev := &plugin.AuthEvent{Err: errors.New("bad credentials")}
	for i := 0; i < maxTracked+10; i++ {
		now = now.Add(time.Millisecond)
		ev.RemoteIP = fmt.Sprintf("2001:db8:%x::1", i)
		g.OnAuthResult(ctx, ev)
	}
	if len(g.tracked) != maxTracked {
		t.Fatalf("tracked %d addresses, want %d", len(g.tracked), maxTracked)
	}
	if _, ok := g.tracked[g.trackedIP(ev.RemoteIP)]; !ok {
		t.Fatal("newest prefix was not tracked")
	}
	if _, ok := g.tracked[g.trackedIP("2001:db8::1")]; ok {
		t.Fatal("oldest prefix was not evicted")
	}
	now = now.Add(g.window)
	g.OnConnectionAttempt(ctx, ev)
	if len(g.tracked) != 0 {
		t.Fatalf("%d expired entries remain", len(g.tracked))
	}
}

func TestTrackingCapPreservesActiveBans(t *testing.T) {
	p := New().(*Plugin)
	now := time.Now()
	var earliest netip.Addr
	for i := range maxTracked {
		ip := netip.AddrFrom4([4]byte{192, 0, byte(i >> 8), byte(i)})
		until := now.Add(time.Hour)
		if i == 0 {
			earliest = ip
			until = now.Add(time.Minute)
		}
		p.track(ip, attempt{bannedUntil: until})
	}
	incoming := netip.MustParseAddr("203.0.113.1")
	if p.makeRoom(incoming, now) || len(p.tracked) != maxTracked {
		t.Fatal("an active ban was evicted")
	}
	if !p.makeRoom(incoming, now.Add(time.Minute)) {
		t.Fatal("the expired ban should be evictable")
	}
	if _, ok := p.tracked[earliest]; ok || len(p.tracked) != maxTracked-1 {
		t.Fatal("the expired ban was not evicted")
	}
}

func TestPanelsAndActions(t *testing.T) {
	var g *Plugin
	env := plugintest.New(t, func() plugin.Plugin {
		g = New().(*Plugin)
		return g
	}, map[string][]string{
		"count": {"3"}, "timeout": {"10m"}, "window": {"5m"},
		"allow": {"192.0.2.1"},
	})
	ctx := context.Background()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	g.nowFn = func() time.Time { return now }

	// Non-admin server request rejected.
	if _, _, err := env.Manager.PluginUI(ctx, "fail2ban", plugin.UIRequest{Scope: plugin.ScopeServer}); err == nil {
		t.Fatal("non-admin server UI allowed")
	}
	// User scope has no panels or actions.
	if panels, actions, err := env.Manager.PluginUI(ctx, "fail2ban", plugin.UIRequest{Scope: plugin.ScopeUser, User: "alice"}); err != nil || len(panels) != 0 || len(actions) != 0 {
		t.Fatalf("user UI = %v, %v, %v", panels, actions, err)
	}

	serverReq := plugin.UIRequest{Scope: plugin.ScopeServer, Admin: true}
	panels, actions, err := env.Manager.PluginUI(ctx, "fail2ban", serverReq)
	if err != nil || len(panels) != 2 || len(actions) != 2 {
		t.Fatalf("initial server UI = %v, %v, %v", panels, actions, err)
	}
	if panels[0].Title != "Bans" || len(panels[0].Rows) != 0 || panels[1].Title != "Recent failures" || len(panels[1].Rows) != 0 {
		t.Fatalf("unexpected empty panels: %+v", panels)
	}

	// Trigger 2 failures for one IP (recent failures) and 3 for another (banned).
	fail := func(ip string) {
		env.Manager.AuthResult(ctx, &plugin.AuthEvent{RemoteIP: ip, Err: errors.New("bad")})
	}
	fail("198.51.100.10")
	fail("198.51.100.10")
	for range 3 {
		fail("203.0.113.20")
	}

	panels, _, err = env.Manager.PluginUI(ctx, "fail2ban", serverReq)
	if err != nil {
		t.Fatalf("PluginUI: %v", err)
	}
	if len(panels[0].Rows) != 1 || panels[0].Rows[0].Cells[0] != "203.0.113.20" || panels[0].Rows[0].Cells[1] != "3" || panels[0].Rows[0].Cells[2] != "2026-12-07T12:10:00Z" {
		t.Fatalf("bans rows = %+v", panels[0].Rows)
	}
	if len(panels[0].Rows[0].Actions) != 1 || panels[0].Rows[0].Actions[0].Action != "unban" {
		t.Fatalf("ban row actions = %+v", panels[0].Rows[0].Actions)
	}
	if len(panels[1].Rows) != 1 || panels[1].Rows[0].Cells[0] != "198.51.100.10" || panels[1].Rows[0].Cells[1] != "2" || panels[1].Rows[0].Cells[2] != "2026-12-07T12:05:00Z" {
		t.Fatalf("failures rows = %+v", panels[1].Rows)
	}

	// Manual ban via Ban IP action.
	res, err := env.Manager.RunAction(ctx, "fail2ban", "ban", plugin.UIRequest{
		Scope: plugin.ScopeServer, Admin: true,
		Values: map[string]string{"ip": "198.51.100.50", "minutes": "30"},
	})
	if err != nil || !strings.Contains(res.Message, "198.51.100.50") {
		t.Fatalf("ban = %v, %v", res, err)
	}
	if got := env.Manager.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.50"}); got != plugin.Drop {
		t.Fatalf("manually banned IP verdict = %v, want Drop", got)
	}

	panels, _, err = env.Manager.PluginUI(ctx, "fail2ban", serverReq)
	if err != nil || len(panels[0].Rows) != 2 {
		t.Fatalf("bans after manual ban = %+v, %v", panels, err)
	}
	if panels[0].Rows[0].Cells[0] != "198.51.100.50" || panels[0].Rows[0].Cells[1] != "manual" || panels[0].Rows[0].Cells[2] != "2026-12-07T12:30:00Z" {
		t.Fatalf("manual ban row = %+v", panels[0].Rows[0])
	}

	// Unban via row action.
	unbanAct := panels[0].Rows[0].Actions[0]
	if _, err := env.Manager.RunAction(ctx, "fail2ban", unbanAct.Action, plugin.UIRequest{
		Scope: plugin.ScopeServer, Admin: true, Values: unbanAct.Values,
	}); err != nil {
		t.Fatalf("unban: %v", err)
	}
	if got := env.Manager.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.50"}); got != plugin.Continue {
		t.Fatalf("unbanned IP verdict = %v, want Continue", got)
	}

	// Error paths.
	for _, tc := range []struct {
		action string
		values map[string]string
	}{
		{"ban", map[string]string{"ip": "not-an-ip"}},
		{"ban", map[string]string{"ip": "127.0.0.1"}},
		{"ban", map[string]string{"ip": "192.0.2.1"}}, // allowlisted
		{"ban", map[string]string{"ip": "198.51.100.99", "minutes": "0"}},
		{"ban", map[string]string{"ip": "198.51.100.99", "minutes": "-5"}},
		{"ban", map[string]string{"ip": "198.51.100.99", "minutes": "abc"}},
		{"unban", map[string]string{"ip": "not-an-ip"}},
		{"unban", map[string]string{"ip": ""}},
	} {
		if _, err := env.Manager.RunAction(ctx, "fail2ban", tc.action, plugin.UIRequest{
			Scope: plugin.ScopeServer, Admin: true, Values: tc.values,
		}); err == nil {
			t.Errorf("RunAction(%s, %v) succeeded, want error", tc.action, tc.values)
		}
	}
}

func TestServerSettings(t *testing.T) {
	meta, err := plugin.DefaultRegistry.ServerMetadata("fail2ban")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := plugin.NormalizeServerConfig(meta, map[string][]string{
		"timeout": {"2m"}, "window": {"3m"}, "count": {" 04 "}, "allow": {"192.0.2.1\n2001:db8::/32"},
	})
	if err != nil || cfg["count"][0] != "4" || len(cfg["allow"]) != 2 {
		t.Fatalf("typed options = %v, %v", cfg, err)
	}
	plugintest.New(t, New, cfg)
}

func TestIPv6BanUsesPrefix(t *testing.T) {
	g := New().(*Plugin)
	g.count = 1
	ctx := context.Background()
	g.OnAuthResult(ctx, &plugin.AuthEvent{RemoteIP: "2001:db8::1", Err: errors.New("bad credentials")})
	if g.OnConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "2001:db8::2"}) != plugin.Drop {
		t.Fatal("ban did not apply to the prefix")
	}
}
