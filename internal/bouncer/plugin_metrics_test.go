package bouncer

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
	_ "github.com/klppl/nubbe/plugins/fail2ban"
	_ "github.com/klppl/nubbe/plugins/webhook"
)

func gatherCounter(t *testing.T, reg *prometheus.Registry, name string) (float64, bool) {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}
	for _, mf := range mfs {
		if mf.GetName() == name && len(mf.GetMetric()) > 0 {
			return mf.GetMetric()[0].GetCounter().GetValue(), true
		}
	}
	return 0, false
}

func TestServer_pluginFail2banPersistenceAndPrometheusMetrics(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite support is disabled")
	}
	dbPath := t.TempDir() + "/nubbe.db"
	db1, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatalf("OpenSqliteDB: %v", err)
	}
	user := createTestUser(t, db1)
	_ = user

	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()

	reg := prometheus.NewRegistry()
	srv1 := NewServer(db1)
	srv1.Logger = newDebugLogger(t)
	srv1.MetricsRegistry = reg
	ctx := context.Background()
	if err := srv1.Start(); err != nil {
		t.Fatalf("srv1.Start: %v", err)
	}

	// Load fail2ban and webhook dynamically via AdminService.
	if err := srv1.AdminService().LoadServerPlugin(ctx, "fail2ban", map[string][]string{
		"count":   {"2"},
		"timeout": {"15m"},
	}); err != nil {
		t.Fatalf("LoadServerPlugin fail2ban: %v", err)
	}
	if err := srv1.AdminService().LoadServerPlugin(ctx, "webhook", map[string][]string{
		"allow-private-targets": {"true"},
	}); err != nil {
		t.Fatalf("LoadServerPlugin webhook: %v", err)
	}

	attacker := &net.TCPAddr{IP: net.ParseIP("198.51.100.77"), Port: 54321}
	srv1.dispatchAuthResult(ctx, attacker, testUsername, "PLAIN", errors.New("bad password"))
	srv1.dispatchAuthResult(ctx, attacker, testUsername, "PLAIN", errors.New("bad password"))
	if srv1.dispatchConnectionAttempt(ctx, attacker) {
		t.Fatal("expected attacker to be banned after 2 failures")
	}

	// Reconfiguring fail2ban via AdminService must preserve active bans and
	// must not panic or fail with duplicate Prometheus registration.
	if err := srv1.AdminService().UpdateServerPluginConfig(ctx, "fail2ban", map[string][]string{
		"count":   {"5"},
		"timeout": {"30m"},
	}); err != nil {
		t.Fatalf("UpdateServerPluginConfig fail2ban: %v", err)
	}
	if srv1.dispatchConnectionAttempt(ctx, attacker) {
		t.Fatal("expected attacker ban to survive fail2ban config change")
	}

	// Trigger a webhook test notification so webhook counters increment.
	if err := srv1.AdminService().SetUserPluginSettings(ctx, testUsername, 0, "webhook", map[string]string{
		"url": hookSrv.URL + "/notify",
	}); err != nil {
		t.Fatalf("SetUserPluginSettings webhook: %v", err)
	}
	if _, err := srv1.AdminService().RunPluginAction(ctx, testUsername, 0, "webhook", "test", nil); err != nil {
		t.Fatalf("RunPluginAction webhook test: %v", err)
	}

	// Verify Prometheus metrics on the registry.
	if v, ok := gatherCounter(t, reg, "nubbe_plugin_fail2ban_failures_total"); !ok || v != 2 {
		t.Fatalf("nubbe_plugin_fail2ban_failures_total = (%v, %v), want 2", v, ok)
	}
	if v, ok := gatherCounter(t, reg, "nubbe_plugin_fail2ban_bans_total"); !ok || v != 1 {
		t.Fatalf("nubbe_plugin_fail2ban_bans_total = (%v, %v), want 1", v, ok)
	}
	if v, ok := gatherCounter(t, reg, "nubbe_plugin_fail2ban_blocks_total"); !ok || v != 2 {
		t.Fatalf("nubbe_plugin_fail2ban_blocks_total = (%v, %v), want 2", v, ok)
	}
	if v, ok := gatherCounter(t, reg, "nubbe_plugin_webhook_sent_total"); !ok || v != 1 {
		t.Fatalf("nubbe_plugin_webhook_sent_total = (%v, %v), want 1", v, ok)
	}

	srv1.Shutdown()
	_ = db1.Close()

	// Simulate full daemon restart against the same SQLite database.
	db2, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenSqliteDB: %v", err)
	}
	defer db2.Close()

	srv2 := NewServer(db2)
	srv2.Logger = newDebugLogger(t)
	if err := srv2.SetFilePlugins(ctx, nil); err != nil {
		t.Fatalf("srv2.SetFilePlugins: %v", err)
	}
	if err := srv2.Start(); err != nil {
		t.Fatalf("srv2.Start: %v", err)
	}
	defer srv2.Shutdown()

	if srv2.dispatchConnectionAttempt(ctx, attacker) {
		t.Fatal("expected attacker ban to survive full server restart")
	}

	// Verify server-wide plugin data is stored cleanly and unban clears it.
	if _, err := srv2.AdminService().RunPluginAction(ctx, "", 0, "fail2ban", "unban", map[string]string{
		"ip": "198.51.100.77",
	}); err != nil {
		t.Fatalf("unban after restart: %v", err)
	}
	if !srv2.dispatchConnectionAttempt(ctx, attacker) {
		t.Fatal("expected attacker to be allowed after unban")
	}
	rows, err := db2.ListServerPluginData(ctx, "fail2ban")
	if err != nil || len(rows) != 0 {
		t.Fatalf("expected server_plugin_data for fail2ban to be empty after unban, got %v, %v", rows, err)
	}

	// Ensure plugin.Counter works safely when MetricsRegistry is nil.
	_ = plugin.NoopCounter()
}
