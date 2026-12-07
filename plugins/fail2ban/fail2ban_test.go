package fail2ban

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestAuth(t *testing.T) {
	var g *guard
	env := plugintest.New(t, func() plugin.Plugin {
		g = New().(*guard)
		return g
	}, map[string][]string{
		"count": {"3"}, "timeout": {"5m"}, "window": {"4m"},
		"allow": {"2001:db8::/32", "::ffff:192.0.2.1"},
	})
	ctx := context.Background()
	now := time.Now()
	g.now = func() time.Time { return now }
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
	g := New().(*guard)
	ctx := context.Background()
	now := time.Now()
	g.now = func() time.Time { return now }
	ev := &plugin.AuthEvent{Err: errors.New("bad credentials")}
	for i := 0; i < maxTracked+10; i++ {
		ev.RemoteIP = fmt.Sprintf("2001:db8::%x", i)
		g.OnAuthResult(ctx, ev)
	}
	if len(g.tracked) != maxTracked {
		t.Fatalf("tracked %d addresses, want %d", len(g.tracked), maxTracked)
	}
	now = now.Add(g.window)
	g.OnConnectionAttempt(ctx, ev)
	if len(g.tracked) != 0 {
		t.Fatalf("%d expired entries remain", len(g.tracked))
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
