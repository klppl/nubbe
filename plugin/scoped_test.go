package plugin_test

import (
	"context"
	"slices"
	"testing"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestTypedSettings(t *testing.T) {
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	ctx := context.Background()
	h := env.Host
	if got := h.SettingInt("u", "net", "count", 1, 5); got != 3 {
		t.Fatalf("default count = %d, want 3", got)
	}
	for _, tt := range []struct {
		raw  string
		want int
	}{{" -10 ", 1}, {"9223372036854775807", 5}, {"4", 4}} {
		if err := h.SetSetting(ctx, "u", "net", "count", tt.raw); err != nil {
			t.Fatal(err)
		}
		if got := h.SettingInt("u", "other", "count", 1, 5); got != tt.want {
			t.Errorf("count %q = %d, want %d", tt.raw, got, tt.want)
		}
	}
	if err := h.SetSetting(ctx, "u", "", "on", " TRUE "); err != nil || !h.SettingBool("u", "net", "on") {
		t.Fatalf("typed bool write or read failed: %v", err)
	}
	if err := h.SetSetting(ctx, "u", "net", "nicks", " alice\r\n\n bob "); err != nil {
		t.Fatal(err)
	}
	if got := h.SettingList("u", "net", "nicks"); !slices.Equal(got, []string{"alice", "bob"}) {
		t.Errorf("typed list = %q", got)
	}
	if got := h.SettingList("u", "other", "nicks"); len(got) != 0 {
		t.Errorf("other network list = %q", got)
	}
}

type settingsPlugin struct{ optIn bool }

func (p *settingsPlugin) Name() string { return "settings" }
func (p *settingsPlugin) OptIn() bool  { return p.optIn }
func (p *settingsPlugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: "mode", Type: plugin.SettingSelect, Options: []string{"a", "b"}, Default: "a"},
		{Key: "count", Type: plugin.SettingNumber, Default: "3"},
		{Key: "on", Type: plugin.SettingBool},
		{Key: "nicks", Type: plugin.SettingList, Scope: plugin.ScopeNetwork},
		{Key: "pass", Type: plugin.SettingSecret, Scope: plugin.ScopeNetwork},
	}
}

func TestSettings(t *testing.T) {
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	h := env.Host
	ctx := context.Background()

	if got := h.Setting("u", "", "mode"); got != "a" {
		t.Fatalf("default = %q", got)
	}
	for _, tc := range []struct{ network, key, value string }{
		{"", "mode", "c"},
		{"", "count", "x"},
		{"", "on", "maybe"},
		{"", "nicks", "a"}, // network scope without network
		{"", "unknown", "1"},
		{"", "mode", "a\nb"},
	} {
		if err := h.SetSetting(ctx, "u", tc.network, tc.key, tc.value); err == nil {
			t.Errorf("SetSetting(%q, %q, %q) succeeded", tc.network, tc.key, tc.value)
		}
	}
	if err := h.SetSetting(ctx, "u", "net", "count", " 7 "); err != nil {
		t.Fatal(err)
	}
	// User-scoped settings ignore the network.
	if got := h.Setting("u", "other", "count"); got != "7" {
		t.Fatalf("count = %q", got)
	}
	if err := h.SetSetting(ctx, "u", "net", "nicks", "alice\r\n\n bob \n"); err != nil {
		t.Fatal(err)
	}
	if got := h.Setting("u", "net", "nicks"); got != "alice\nbob" {
		t.Fatalf("nicks = %q", got)
	}
	if got := h.Setting("u", "net2", "nicks"); got != "" {
		t.Fatalf("nicks on other network = %q", got)
	}
	if err := h.SetSetting(ctx, "u", "", "count", ""); err != nil {
		t.Fatal(err)
	}
	if got := h.Setting("u", "", "count"); got != "3" {
		t.Fatalf("count after reset = %q", got)
	}
}

func TestEnabled(t *testing.T) {
	ctx := context.Background()
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	h := env.Host
	if !h.Enabled("u", "net") {
		t.Fatal("enabled by default")
	}
	if err := h.SetSetting(ctx, "u", "", plugin.EnabledKey, "false"); err != nil {
		t.Fatal(err)
	}
	if h.Enabled("u", "net") {
		t.Fatal("still enabled after disabling for the user")
	}
	if err := h.SetSetting(ctx, "u", "net", plugin.EnabledKey, "true"); err != nil {
		t.Fatal(err)
	}
	if !h.Enabled("u", "net") || h.Enabled("u", "other") {
		t.Fatal("network override not applied")
	}

	opt := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{optIn: true} }, nil)
	if opt.Host.Enabled("u", "") {
		t.Fatal("opt-in plugin enabled by default")
	}
}

func TestStore(t *testing.T) {
	ctx := context.Background()
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	s := env.Host.Store()
	if err := s.Set(ctx, "u", "net", "k1", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(ctx, "u", "net", "x", "v2"); err != nil {
		t.Fatal(err)
	}
	if got := s.List("u", "net", "k"); len(got) != 1 || got["k1"] != "v1" {
		t.Fatalf("List = %v", got)
	}
	// Data and settings don't collide.
	if got := env.Host.Setting("u", "net", "k1"); got != "" {
		t.Fatalf("data leaked into settings: %q", got)
	}
	if err := s.Delete(ctx, "u", "net", "k1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("u", "net", "k1"); ok {
		t.Fatal("deleted key still present")
	}
}

type badSettingsPlugin struct{ settings []plugin.Setting }

func (p *badSettingsPlugin) Name() string               { return "bad" }
func (p *badSettingsPlugin) Settings() []plugin.Setting { return p.settings }

func TestInvalidSettingsDeclarations(t *testing.T) {
	for _, s := range [][]plugin.Setting{
		{{Key: plugin.EnabledKey}},
		{{Key: "a"}, {Key: "a"}},
		{{Key: "a b"}},
		{{Key: "a", Type: "weird"}},
		{{Key: "a", Type: plugin.SettingNumber, Default: "x"}},
		{{Key: "a", Type: plugin.SettingSelect, Options: []string{"x"}, Default: "y"}},
	} {
		reg := plugin.NewRegistry()
		s := s
		reg.Register(func() plugin.Plugin { return &badSettingsPlugin{settings: s} })
		if _, err := plugin.NewManager([]plugin.PluginConfig{{Name: "bad"}}, plugin.Options{Registry: reg}); err == nil {
			t.Errorf("NewManager accepted settings %+v", s)
		}
	}
}
