package plugin

import (
	"context"
	"slices"
	"testing"
)

type reuseTestPlugin struct {
	name  string
	ctx   context.Context
	inits int
	hooks int
}

func (p *reuseTestPlugin) Name() string { return p.name }

func (p *reuseTestPlugin) Configure(map[string][]string) error { return nil }

func (p *reuseTestPlugin) Init(ctx context.Context, _ Host) error {
	p.ctx = ctx
	p.inits++
	return nil
}

func (p *reuseTestPlugin) OnUpstreamMessage(context.Context, *MessageEvent) Verdict {
	p.hooks++
	return Continue
}

func TestManagerReusePreservesStateAndCancelsRemovedInstances(t *testing.T) {
	reg := NewRegistry()
	reg.Register(func() Plugin { return &reuseTestPlugin{name: "first"} })
	reg.Register(func() Plugin { return &reuseTestPlugin{name: "second"} })
	configs := []PluginConfig{{Name: "first"}, {Name: "second"}}
	// Init only needs a scoped host for these test plugins.
	backend := new(struct{ Backend })
	build := func(cfg []PluginConfig, reuse *Manager) *Manager {
		t.Helper()
		m, err := NewManager(cfg, Options{Registry: reg, Reuse: reuse})
		if err != nil {
			t.Fatal(err)
		}
		m.SetBackend(backend)
		if err := m.Init(t.Context()); err != nil {
			t.Fatal(err)
		}
		return m
	}

	m1 := build(configs, nil)
	first := m1.byName["first"].plugin.(*reuseTestPlugin)
	second := m1.byName["second"].plugin.(*reuseTestPlugin)
	m1.UpstreamMessage(t.Context(), &MessageEvent{})
	configs[0].Config = map[string][]string{"changed": {"value"}}
	m2 := build(configs, m1)
	m1.CancelExcept(m2)
	m2.UpstreamMessage(t.Context(), &MessageEvent{})
	if first.ctx.Err() == nil || first.hooks != 1 {
		t.Fatal("reconfigured instance was not retired")
	}
	if second.ctx.Err() != nil || second.inits != 1 || second.hooks != 2 {
		t.Fatalf("unchanged instance lost lifecycle or state: %+v", second)
	}
	m2.CancelExcept(nil)
	if second.ctx.Err() == nil {
		t.Fatal("removed instance context is still active")
	}
}

func TestNormalizeServerConfig(t *testing.T) {
	meta := ServerMetadata{Typed: true, ServerSettings: []Setting{
		{Key: "list", Type: SettingList, Scope: ScopeNetwork},
		{Key: "flag", Type: SettingBool},
		{Key: "count", Type: SettingNumber},
		{Key: "choice", Type: SettingSelect, Options: []string{"a", "b"}},
	}}
	got, err := NormalizeServerConfig(meta, map[string][]string{
		"list": {" a\r\n b ", "", "c"}, "flag": {"1"}, "count": {" 01 "}, "choice": {"b"},
	})
	if err != nil || !slices.Equal(got["list"], []string{"a", "b", "c"}) ||
		!slices.Equal(got["flag"], []string{"true"}) || !slices.Equal(got["count"], []string{"1"}) {
		t.Fatalf("normalized = %v, %v", got, err)
	}
	for _, cfg := range []map[string][]string{
		{"unknown": {"a"}}, {"flag": {"a"}}, {"choice": {"c"}}, {"count": {"1", "2"}},
	} {
		if _, err := NormalizeServerConfig(meta, cfg); err == nil {
			t.Errorf("accepted invalid config %v", cfg)
		}
	}
}

type panicReusePlugin struct {
	reuseTestPlugin
	shouldPanic bool
}

func (p *panicReusePlugin) OnUpstreamMessage(ctx context.Context, ev *MessageEvent) Verdict {
	if p.shouldPanic {
		panic("boom")
	}
	return p.reuseTestPlugin.OnUpstreamMessage(ctx, ev)
}

func TestManagerReuseReplacesPanicDisabledPlugin(t *testing.T) {
	reg := NewRegistry()
	reg.Register(func() Plugin {
		return &panicReusePlugin{reuseTestPlugin: reuseTestPlugin{name: "flaky"}}
	})
	backend := new(struct{ Backend })
	configs := []PluginConfig{{Name: "flaky"}}

	m1, err := NewManager(configs, Options{Registry: reg, MaxPanics: 1})
	if err != nil {
		t.Fatal(err)
	}
	m1.SetBackend(backend)
	if err := m1.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	oldInst := m1.byName["flaky"].plugin.(*panicReusePlugin)
	oldInst.shouldPanic = true
	m1.UpstreamMessage(t.Context(), &MessageEvent{})
	if !m1.IsDisabled("flaky") {
		t.Fatal("expected plugin to be disabled after panic")
	}

	m2, err := NewManager(configs, Options{Registry: reg, Reuse: m1, MaxPanics: 1})
	if err != nil {
		t.Fatal(err)
	}
	m2.SetBackend(backend)
	if err := m2.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	m1.CancelExcept(m2)

	if m2.IsDisabled("flaky") {
		t.Fatal("reload reused panic-disabled plugin entry")
	}
	if oldInst.ctx.Err() == nil {
		t.Fatal("old disabled plugin context was not cancelled")
	}
	newInst := m2.byName["flaky"].plugin.(*panicReusePlugin)
	if newInst == oldInst {
		t.Fatal("expected a fresh plugin instance after reload")
	}
	m2.UpstreamMessage(t.Context(), &MessageEvent{})
	if newInst.hooks != 1 {
		t.Fatalf("new instance hooks = %d, want 1", newInst.hooks)
	}
}

type metaTestPlugin struct{}

func (metaTestPlugin) Name() string { return "meta" }
func (metaTestPlugin) OptIn() bool  { return true }
func (metaTestPlugin) Settings() []Setting {
	return []Setting{{Key: "nick", Type: SettingText, Scope: ScopeNetwork}}
}

func TestServerMetadataIncludesSettingsAndOptIn(t *testing.T) {
	reg := NewRegistry()
	reg.Register(func() Plugin { return metaTestPlugin{} })
	meta, err := reg.ServerMetadata("meta")
	if err != nil {
		t.Fatal(err)
	}
	if !meta.OptIn {
		t.Error("ServerMetadata.OptIn = false, want true")
	}
	if len(meta.Settings) != 1 || meta.Settings[0].Key != "nick" {
		t.Fatalf("ServerMetadata.Settings = %+v, want [nick]", meta.Settings)
	}
}
