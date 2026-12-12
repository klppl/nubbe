package fail2ban

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestPersistentBansAcrossRestartAndConfigChangeAndMetrics(t *testing.T) {
	now := time.Date(2026, 12, 9, 6, 0, 0, 0, time.UTC)
	newGuard := func() plugin.Plugin {
		g := New().(*Plugin)
		g.nowFn = func() time.Time { return now }
		return g
	}

	// Instance 1: ban 198.51.100.10 after 2 failures, plus manual ban 203.0.113.20.
	backend := plugintest.NewBackend()
	reg := plugin.NewRegistry()
	reg.Register(newGuard)

	load := func(cfg map[string][]string) (*plugin.Manager, context.CancelFunc) {
		m, err := plugin.NewManager([]plugin.PluginConfig{{Name: "fail2ban", Config: cfg}}, plugin.Options{Registry: reg})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		m.SetBackend(backend)
		ctx, cancel := context.WithCancel(context.Background())
		if err := m.Init(ctx); err != nil {
			cancel()
			t.Fatalf("Init: %v", err)
		}
		return m, cancel
	}

	ctx := context.Background()
	m1, cancel1 := load(map[string][]string{"count": {"2"}, "timeout": {"10m"}})
	m1.AuthResult(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.10", Err: errors.New("bad pass")})
	m1.AuthResult(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.10", Err: errors.New("bad pass")})
	if v := m1.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.10"}); v != plugin.Drop {
		t.Fatalf("expected 198.51.100.10 to be dropped, got %v", v)
	}
	if _, err := m1.RunAction(ctx, "fail2ban", "ban", plugin.UIRequest{
		Scope:  plugin.ScopeServer,
		Admin:  true,
		Values: map[string]string{"ip": "203.0.113.20", "minutes": "30"},
	}); err != nil {
		t.Fatalf("manual ban: %v", err)
	}
	cancel1()

	// Check metrics incremented on shared backend.
	if got := backend.CounterValue("fail2ban", "failures_total"); got != 2 {
		t.Fatalf("failures_total = %d, want 2", got)
	}
	if got := backend.CounterValue("fail2ban", "bans_total"); got != 2 {
		t.Fatalf("bans_total = %d, want 2", got)
	}
	if got := backend.CounterValue("fail2ban", "blocks_total"); got != 1 {
		t.Fatalf("blocks_total = %d, want 1", got)
	}

	// Instance 2 (simulates config change / restart): allowlist 203.0.113.20 and
	// change timeout; 198.51.100.10 must remain banned, 203.0.113.20 must be allowed.
	m2, cancel2 := load(map[string][]string{"count": {"5"}, "timeout": {"20m"}, "allow": {"203.0.113.20"}})
	defer cancel2()

	if v := m2.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.10"}); v != plugin.Drop {
		t.Fatalf("persisted ban for 198.51.100.10 lost after reload: got %v", v)
	}
	if v := m2.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "203.0.113.20"}); v != plugin.Continue {
		t.Fatalf("newly allowlisted IP 203.0.113.20 should not be dropped, got %v", v)
	}
	if got := backend.CounterValue("fail2ban", "blocks_total"); got != 2 {
		t.Fatalf("blocks_total after reload = %d, want 2", got)
	}

	// Unbanning removes the ban from persistent storage too.
	if _, err := m2.RunAction(ctx, "fail2ban", "unban", plugin.UIRequest{
		Scope:  plugin.ScopeServer,
		Admin:  true,
		Values: map[string]string{"ip": "198.51.100.10"},
	}); err != nil {
		t.Fatalf("unban: %v", err)
	}
	m3, cancel3 := load(map[string][]string{"count": {"5"}, "timeout": {"20m"}})
	defer cancel3()
	if v := m3.ConnectionAttempt(ctx, &plugin.AuthEvent{RemoteIP: "198.51.100.10"}); v != plugin.Continue {
		t.Fatalf("unbanned IP reappeared after restart: %v", v)
	}
}
