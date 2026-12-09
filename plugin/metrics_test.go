package plugin_test

import (
	"testing"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestMetricName(t *testing.T) {
	good := [][3]string{
		{"fail2ban", "bans_total", "nubbe_plugin_fail2ban_bans_total"},
		{"my-plugin", "events-count", "nubbe_plugin_my_plugin_events_count"},
		{"Webhook", "Sent_Total", "nubbe_plugin_webhook_sent_total"},
	}
	for _, tc := range good {
		got, ok := plugin.MetricName(tc[0], tc[1])
		if !ok || got != tc[2] {
			t.Errorf("MetricName(%q, %q) = (%q, %v), want (%q, true)", tc[0], tc[1], got, ok, tc[2])
		}
	}

	bad := [][2]string{
		{"", "bans_total"},
		{"fail2ban", ""},
		{"fail2ban", "bad name"},
		{"fail2ban", "bad/name"},
		{"---", "x"},
	}
	for _, tc := range bad {
		if got, ok := plugin.MetricName(tc[0], tc[1]); ok {
			t.Errorf("MetricName(%q, %q) = (%q, true), want invalid", tc[0], tc[1], got)
		}
	}
}

func TestHostCounter(t *testing.T) {
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	c := env.Host.Counter("hits_total", "Total hits")
	c.Inc()
	c.Add(4)
	if got := env.Backend.CounterValue("settings", "hits_total"); got != 5 {
		t.Fatalf("CounterValue = %d, want 5", got)
	}

	// Re-fetching returns the same counter.
	c2 := env.Host.Counter("hits_total", "Total hits")
	c2.Inc()
	if got := env.Backend.CounterValue("settings", "hits_total"); got != 6 {
		t.Fatalf("CounterValue after re-fetch = %d, want 6", got)
	}

	// Invalid names return a safe no-op counter.
	env.Host.Counter("bad name", "ignored").Inc()
}
